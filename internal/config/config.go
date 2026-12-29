// Package config resolves deck's documented runtime controls.
package config

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/n-orlov/deck/internal/theme"
)

// Defaults for the tmux socket and the reconcile, preview, stale, undo and
// delete-grace timings used when config.toml and the environment say nothing.
const (
	DefaultSocket        = "deck"
	DefaultReconcileMS   = 500
	DefaultPreviewMS     = 250
	DefaultStaleAfter    = 45 * time.Second
	DefaultUndoMS        = 10000
	DefaultDeleteGraceMS = 60000
	// DefaultEventHookTimeout is how long the event script (SPEC §10.3) may
	// run before it is killed when config.toml sets no event_hook_timeout.
	DefaultEventHookTimeout = 3 * time.Second

	// DefaultNoteTimeout is how long a transient footer note stays up when
	// neither config.toml's [ui] note_timeout nor DECK_NOTE_TIMEOUT sets it.
	DefaultNoteTimeout = 10 * time.Second

	// DefaultOutputBucket is the width of one output-clock bucket when neither
	// config.toml's [ui] output_bucket nor DECK_OUTPUT_BUCKET sets it (R306).
	DefaultOutputBucket = 10 * time.Second

	// MinOutputBucket is the smallest [ui] output_bucket (R306).
	MinOutputBucket = time.Second
	// DefaultProfile is the flat, unnamed layout and socket "deck" (SPEC
	// §3.4): the profile `deck`/`deck default`/an unset DECK_PROFILE all
	// resolve to, byte-for-byte, with no migration and profiles/default/
	// never created.
	DefaultProfile = "default"
)

// EventHookKinds is the offered set of SPEC §10.1: the only event kinds
// event_hook_events (and a session's own list) may name. A prompt, an env
// change, a note and every other stored events.kind (SPEC §4) are the audit
// trail's and are never offered.
var EventHookKinds = []string{"started", "resumed", "waiting", "idle", "error", "ended", "killed", "renamed"}

// Paths are the locations used by deck at runtime. DECK_HOME deliberately
// supplies a single root for all mutable state, making isolated runs simple --
// unless it names deck's own data root, which selects the normal layout (see
// namesOwnDataRoot).
type Paths struct {
	Home       string
	DataDir    string
	ConfigFile string
	LogDir     string
	StateDB    string
	// UpdateCache is the daily update check's cache file (SPEC §4, §6.5).
	// It is the one file every profile shares: the same path for any
	// profile, and never inside a state.db.
	UpdateCache string
}

// Settings contains the supported determinism and polling controls.
type Settings struct {
	Paths Paths
	// DataRoot is the data root every profile nests under (see DataRoot):
	// equal to Paths.Home for the default profile, its grandparent
	// ($root/profiles/<name> -> $root) for a named one. It is the value a
	// launched pane's DECK_HOME carries (SPEC §6.1), never Paths.Home.
	DataRoot string
	// Profile is the resolved profile name this Load/LoadFrom(Profile) call
	// selected (SPEC §3.4): DefaultProfile ("default") when nothing named
	// another one, otherwise the positional/DECK_PROFILE name that won
	// ResolveProfileName's precedence. Never empty.
	Profile   string
	Socket    string
	Clock     *Clock
	IDs       *IDGenerator
	Reconcile time.Duration
	Preview   time.Duration
	// ConfigPoll is the running TUI's config reload poll interval (SPEC §6.5):
	// DefaultConfigPollMS (30 s) unless the test-only DECK_CONFIG_POLL_MS
	// (§13.1) says otherwise. Zero (a hand-built Settings) means no polling.
	ConfigPoll time.Duration
	// Undo mirrors DECK_UNDO_MS (default 10000): how long the undo toast
	// shown after x stays actionable, per SPEC's determinism knobs. Purely a
	// duration -- no behaviour branches on its value beyond that window.
	Undo time.Duration
	// DeleteGrace mirrors DECK_DELETE_GRACE_MS (default 60000): how long a
	// dd tombstone remains undoable before it is reaped.
	DeleteGrace time.Duration
	// StaleAfter is the wall-clock age after which an agent verdict may be
	// sampled from its pane. It is loaded from config.toml, not an elapsed
	// process timer, so frozen-clock scenarios can advance it on demand.
	StaleAfter time.Duration
	ASCII      bool
	Animation  bool
	Color      bool
	// ColorDepth mirrors DECK_COLOR_DEPTH: "" (unset, auto-detect from the
	// terminal), "truecolor" or "16". It is resolved independently of
	// Color/NO_COLOR/DECK_COLOR — those decide whether colour renders at all,
	// this decides which palette a colour render uses once that question is
	// settled, so NO_COLOR taking effect never clears or rewrites this field.
	ColorDepth string
	// AllowYolo mirrors config.toml's top-level allow_yolo key. It defaults to
	// false when the file, or the key within it, is absent: the yolo
	// permission profile stays gated unless an operator opts in explicitly.
	AllowYolo bool
	// YoloDefault mirrors config.toml's top-level yolo_default key (default
	// false, SPEC §5/§6.5, steer 017 item 2): when true (and only once
	// AllowYolo is also true), the create modal opens already on the yolo
	// permission profile. Inert while AllowYolo is false -- that combination
	// is a stated, visible inconsistency in the settings row, never a silent
	// override of AllowYolo in either direction.
	YoloDefault bool
	// CaptureMinInterval mirrors config.toml's top-level capture_min_interval
	// key (SPEC §9.4): the minimum spacing between opportunistic scrollback
	// captures triggered by hook traffic. Defaults per internal/config.Schema.
	CaptureMinInterval time.Duration
	// InteractiveInterval mirrors config.toml's top-level interactive_ms key (SPEC
	// §11.9/§13.1): the grid render-coalescing interval for interactive
	// preview. DECK_INTERACTIVE_MS overrides the file when set, exactly like
	// DECK_RECONCILE_MS/DECK_PREVIEW_MS override their own (env-only) knobs.
	// Defaults per internal/config.Schema.
	InteractiveInterval time.Duration
	// InteractiveTransport mirrors config.toml's top-level
	// interactive_transport key (SPEC §6.5/§13.1, II-5): "pipe" or
	// "capture", selecting which of the two §11.9 interactive-preview
	// transports deck uses. DECK_INTERACTIVE_TRANSPORT overrides the file
	// when set. Defaults per internal/config.Schema.
	InteractiveTransport string
	// RecentCwdLimit mirrors config.toml's [ui] recent_cwd_limit key (SPEC
	// §11.7): how many recently used working directories are kept/offered
	// when creating a session. Defaults per internal/config.Schema.
	RecentCwdLimit int
	// EventRetentionDays mirrors config.toml's top-level event_retention_days
	// key (SPEC §6.5/§12, steer 3e-001 §6.4/§7): how many days of events the
	// store keeps before deleting the rest, oldest first, in bounded batches.
	// Defaults per internal/config.Schema.
	EventRetentionDays int
	// Env mirrors config.toml's [env] table: additional environment variables
	// layered under the session env per SPEC §6.1/§6.3. Absent file or absent
	// section both yield a nil map, never an error.
	Env map[string]string
	// PreLaunch mirrors config.toml's top-level pre_launch key (task 004,
	// phase3j): the global launch hook, a shell command run in every
	// session's pane before that session's own launch argv, in addition to
	// (never instead of) a session's own pre_launch. Empty by default.
	// Defaults per internal/config.Schema.
	PreLaunch string
	// PostDestroy mirrors config.toml's top-level post_destroy key (task 012,
	// phase3j): the global teardown hook, a shell command run once a session's
	// pane is gone, in addition to (never instead of) a session's own
	// post_destroy. Empty by default. Defaults per internal/config.Schema.
	PostDestroy string
	// EventHook mirrors config.toml's top-level event_hook key (R229, SPEC
	// §10.1): the one event script, a path or an argv separated by spaces,
	// run without a shell. Empty by default, which makes §10 inert.
	EventHook string
	// EventHookDefault mirrors event_hook_default (SPEC §10.2): whether the
	// hook is on for a session whose own flag is inherit. False by default.
	EventHookDefault bool
	// AdoptHarnessNames mirrors adopt_harness_names (SPEC §11.4): whether deck
	// adopts a harness's session name and pushes its own renames into a running
	// harness, for a session whose own override is inherit. True by default.
	AdoptHarnessNames bool
	// Bookmarks mirrors config.toml's top-level bookmarks key (R274, SPEC
	// §11.5): whether the numbered session bookmarks are on. False by
	// default; while false no bookmark key is bound, no slot digit is drawn
	// and no footer or help line mentions them. DECK_BOOKMARKS overrides the
	// file when set, the same shape DECK_SELECT_ON_DRAG has.
	Bookmarks bool
	// UpdateCheck mirrors config.toml's top-level update_check key (R297,
	// SPEC §6.5): whether deck makes its once-a-day check for a newer
	// release. True by default. DECK_UPDATE_CHECK overrides the file when
	// set. Read UpdateCheckEnabled for the effective answer: auto_update
	// implies the check.
	UpdateCheck bool
	// AutoUpdate mirrors config.toml's top-level auto_update key (R297,
	// SPEC §6.5): whether a newer release is installed without asking.
	// False by default; true implies the check. DECK_AUTO_UPDATE overrides
	// the file when set.
	AutoUpdate bool
	// SkillAutoUpdate mirrors config.toml's [skill] auto_update key (R457,
	// SPEC §6.5): whether the TUI rewrites a stale, unmodified copy of the
	// deck skill when it starts. True by default; there is no environment
	// override.
	SkillAutoUpdate bool
	// NoteTimeout mirrors config.toml's [ui] note_timeout key (R283, SPEC
	// \u00a711): how long a transient footer note stays up before it clears
	// on its own. DECK_NOTE_TIMEOUT (whole seconds) overrides the file.
	NoteTimeout time.Duration
	// OutputBucket mirrors config.toml's [ui] output_bucket key (R306, SPEC
	// §6, §11): the width of one last_output_at bucket, which the output clock
	// writes at and the activity sort orders by. DECK_OUTPUT_BUCKET (whole
	// seconds) overrides the file.
	OutputBucket time.Duration
	// EventHookEvents mirrors event_hook_events (SPEC §10.2): the offered
	// kinds the hook fires for by default. Defaults to waiting, error, ended.
	EventHookEvents []string
	// EventHookTimeout mirrors event_hook_timeout (SPEC §10.3): the bound on
	// one script run. Defaults to DefaultEventHookTimeout.
	EventHookTimeout time.Duration
	// Agent mirrors config.toml's top-level agent key (R220): the agent kind
	// `deck new` creates when --agent is absent. Empty by default. It is
	// stored verbatim; cmd/deck checks it against the adapter registry when
	// `deck new` uses it, with the create service's own unknown-kind error.
	Agent string
	// Mouse mirrors config.toml's [ui] mouse key (default true). DECK_MOUSE, when
	// set, overrides whatever the file said; both control SGR mouse reporting.
	Mouse bool
	// DefaultGroupFirst mirrors config.toml's [ui] default_group_first key
	// (default false, SPEC §11): when true, the sidebar's default sort keeps
	// every group ordered ahead of ungrouped sessions regardless of the
	// active sort key. Plumbed straight from the file, the same shape
	// SortOrder already has -- no DECK_ env override is documented for this
	// key.
	DefaultGroupFirst bool
	// SortOrder mirrors config.toml's [ui] sort_order key (default
	// "attention", SPEC §11, amendment 6584299): which of the four total
	// orders (attention/created/activity/name) the sidebar renders in.
	// This task (303) only plumbs the raw configured string through;
	// internal/tui resolves an unknown/malformed value to "attention"
	// with a stated reason (task 305), the same shape ThemeReason already
	// has for ui.theme.
	SortOrder string
	// PreviewFit mirrors config.toml's [ui] preview_fit key (default true,
	// SPEC §11, steer 018 item 4): whether the passive preview fits the
	// selected session's window to the preview panel as the list selection
	// settles. DECK_PREVIEW_FIT overrides the file when set.
	PreviewFit bool
	// AttachOnNew mirrors config.toml's [ui] attach_on_new key (default
	// true, SPEC §11, GH #52): whether a successful create from the `n`
	// modal goes on to enter the interactive preview (§11.9) on the new
	// session in the creating client, rather than only selecting it.
	// DECK_ATTACH_ON_NEW overrides the file when set, the same shape
	// PreviewFit has.
	AttachOnNew bool
	// AttachOnClick mirrors config.toml's [ui] attach_on_click key (default
	// true, SPEC §11.8, GH #62): whether a click or double-click on a
	// sidebar session row goes on to enter the interactive preview (§11.9)
	// on it, rather than only selecting it. DECK_ATTACH_ON_CLICK overrides
	// the file when set, the same shape DECK_ATTACH_ON_NEW has.
	AttachOnClick bool
	// SelectOnDrag mirrors config.toml's [ui] select_on_drag key (default
	// true, SPEC §11.8, GH #67): whether a left-button drag over the
	// interactive preview selects and copies text (true) or is forwarded
	// to a pane program that tracks the mouse as drag reports (false).
	// DECK_SELECT_ON_DRAG overrides the file when set.
	SelectOnDrag bool
	// AttachOnResume mirrors config.toml's [ui] attach_on_resume key
	// (default false, SPEC §9.1, GH #52): the same auto-entry, armed by a
	// successful `r` resume or `R` restart in the client that pressed the
	// key. DECK_ATTACH_ON_RESUME overrides the file when set.
	AttachOnResume bool
	// PreviewPaint mirrors config.toml's [ui] preview_paint key (default
	// "fit", SPEC §11.3): how much of deck's canvas shows through a
	// previewed pane's captured output -- "fit" paints deck's pair into
	// every cell the agent left at the terminal's default and moves an
	// explicit colour's lightness just far enough to stay legible against
	// it, "nofit" paints without adjusting, "bg" paints backgrounds only,
	// "off" repaints nothing. The value is validated at parse time (a bad
	// key in the file is an error, never a silent fallback), so
	// internal/tui maps it without a fallback path of its own.
	// DECK_PREVIEW_PAINT overrides the file when set.
	PreviewPaint string
	// TmuxMouse mirrors config.toml's top-level tmux_mouse key (default true,
	// SPEC §6.5/§11.8): whether tmux's own `mouse` server option is turned on
	// on deck's private socket, independent of Mouse's terminal-side SGR
	// reporting toggle above. DECK_TMUX_MOUSE overrides the file when set.
	TmuxMouse bool
	// ThemesDir is the shared user-themes directory this settings load
	// discovered from (R152/R157, SPEC §3.4): the DEFAULT profile's own
	// config root's themes/ subdirectory, resolved explicitly via
	// resolvePaths(getenv, userHome, DefaultProfile) -- never guessed from
	// Paths.ConfigFile's own text. A named profile's Settings carries this
	// exact same value as the default profile's, so every profile shares
	// one themes/ location regardless of what either profile's own root
	// happens to be named (including a default root that itself ends in a
	// "profiles/<dir>" path segment of its own choosing, unrelated to a
	// profileRoot insertion). internal/tui reads this field directly
	// instead of recomputing theme.ThemesDir(Paths.ConfigFile) itself.
	ThemesDir string
	// Theme is the resolved theme (§11.6) this settings load selected:
	// config.toml's [ui] theme name resolved against the embedded built-ins
	// and any user theme discovered under ThemesDir above, via
	// theme.Resolve. Never nil -- an empty/unknown/unparseable name resolves
	// to theme.Default() (see ThemeReason for why, when it fell back).
	Theme *theme.Theme
	// ThemeReason is theme.Resolve's fallback explanation (task 019 shows
	// it to the user on first paint) -- "" when nothing was configured or
	// the configured name resolved cleanly.
	ThemeReason string
	// EnvOverrides records, for this Load/LoadFrom call, which schema keys
	// (by Field.FullKey(), e.g. "ui.ascii") had their config.toml value
	// overridden by a set environment variable (§6.5: "Environment always
	// outranks the file"), and which variable did it. Only keys with an
	// actual override present in THIS environment are listed -- an unset
	// DECK_ASCII/DECK_MOUSE leaves the file's value in place and is not an
	// override, matching boolEnv's own "" means "defer to fallback" rule
	// above. Nil when nothing in this environment overrode anything.
	EnvOverrides map[string]string
	// File holds this Load/LoadFrom call's config.toml contents exactly as
	// parsed by loadConfigFile, before any DECK_* environment override is
	// applied (§6.5: environment overrides the running value, never the
	// file). Present independent of whether the file existed -- a missing
	// file yields Schema's defaults here too, matching the rest of Settings.
	// Requirement 21: a save must edit this value, never the one env may
	// have substituted into Settings' own same-named fields above.
	File FileConfig
	// BrokenConfig is the config.toml that exists but could not be read or
	// parsed, so these settings hold the defaults plus the environment
	// overrides in its place. Only LoadForHook sets it: every other load
	// returns the file's error instead.
	BrokenConfig string
}

// Load reads only documented DECK_ controls from env, resolving to the
// default profile (this entry point has no positional argument to offer).
func Load() (Settings, error) { return LoadFrom(os.Getenv, os.UserHomeDir) }

// LoadFrom exists to make environment resolution independently testable.
// It resolves the active profile from DECK_PROFILE alone; LoadFromProfile
// is the form that also honours a positional CLI argument ahead of it.
func LoadFrom(getenv func(string) string, userHome func() (string, error)) (Settings, error) {
	return LoadFromProfile(getenv, userHome, "")
}

// ResolveProfileName resolves which profile a launch selects, per SPEC
// §3.4's stated precedence: the positional CLI argument first, then
// DECK_PROFILE, then DefaultProfile. An empty DECK_PROFILE is unset, never
// an (invalid) empty profile name -- callers never see "" out of this
// function.
func ResolveProfileName(positional string, getenv func(string) string) string {
	if positional != "" {
		return positional
	}
	if env := getenv("DECK_PROFILE"); env != "" {
		return env
	}
	return DefaultProfile
}

// LoadFromProfile is LoadFrom's positional-argument-aware form: positional
// is deck's optional `deck [<profile>]` CLI argument (SPEC §3.4), resolved
// against DECK_PROFILE and DefaultProfile by ResolveProfileName ahead of
// everything else this function does. Every other rule -- env overrides,
// file loading, theme resolution -- is identical to LoadFrom, just against
// the resolved profile's own paths and socket.
func LoadFromProfile(getenv func(string) string, userHome func() (string, error), positional string) (Settings, error) {
	return loadSettings(getenv, userHome, positional, false)
}

// LoadForHook is LoadFromProfile for `deck _hook` (SPEC §6.5): a config.toml
// that exists but cannot be read or parsed does not fail the load. The
// defaults stand in for the whole file and BrokenConfig names it. Every other
// error is LoadFromProfile's own.
func LoadForHook(getenv func(string) string, userHome func() (string, error), positional string) (Settings, error) {
	return loadSettings(getenv, userHome, positional, true)
}

// loadSettings is the body of LoadFromProfile and LoadForHook;
// tolerateBrokenFile is the latter's rule.
func loadSettings(getenv func(string) string, userHome func() (string, error), positional string, tolerateBrokenFile bool) (Settings, error) {
	profile := ResolveProfileName(positional, getenv)
	paths, err := resolvePaths(getenv, userHome, profile)
	if err != nil {
		return Settings{}, err
	}
	// defaultPaths is the DEFAULT profile's own resolved paths -- always
	// the flat/unnamed layout unchanged (profileRoot's no-op case),
	// regardless of which profile is actually launching or what its own
	// DECK_HOME happens to be named. DataRoot (a pane's DECK_HOME, SPEC
	// §6.1) and the shared themes/ directory (SPEC §3.4, R152/R157) both
	// derive from it explicitly here, rather than either being guessed
	// from the currently-resolved profile's own Paths.ConfigFile text.
	defaultPaths, err := resolvePaths(getenv, userHome, DefaultProfile)
	if err != nil {
		return Settings{}, err
	}
	clock, err := NewClock(getenv("DECK_CLOCK"), getenv("DECK_CLOCK_STEP"))
	if err != nil {
		return Settings{}, err
	}
	// A frozen clock is shared under the resolved data root even when DECK_HOME
	// is unset, so every process using the same normal installation agrees.
	clock.sharedPath = filepath.Join(paths.Home, "clock.now")
	settings := Settings{Paths: paths, DataRoot: defaultPaths.DataDir, Profile: profile, Clock: clock, IDs: NewIDGenerator(getenv("DECK_ID_SEED"))}
	if err := applyIntervalEnv(getenv, &settings); err != nil {
		return Settings{}, err
	}
	if settings.Socket, err = resolveSocket(getenv, profile); err != nil {
		return Settings{}, err
	}
	fileCfg, broken, err := readConfigFile(paths.ConfigFile, tolerateBrokenFile)
	if err != nil {
		return Settings{}, err
	}
	settings.BrokenConfig = broken
	applyFileConfig(&settings, fileCfg)
	envOverrides, err := applyEnvOverrides(getenv, &settings)
	if err != nil {
		return Settings{}, err
	}
	settings.ThemesDir = theme.ThemesDir(defaultPaths.ConfigFile)
	userThemes, userErrs := theme.DiscoverUserThemes(settings.ThemesDir)
	settings.Theme, settings.ThemeReason = theme.Resolve(userThemes, userErrs, fileCfg.Theme)
	if len(envOverrides) > 0 {
		settings.EnvOverrides = envOverrides
	}
	return settings, nil
}

// readConfigFile is loadConfigFile for one load. With tolerateBroken, a file
// that cannot be read or parsed yields the defaults and its path as broken,
// never a partly applied file and never an error.
func readConfigFile(path string, tolerateBroken bool) (cfg FileConfig, broken string, err error) {
	cfg, err = loadConfigFile(path)
	if err != nil && tolerateBroken {
		return defaultFileConfig(), path, nil
	}
	return cfg, "", err
}

// applyEnvOverrides runs the display override and then every registered
// override step against settings, in order, and returns the record of which
// environment variables took effect. The first failing step is the error.
func applyEnvOverrides(getenv func(string) string, settings *Settings) (map[string]string, error) {
	envOverrides := map[string]string{}
	if err := applyDisplayEnv(getenv, settings, envOverrides); err != nil {
		return nil, err
	}
	for _, step := range envOverrideSteps {
		if err := step(getenv, settings, envOverrides); err != nil {
			return nil, err
		}
	}
	return envOverrides, nil
}

// applyIntervalEnv resolves the four DECK_*_MS interval variables, in the
// order they are validated (the first bad one is the error reported).
func applyIntervalEnv(getenv func(string) string, settings *Settings) error {
	intervals := []struct {
		env      string
		fallback int
		dst      *time.Duration
	}{
		{"DECK_RECONCILE_MS", DefaultReconcileMS, &settings.Reconcile},
		{"DECK_PREVIEW_MS", DefaultPreviewMS, &settings.Preview},
		{"DECK_CONFIG_POLL_MS", DefaultConfigPollMS, &settings.ConfigPoll},
		{"DECK_UNDO_MS", DefaultUndoMS, &settings.Undo},
		{"DECK_DELETE_GRACE_MS", DefaultDeleteGraceMS, &settings.DeleteGrace},
	}
	for _, interval := range intervals {
		value, err := milliseconds(getenv(interval.env), interval.fallback, interval.env)
		if err != nil {
			return err
		}
		*interval.dst = value
	}
	return nil
}

// resolveSocket picks the tmux socket name: DECK_TMUX_SOCKET always wins
// outright (SPEC §3.4); otherwise the default profile keeps socket "deck"
// byte-for-byte and any named profile derives "deck-<name>".
func resolveSocket(getenv func(string) string, profile string) (string, error) {
	socket := getenv("DECK_TMUX_SOCKET")
	if socket == "" {
		socket = DefaultSocket
		if profile != DefaultProfile {
			socket = "deck-" + profile
		}
	}
	if strings.ContainsAny(socket, "/\x00") {
		return "", fmt.Errorf("DECK_TMUX_SOCKET must be a tmux socket name, not a path")
	}
	return socket, nil
}

// applyFileConfig copies the settings that come straight from the config
// file; the environment overrides then apply on top of them.
func applyFileConfig(settings *Settings, fileCfg FileConfig) {
	settings.StaleAfter = fileCfg.StaleAfter
	settings.CaptureMinInterval = fileCfg.CaptureMinInterval
	settings.AllowYolo = fileCfg.AllowYolo
	settings.YoloDefault = fileCfg.YoloDefault
	settings.Env = fileCfg.Env
	settings.DefaultGroupFirst = fileCfg.DefaultGroupFirst
	settings.PreLaunch = fileCfg.PreLaunch
	settings.PostDestroy = fileCfg.PostDestroy
	settings.Agent = fileCfg.Agent
	settings.EventHook = fileCfg.EventHook
	settings.EventHookDefault = fileCfg.EventHookDefault
	settings.AdoptHarnessNames = fileCfg.AdoptHarnessNames
	settings.Bookmarks = fileCfg.Bookmarks
	settings.UpdateCheck = fileCfg.UpdateCheck
	settings.AutoUpdate = fileCfg.AutoUpdate
	settings.SkillAutoUpdate = fileCfg.SkillAutoUpdate
	settings.NoteTimeout = fileCfg.NoteTimeout
	settings.OutputBucket = fileCfg.OutputBucket
	settings.EventHookEvents = slices.Clone(fileCfg.EventHookEvents)
	settings.EventHookTimeout = fileCfg.EventHookTimeout
	settings.SortOrder = fileCfg.SortOrder
	settings.RecentCwdLimit = fileCfg.RecentCwdLimit
	settings.Mouse = fileCfg.Mouse
	settings.PreviewFit = fileCfg.PreviewFit
	settings.AttachOnNew = fileCfg.AttachOnNew
	settings.AttachOnClick = fileCfg.AttachOnClick
	settings.SelectOnDrag = fileCfg.SelectOnDrag
	settings.AttachOnResume = fileCfg.AttachOnResume
	settings.PreviewPaint = fileCfg.PreviewPaint
	settings.TmuxMouse = fileCfg.TmuxMouse
	settings.EventRetentionDays = fileCfg.EventRetentionDays
	settings.File = fileCfg
}

// boolOverride resolves one boolean setting from its DECK_ variable, falling
// back to fallback when unset, and records the override under key when the
// variable is set.
func boolOverride(getenv func(string) string, env, key string, fallback bool, overrides map[string]string) (bool, error) {
	raw := getenv(env)
	value, err := boolEnv(raw, fallback, env)
	if err != nil {
		return false, err
	}
	if raw != "" {
		overrides[key] = env
	}
	return value, nil
}

// applyDisplayEnv resolves the display variables that have no config-file
// override of their own except DECK_ASCII: DECK_ASCII, DECK_ANIM,
// DECK_COLOR (NO_COLOR when unset) and DECK_COLOR_DEPTH.
func applyDisplayEnv(getenv func(string) string, settings *Settings, overrides map[string]string) error {
	var err error
	if settings.ASCII, err = boolOverride(getenv, "DECK_ASCII", "ui.ascii", settings.File.ASCII, overrides); err != nil {
		return err
	}
	if settings.Animation, err = boolEnv(getenv("DECK_ANIM"), true, "DECK_ANIM"); err != nil {
		return err
	}
	settings.Color = getenv("NO_COLOR") == ""
	if raw := getenv("DECK_COLOR"); raw != "" {
		if settings.Color, err = boolEnv(raw, true, "DECK_COLOR"); err != nil {
			return err
		}
	}
	settings.ColorDepth, err = colorDepthEnv(getenv("DECK_COLOR_DEPTH"))
	return err
}

// envOverrideStep applies one environment override on top of the file
// config already copied into the Settings.
type envOverrideStep func(getenv func(string) string, settings *Settings, overrides map[string]string) error

// boolOverrideStep builds the step for a boolean setting whose file value is
// already in *field.
func boolOverrideStep(env, key string, field func(*Settings) *bool) envOverrideStep {
	return func(getenv func(string) string, settings *Settings, overrides map[string]string) error {
		dst := field(settings)
		value, err := boolOverride(getenv, env, key, *dst, overrides)
		if err != nil {
			return err
		}
		*dst = value
		return nil
	}
}

// envOverrideSteps lists the overrides in the order they are validated.
var envOverrideSteps = []envOverrideStep{
	boolOverrideStep("DECK_MOUSE", "ui.mouse", func(s *Settings) *bool { return &s.Mouse }),
	boolOverrideStep("DECK_PREVIEW_FIT", "ui.preview_fit", func(s *Settings) *bool { return &s.PreviewFit }),
	boolOverrideStep("DECK_ATTACH_ON_NEW", "ui.attach_on_new", func(s *Settings) *bool { return &s.AttachOnNew }),
	boolOverrideStep("DECK_ATTACH_ON_CLICK", "ui.attach_on_click", func(s *Settings) *bool { return &s.AttachOnClick }),
	boolOverrideStep("DECK_SELECT_ON_DRAG", "ui.select_on_drag", func(s *Settings) *bool { return &s.SelectOnDrag }),
	boolOverrideStep("DECK_BOOKMARKS", "bookmarks", func(s *Settings) *bool { return &s.Bookmarks }),
	boolOverrideStep("DECK_UPDATE_CHECK", "update_check", func(s *Settings) *bool { return &s.UpdateCheck }),
	boolOverrideStep("DECK_AUTO_UPDATE", "auto_update", func(s *Settings) *bool { return &s.AutoUpdate }),
	boolOverrideStep("DECK_ATTACH_ON_RESUME", "ui.attach_on_resume", func(s *Settings) *bool { return &s.AttachOnResume }),
	previewPaintOverride,
	boolOverrideStep("DECK_TMUX_MOUSE", "tmux_mouse", func(s *Settings) *bool { return &s.TmuxMouse }),
	interactiveIntervalOverride,
	interactiveTransportOverride,
	noteTimeoutOverride,
	outputBucketOverride,
}

func noteTimeoutOverride(getenv func(string) string, settings *Settings, overrides map[string]string) error {
	raw := getenv("DECK_NOTE_TIMEOUT")
	if raw == "" {
		return nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return fmt.Errorf("DECK_NOTE_TIMEOUT must be a positive integer in seconds")
	}
	settings.NoteTimeout = time.Duration(value) * time.Second
	overrides["ui.note_timeout"] = "DECK_NOTE_TIMEOUT"
	return nil
}

func outputBucketOverride(getenv func(string) string, settings *Settings, overrides map[string]string) error {
	raw := getenv("DECK_OUTPUT_BUCKET")
	if raw == "" {
		return nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return fmt.Errorf("DECK_OUTPUT_BUCKET must be a positive integer in seconds")
	}
	settings.OutputBucket = time.Duration(value) * time.Second
	overrides["ui.output_bucket"] = "DECK_OUTPUT_BUCKET"
	return nil
}

func previewPaintOverride(getenv func(string) string, settings *Settings, overrides map[string]string) error {
	raw := getenv("DECK_PREVIEW_PAINT")
	if raw == "" {
		return nil
	}
	value, err := previewPaintEnv(raw)
	if err != nil {
		return err
	}
	settings.PreviewPaint = value
	overrides["ui.preview_paint"] = "DECK_PREVIEW_PAINT"
	return nil
}

func interactiveIntervalOverride(getenv func(string) string, settings *Settings, overrides map[string]string) error {
	raw := getenv("DECK_INTERACTIVE_MS")
	value, err := milliseconds(raw, int(settings.File.InteractiveInterval/time.Millisecond), "DECK_INTERACTIVE_MS")
	if err != nil {
		return err
	}
	settings.InteractiveInterval = value
	if raw != "" {
		overrides["interactive_ms"] = "DECK_INTERACTIVE_MS"
	}
	return nil
}

func interactiveTransportOverride(getenv func(string) string, settings *Settings, overrides map[string]string) error {
	settings.InteractiveTransport = settings.File.InteractiveTransport
	raw := getenv("DECK_INTERACTIVE_TRANSPORT")
	if raw == "" {
		return nil
	}
	value, err := interactiveTransportEnv(raw)
	if err != nil {
		return err
	}
	settings.InteractiveTransport = value
	overrides["interactive_transport"] = "DECK_INTERACTIVE_TRANSPORT"
	return nil
}

// CapturesDir returns the single, canonical location SPEC §9.4 reserves for
// a session's captured scrollback: $DECK_HOME/captures/<session id>/,
// "referenced by convention rather than by row -- so a missing capture file
// degrades to no replay, never to an error" (SPEC §9.4). Nothing in this
// tree writes into it yet (that is Phase 6's own deliverable); task 107's
// reap path is the first and, per that same convention, only caller that
// needs the path today, and it treats absence as the normal case, not a
// fault. home is Settings.Paths.Home (equivalently DataDir -- resolvePaths
// always sets them equal), never a session's own cwd.
func CapturesDir(home, sessionID string) string {
	return filepath.Join(home, "captures", sessionID)
}

// HistoryFile returns the single, canonical location SPEC §9.4 reserves for
// a shell session's per-command history file, under the deck data dir.
// Defining that path in exactly this one place -- rather than letting a
// future Phase 6 writer and today's reap path each grow their own guess --
// is what requirement 24's "reap leaves no trace" actually depends on:
// task 107's reap removes this path if it exists (SPEC never mandates a
// history file for anything but shell sessions, so absence here is the
// common case for agent sessions and is never an error). home is
// Settings.Paths.Home (equivalently DataDir).
func HistoryFile(home, sessionID string) string {
	return filepath.Join(home, "history", sessionID)
}

// UpdateCacheName is the file name of the shared update-check cache.
const UpdateCacheName = "update-check.json"

// UpdateCachePath is the shared update-check cache file for the environment,
// the same for every profile. It does not read the config file, so a broken
// config cannot hide where the update cache lives.
func UpdateCachePath(getenv func(string) string, userHome func() (string, error)) (string, error) {
	paths, err := resolvePaths(getenv, userHome, DefaultProfile)
	return paths.UpdateCache, err
}

// namesOwnDataRoot reports whether root (a DECK_HOME value) is the data root
// deck would use with DECK_HOME unset, $XDG_DATA_HOME/deck or else
// ~/.local/share/deck. Every deck pane carries that value (SPEC §6.1), so it
// must resolve the same paths the launching deck did. False when the home
// directory is needed for the comparison and cannot be found.
func namesOwnDataRoot(root string, getenv func(string) string, userHome func() (string, error)) bool {
	data := getenv("XDG_DATA_HOME")
	if data == "" {
		home, err := userHome()
		if err != nil {
			return false
		}
		data = filepath.Join(home, ".local", "share")
	}
	return filepath.Clean(root) == filepath.Join(data, "deck")
}

// resolvePaths resolves Paths for the given (already-resolved) profile
// name: the default profile is the flat layout unchanged, byte-for-byte;
// any other name gets "profiles/<name>" inserted after "deck/" in XDG mode,
// or after DECK_HOME directly, per SPEC §3.4's table. A DECK_HOME that names
// deck's own data root counts as unset (XDG mode). It never validates
// name -- ValidateProfileName is the one validator SPEC §3.4 names, and
// every caller here runs it (or accepts DefaultProfile, which always
// passes) before resolvePaths is reached.
func resolvePaths(getenv func(string) string, userHome func() (string, error), profile string) (Paths, error) {
	if root := getenv("DECK_HOME"); root != "" && !namesOwnDataRoot(root, getenv, userHome) {
		shared := filepath.Join(root, UpdateCacheName)
		root = profileRoot(root, profile)
		return Paths{Home: root, DataDir: root, ConfigFile: filepath.Join(root, "config.toml"), LogDir: filepath.Join(root, "log"), StateDB: filepath.Join(root, "state.db"), UpdateCache: shared}, nil
	}
	home, err := userHome()
	if err != nil {
		return Paths{}, fmt.Errorf("resolve home directory: %w", err)
	}
	data := getenv("XDG_DATA_HOME")
	if data == "" {
		data = filepath.Join(home, ".local", "share")
	}
	config := getenv("XDG_CONFIG_HOME")
	if config == "" {
		config = filepath.Join(home, ".config")
	}
	state := getenv("XDG_STATE_HOME")
	if state == "" {
		state = filepath.Join(home, ".local", "state")
	}
	data = profileRoot(filepath.Join(data, "deck"), profile)
	configDeck := profileRoot(filepath.Join(config, "deck"), profile)
	stateDeck := profileRoot(filepath.Join(state, "deck"), profile)
	cache := getenv("XDG_CACHE_HOME")
	if cache == "" {
		cache = filepath.Join(home, ".cache")
	}
	return Paths{Home: data, DataDir: data, ConfigFile: filepath.Join(configDeck, "config.toml"), LogDir: filepath.Join(stateDeck, "log"), StateDB: filepath.Join(data, "state.db"), UpdateCache: filepath.Join(cache, "deck", UpdateCacheName)}, nil
}

// profileRoot inserts "profiles/<name>" after root for any profile other
// than the default/unnamed one (SPEC §3.4's table): the default profile is
// the flat layout, byte-for-byte, and profiles/default/ is never created.
func profileRoot(root, profile string) string {
	if profile == "" || profile == DefaultProfile {
		return root
	}
	return filepath.Join(root, "profiles", profile)
}

// ProfilesRoot returns the data root's profiles/ directory (SPEC §3.4):
// $XDG_DATA_HOME/deck/profiles/, or $DECK_HOME/profiles/ -- independent of
// which profile the caller is currently launching. ProfileExists,
// KnownProfiles and CreateProfile all resolve a specific profile's own
// directory beneath this same root.
func ProfilesRoot(getenv func(string) string, userHome func() (string, error)) (string, error) {
	root, err := DataRoot(getenv, userHome)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "profiles"), nil
}

// DataRoot returns the data root every profile nests under (SPEC §3.4):
// $DECK_HOME, or $XDG_DATA_HOME/deck -- the default profile's own data
// directory, whichever profile the caller is launching. It is what a
// pane's DECK_HOME names (SPEC §6.1: DECK_HOME and DECK_PROFILE "name the
// data root and the profile a hook writes to"), so that _hook, resolving
// DECK_PROFILE beneath it with this same resolver, lands on the very
// profile directory that launched the pane rather than a
// profiles/<name>/profiles/<name>/ nested one.
func DataRoot(getenv func(string) string, userHome func() (string, error)) (string, error) {
	defaultPaths, err := resolvePaths(getenv, userHome, DefaultProfile)
	if err != nil {
		return "", err
	}
	return defaultPaths.DataDir, nil
}

// ProfileExists reports whether profile already has a directory under the
// data root's profiles/ (SPEC §3.4: "whether a profile exists is a
// directory scan ... there is no registry to drift from the disk").
// DefaultProfile (and "", which ResolveProfileName never actually
// produces) always exists -- it is the flat layout, and profiles/default/
// is never created or looked for.
func ProfileExists(getenv func(string) string, userHome func() (string, error), profile string) (bool, error) {
	if profile == "" || profile == DefaultProfile {
		return true, nil
	}
	root, err := ProfilesRoot(getenv, userHome)
	if err != nil {
		return false, err
	}
	info, err := os.Stat(filepath.Join(root, profile))
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	return info.IsDir(), nil
}

// KnownProfiles lists every already-known profile name, default first, for
// SPEC §3.4's creation prompt ("known: default, work"): default (always
// known) followed by every directory found under the data root's
// profiles/, sorted. This is a bare directory listing -- no name
// validation and no state.db is opened; --profiles' own listing (task 015)
// is the one place an invalid directory name is filtered and flagged.
func KnownProfiles(getenv func(string) string, userHome func() (string, error)) ([]string, error) {
	root, err := ProfilesRoot(getenv, userHome)
	if err != nil {
		return nil, err
	}
	known := []string{DefaultProfile}
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return known, nil
		}
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	return append(known, names...), nil
}

// CreateProfile makes a not-yet-existing profile's config, data and log
// directories together (SPEC §3.4), then copies the default profile's
// config.toml once, if it has one, so the two files are independent from
// then on -- a missing default config leaves the new profile with none
// either, never an error. state.db and log/'s own contents are left to the
// normal first-launch path (store.Open, audit.New), exactly as SPEC
// states; this only makes the directories and copies the one file. Callers
// (cmd/deck) run this only after SPEC's confirm-if-unknown prompt answered
// "y" -- it never itself asks or checks ProfileExists, and two concurrent
// launches can legitimately both reach here for the same not-yet-known
// profile (both saw ProfileExists == false, or the directory appeared only
// while each was independently waiting on its own confirmation prompt).
// The directory MkdirAlls above are already idempotent under that race.
// The config.toml copy is the one step that would not be without care: a
// second launch's plain read-then-write would silently overwrite whatever
// bytes the first launch's owner (or its user, editing config.toml between
// launch and this profile's next start) had already put there. The
// os.OpenFile(O_CREATE|O_EXCL) below makes "copy the default config" a
// single race-safe create-if-absent: at most one caller's Write ever lands,
// and every later caller -- including one whose confirmation prompt raced
// against, and lost to, another launch's whole CreateProfile -- silently
// keeps whatever the winner (or its editor) left in place instead of
// clobbering it.
func CreateProfile(getenv func(string) string, userHome func() (string, error), profile string) error {
	paths, err := resolvePaths(getenv, userHome, profile)
	if err != nil {
		return err
	}
	defaultPaths, err := resolvePaths(getenv, userHome, DefaultProfile)
	if err != nil {
		return err
	}
	if err := makeProfileDirs(paths, profile); err != nil {
		return err
	}
	return copyDefaultConfig(defaultPaths.ConfigFile, paths.ConfigFile, profile)
}

// makeProfileDirs creates a profile's data, config and log directories
// (idempotent: MkdirAll tolerates a racing launch having made them first).
func makeProfileDirs(paths Paths, profile string) error {
	if err := os.MkdirAll(paths.DataDir, 0o700); err != nil {
		return fmt.Errorf("create profile %q data directory: %w", profile, err)
	}
	if err := os.MkdirAll(filepath.Dir(paths.ConfigFile), 0o700); err != nil {
		return fmt.Errorf("create profile %q config directory: %w", profile, err)
	}
	if err := os.MkdirAll(paths.LogDir, 0o700); err != nil {
		return fmt.Errorf("create profile %q log directory: %w", profile, err)
	}
	return nil
}

// copyDefaultConfig copies the default profile's config file src to the new
// profile's dst at most once: a missing src copies nothing, and an
// already-present dst is left exactly as found (see CreateProfile).
func copyDefaultConfig(src, dst, profile string) error {
	data, err := os.ReadFile(src) //nolint:gosec // G304: src is the resolved default profile's config.toml path
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read default profile config: %w", err)
	}
	file, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) //nolint:gosec // G304: dst is the resolved profile's config.toml path
	if err != nil {
		if os.IsExist(err) {
			// Another launch (or a lost confirmation race against one) already
			// created this profile's config.toml -- possibly already edited by
			// now. Leave it exactly as found; the default copy happens at most
			// once per profile, ever, no matter how many launches raced here.
			return nil
		}
		return fmt.Errorf("create profile %q config: %w", profile, err)
	}
	if _, err := file.Write(data); err != nil {
		return fmt.Errorf("copy default config for profile %q: %w", profile, errors.Join(err, file.Close()))
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("copy default config for profile %q: %w", profile, err)
	}
	return nil
}

func milliseconds(raw string, fallback int, name string) (time.Duration, error) {
	if raw == "" {
		return time.Duration(fallback) * time.Millisecond, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer in milliseconds", name)
	}
	return time.Duration(value) * time.Millisecond, nil
}

func boolEnv(raw string, fallback bool, name string) (bool, error) {
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s must be true or false: %w", name, err)
	}
	return value, nil
}

// colorDepthEnv validates DECK_COLOR_DEPTH. An unset variable resolves to ""
// (auto-detect from the terminal); any set value other than the two
// documented ones is a stated error naming the variable, never a silent
// default.
func colorDepthEnv(raw string) (string, error) {
	switch raw {
	case "", "truecolor", "16":
		return raw, nil
	default:
		return "", fmt.Errorf("DECK_COLOR_DEPTH must be truecolor or 16, got %q", raw)
	}
}

// interactiveTransportEnv validates DECK_INTERACTIVE_TRANSPORT (II-5). It is
// only ever called with a non-empty raw value (LoadFrom's own "" check
// guards the call), so unlike colorDepthEnv there is no "unset" case to
// resolve here -- an unset variable simply leaves fileCfg's own value in
// place.
func interactiveTransportEnv(raw string) (string, error) {
	switch raw {
	case "pipe", "capture":
		return raw, nil
	default:
		return "", fmt.Errorf("DECK_INTERACTIVE_TRANSPORT must be pipe or capture, got %q", raw)
	}
}

// previewPaintEnv validates DECK_PREVIEW_PAINT the same way
// interactiveTransportEnv validates its own variable: an unrecognised value
// is a stated error naming the variable, never a silent fallback to the
// default. Silently accepting "no" or "true" here would be worse than
// erroring, because the whole point of the override is to compare modes --
// a typo that quietly selected the default would look like the mode under
// test producing the default's output.
func previewPaintEnv(raw string) (string, error) {
	switch raw {
	case "fit", "nofit", "bg", "off":
		return raw, nil
	default:
		return "", fmt.Errorf("DECK_PREVIEW_PAINT must be one of fit, nofit, bg, off, got %q", raw)
	}
}

// Clock freezes wall time when DECK_CLOCK is set. Elapsed intentionally uses
// time.Since, whose monotonic component is unaffected by this frozen wall clock.
type Clock struct {
	frozen     bool
	base       time.Time
	step       time.Duration
	start      time.Time
	sharedPath string
	mu         sync.Mutex
	ticks      int64
}

// NewClock builds the process clock from DECK_CLOCK (wall, RFC3339; empty
// means the real clock) and DECK_CLOCK_STEP (step, a positive Go duration;
// empty means no per-call advance).
func NewClock(wall, step string) (*Clock, error) {
	clock := &Clock{start: time.Now()}
	if step != "" {
		var err error
		clock.step, err = time.ParseDuration(step)
		if err != nil || clock.step <= 0 {
			return nil, errors.New("DECK_CLOCK_STEP must be a positive Go duration")
		}
	}
	if wall == "" {
		return clock, nil
	}
	parsed, err := time.Parse(time.RFC3339, wall)
	if err != nil {
		return nil, fmt.Errorf("DECK_CLOCK must be RFC3339: %w", err)
	}
	clock.frozen, clock.base = true, parsed
	return clock, nil
}

// Now returns the current time: the real time for an unfrozen clock,
// otherwise the frozen time (the shared clock file when one is configured,
// else the base plus the recorded ticks times the step).
func (c *Clock) Now() time.Time {
	if !c.frozen {
		return time.Now()
	}
	if c.sharedPath != "" {
		if raw, err := os.ReadFile(c.sharedPath); err == nil {
			if shared, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(raw))); err == nil {
				return shared
			}
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.base.Add(time.Duration(c.ticks) * c.step)
}

// StepEnabled reports whether an on-demand step has both a frozen base and a
// positive increment. A running deck client exposes that operation through
// SIGUSR1; clocks without both DECK_CLOCK and DECK_CLOCK_STEP do not claim the
// signal or alter normal process signal handling.
func (c *Clock) StepEnabled() bool { return c.frozen && c.step > 0 }

// Advance moves a frozen clock one configured step and returns its new wall time.
// Clocks loaded through Load persist the resulting absolute instant under the
// resolved data root, so already-running clients and later subprocesses agree.
func (c *Clock) Advance() time.Time {
	value, _ := c.AdvanceShared()
	return value
}

// AdvanceShared is the error-reporting form for clock-control tooling and tests.
func (c *Clock) AdvanceShared() (time.Time, error) {
	if !c.frozen || c.step == 0 {
		return c.Now(), nil
	}
	if c.sharedPath == "" {
		c.mu.Lock()
		c.ticks++
		value := c.base.Add(time.Duration(c.ticks) * c.step)
		c.mu.Unlock()
		return value, nil
	}
	return c.advanceSharedFile()
}

// advanceSharedFile steps the clock persisted at sharedPath under an
// exclusive flock, so concurrent clients each advance it exactly once.
func (c *Clock) advanceSharedFile() (time.Time, error) {
	if err := os.MkdirAll(filepath.Dir(c.sharedPath), 0o700); err != nil {
		return c.Now(), fmt.Errorf("create shared clock directory: %w", err)
	}
	lock, err := os.OpenFile(c.sharedPath+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return c.Now(), fmt.Errorf("open shared clock lock: %w", err)
	}
	defer func() { _ = lock.Close() }() // lock handle holds no data; closing releases the flock
	if err := lockFile(lock); err != nil {
		return c.Now(), err
	}
	defer unlockFile(lock)
	current := c.Now()
	value := current.Add(c.step)
	if err := c.publishShared(value); err != nil {
		return current, err
	}
	return value, nil
}

// publishShared atomically replaces the shared clock file with value.
func (c *Clock) publishShared(value time.Time) error {
	temporary := c.sharedPath + ".tmp-" + strconv.Itoa(os.Getpid())
	if err := os.WriteFile(temporary, []byte(value.Format(time.RFC3339Nano)+"\n"), 0o600); err != nil {
		return fmt.Errorf("write shared clock: %w", err)
	}
	if err := os.Rename(temporary, c.sharedPath); err != nil {
		_ = os.Remove(temporary)
		return fmt.Errorf("publish shared clock: %w", err)
	}
	return nil
}

func lockFile(file *os.File) error {
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("lock shared clock: %w", err)
	}
	return nil
}

func unlockFile(file *os.File) { _ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN) }

// Elapsed is always an actual monotonic elapsed duration, including with DECK_CLOCK.
func (c *Clock) Elapsed() time.Duration { return time.Since(c.start) }

// IDGenerator produces RFC 4122 version-4-shaped UUIDs. A seed trades random
// entropy for repeatability, solely for deterministic rendering and test runs.
type IDGenerator struct {
	seed    string
	reader  io.Reader
	mu      sync.Mutex
	counter uint64
}

// NewIDGenerator returns a UUID generator: random when seed is empty,
// deterministic from seed otherwise.
func NewIDGenerator(seed string) *IDGenerator {
	return &IDGenerator{seed: seed, reader: rand.Reader}
}

// UUID returns the next identifier; with a seed the sequence is
// reproducible, without one each call reads crypto/rand.
func (g *IDGenerator) UUID() (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	bytes := make([]byte, 16)
	if g.seed == "" {
		if _, err := io.ReadFull(g.reader, bytes); err != nil {
			return "", fmt.Errorf("generate UUID: %w", err)
		}
	} else {
		g.counter++
		digest := sha256.Sum256([]byte(g.seed + "\x00" + strconv.FormatUint(g.counter, 10)))
		copy(bytes, digest[:16])
	}
	bytes[6] = (bytes[6] & 0x0f) | 0x40
	bytes[8] = (bytes[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", bytes[:4], bytes[4:6], bytes[6:8], bytes[8:10], bytes[10:16]), nil
}

// UpdateCheckEnabled reports whether the daily update check may run:
// update_check is on, or auto_update is on (auto_update implies the check,
// SPEC §6.5). It is the one place that rule lives.
func (s Settings) UpdateCheckEnabled() bool { return s.UpdateCheck || s.AutoUpdate }

// OutputBucketIndex is the output-clock bucket a Unix-millisecond instant
// falls in for a bucket of the given width (R304, R306). The output clock
// (which receives tmux's whole-second window_activity), the activity sort
// (which reads last_output_at, written as that second in milliseconds) and
// every other reader share it, so they agree on every bucket boundary for a
// whole-second or a fractional width alike. The division is floor(instant /
// width) in exact nanoseconds, so a width with a sub-millisecond fraction
// (2.000000001s) keeps every boundary where the configured duration puts it;
// past the int64 nanosecond range it falls back to big.Int, so it never
// overflows. A width under MinOutputBucket means the minimum, never a
// division by zero.
func OutputBucketIndex(unixMillis int64, width time.Duration) int64 {
	if width < MinOutputBucket {
		width = MinOutputBucket
	}
	nanosPerMilli := int64(time.Millisecond)
	divisor := int64(width)
	if limit := int64(math.MaxInt64) / nanosPerMilli; unixMillis >= -limit && unixMillis <= limit {
		nanos := unixMillis * nanosPerMilli
		index := nanos / divisor
		if nanos%divisor != 0 && nanos < 0 {
			index--
		}
		return index
	}
	// Past the year 2262 the nanosecond instant leaves int64; big.Int's
	// Euclidean division equals floor division for a positive divisor.
	nanos := new(big.Int).Mul(big.NewInt(unixMillis), big.NewInt(nanosPerMilli))
	return new(big.Int).Div(nanos, big.NewInt(divisor)).Int64()
}
