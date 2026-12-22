package features

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/cucumber/godog"
	"github.com/n-orlov/deck/internal/tmux"
)

// ScenarioHarness owns every externally visible resource used by one Gherkin
// scenario. It intentionally uses only the released binary and tmux commands:
// feature steps remain a black-box consumer of deck.
type ScenarioHarness struct {
	Home   string
	Socket string
	Binary string

	// tmuxSpawnWindowCount/Seconds/Lines hold the last measured tmux spawn
	// window (tmux_spawn_budget_test.go).
	tmuxSpawnWindowCount   int
	tmuxSpawnWindowSeconds int
	tmuxSpawnWindowLines   []string

	// ctlLast and ctlEnv are the last `deck ... -ctl ...` run and the extra
	// environment it gets (ctl_surface_test.go).
	ctlLast *ctlRun
	ctlEnv  []string

	clients      []*ScreenDriver
	namedClients map[string]*ScreenDriver
	workingDir   string
	// notedTurns maps a session name to the last turn its conversation had
	// saved when noteLastSavedTurnsBeforeResume ran, the history a later
	// resume must replay (replay_steps_test.go). Never logged: it is pane text.
	notedTurns map[string]string
	// promptAliases maps a scenario's alias for a synthetic first prompt to
	// the value promptValue minted, so the scenario file never holds it.
	promptAliases map[string]string
	// paneText is what the scenario's screens handed out once its panes
	// carried conversation text, and savedTurns every turn its
	// conversations saved (pane_text_withholding_test.go): the scrub
	// withholds both from every failure message.
	paneText   *paneTextLedger
	savedTurns map[string]struct{}
	// sessionNameAliases maps a scenario's label for an unnamed session to the
	// row id deck gave it (clientCreatesUnnamedAgentSession).
	sessionNameAliases map[string]string
	// sessionNameHistory maps every session name a tracked scenario has seen
	// to the row id (snapshotSessionNames), trackSessionNames turns it on.
	sessionNameHistory map[string]string
	trackSessionNames  bool
	sentinel           []byte
	databaseFixture    []byte
	newerRefusal       string
	// v1FixtureSessionID, when set by v1DatabaseFixtureWithSession, is the id
	// a fixture inserted directly into a v1 sessions table before the
	// released binary opened and migrated the database (task 010), so a
	// later step can prove the row was migrated in place rather than
	// recreated.
	v1FixtureSessionID string
	// agentPATHDir, when set by fakeClaudeOnPATHForFutureClients, is prepended
	// to a real PATH for every subsequently started named client, so a real
	// coding-agent session can find its fixture-provided binary without ever
	// hiding the real tmux/go that the harness itself still needs.
	agentPATHDir string
	// agentHOMEDir, when set by fakeClaudeOnPATHForFutureClients, is passed as
	// HOME for every subsequently started named client, so a fixture's
	// per-conversation transcript (cmd/fake-claude's transcriptPath) is written
	// under a scenario-scoped directory rather than the real developer's home.
	agentHOMEDir string
	// rememberedLaunchGenerations holds, per session name, the launch
	// generation a scenario step captured before a restart
	// (superseded_session_end_test.go), so a later step can deliver a hook
	// from the pane that restart replaced.
	rememberedLaunchGenerations map[string]string
	// staleHook holds the binary-A/binary-B fixture of
	// stale_hook_binding.feature (R204, #56).
	staleHook staleHookBinaries
	// fakeAgents holds fake-agent fixture drivers keyed by agent kind
	// ("claude"/"pi"), started directly (not through the deck binary) to prove
	// requirement 4's size-recording contract from the fixture's own
	// perspective. Tracked in clients too, so Close tears them down the same
	// way as every deck client.
	fakeAgents map[string]*ScreenDriver
	// fakeAgentFixtureBytes records, per agent kind, the exact on-disk byte
	// length of the requirement-5 preview fixture that kind's driver was
	// started with (task 114). The single render write on the fixture side
	// can arrive at this harness's pty reader split across more than one
	// 4096-byte Read (cmd/pty_driver_test.go's read loop), so "the pane has
	// rendered something" and "the pane has rendered the WHOLE fixture" are
	// different moments; polling the accumulated raw byte count against this
	// exact, known length is what tells the two apart deterministically
	// instead of guessing from a fixed sleep.
	fakeAgentFixtureBytes map[string]int
	// clientEnv holds scenario-scoped runtime controls that must be present in
	// every subsequently started released client (for example a frozen probe
	// clock). Steps set it before starting any client.
	clientEnv []string

	// observer is the long-lived state-database connection that
	// observedDatabase hands to the polling assertions racing a live undo or
	// delete grace window; Close releases it.
	observer *observedConnection

	// windowGeometrySnapshots and sizeLogSnapshots back task 022's preview.
	// feature invariant checks (requirement 21/27): a step captures a
	// private tmux window's own #{window_width}x#{window_height} (or a fake
	// agent's own SIGWINCH size-recording log content) under a label, and a
	// later step asserts the current value is byte-identical to it, proving
	// the preview capture engine never resized a pane or triggered a
	// SIGWINCH across whatever gestures ran in between.
	windowGeometrySnapshots map[string]string
	sizeLogSnapshots        map[string]string

	// windowOwnershipSnapshots backs task 314's (R54) no-op discriminator:
	// a tmux window user option value (internal/tmux/ownership.go's
	// @deck_isize_owner, a fresh random tag per claim) captured under a
	// label, proving a click that must be a no-op never re-claimed the
	// window at all.
	windowOwnershipSnapshots map[string]string

	// layoutSeamSnapshots and configTOMLSnapshots back features/layout_modes.feature
	// (task 030, requirement 38): the first captures the shared seam's own
	// rendered column so `<`/`>` clamping can be proven idempotent past
	// each end without hardcoding an expected column number, and the
	// second captures config.toml's own bytes (or their absence) so a
	// restart across layout_mode/sidebar_width keypresses can prove the
	// file never changed.
	layoutSeamSnapshots map[string]int
	configTOMLSnapshots map[string]string

	// statusRowSnapshots backs features/attention_sort.feature's `space`
	// non-vacuity check (requirements 31/32, task 026): a step captures
	// every session row's status-related columns under a label, and a
	// later step asserts the current values are byte-identical to it,
	// proving repeated `space` presses never write to the sessions table
	// (only m.selected moves).
	statusRowSnapshots map[string]string

	// preResumeConversationIDs backs features/status_recovery.feature's
	// in-session resume scenario (requirement 43/44): a step captures a
	// session's conversation_id immediately before firing fake-claude's
	// "resume" pane command, so a later step can assert the durable row
	// moved to a genuinely different, non-empty id rather than merely
	// re-reading whatever value happens to be there now.
	preResumeConversationIDs map[string]string

	// rememberedConversationIDs backs features/agent_session.feature's
	// early-restart scenario (R207, #70): a step captures a session's
	// conversation_id right after creation, so later steps can assert every
	// restart kept exactly that id (in the state row and in the launch
	// argv) rather than comparing the argv against whatever id the row
	// holds now, which a restart replacing both would still satisfy.
	rememberedConversationIDs map[string]string

	// previewContentSnapshots backs features/interactive_sidebar_wheel.feature
	// (task 003, R149): a step captures the preview panel's own rendered
	// text (previewRegion's slice of the frame, mouse_bindings_test.go) so
	// a later step can assert a sidebar-only gesture (a wheel notch over
	// the sidebar while interactive) never repainted the interactive grid
	// at all.
	previewContentSnapshots map[string]string

	// codexPaneAnnouncements backs features/codex_hooks.feature's B3
	// attribution check (task 008): a step captures a Codex pane's own
	// authoritative SessionStart identity -- its session_id AND its
	// transcript_path -- straight off cmd/fake-codex's own banner lines
	// (never off the state database), keyed by the scenario's session
	// name, so a later step can compare the STORED row and the PRODUCTION
	// transcript-path resolution against this independently-captured pair
	// rather than against each other.
	codexPaneAnnouncements map[string]codexPaneAnnouncement

	// Test seams exercise teardown's leak reporting without weakening the
	// default black-box lifecycle used by feature scenarios.
	tmuxProbe  func() bool
	removeHome func(string) error

	// namedDirectories and directoryFingerprints back requirement 29's
	// working-directory fingerprint harness (task 002): the former maps a
	// scenario-chosen label to a real directory path (populated today only
	// by the scratch-directory seeding step, and by a session's own cwd in
	// later tasks), the latter maps a fingerprint label to the snapshot
	// taken of that path, so a later step can assert byte-for-byte and
	// stat-for-stat identity without repeating the path.
	namedDirectories      map[string]string
	directoryFingerprints map[string]directoryFingerprintRecord

	// livePaneEnvSnapshots backs task 021's own "an env-editor commit never
	// applies silently to an already-running pane" criterion: a step
	// captures a live pane process's /proc/<pid>/environ value for one key
	// under a label (never a hardcoded expected string, since a session's
	// real PATH varies by host), and a later step asserts the current
	// value is still byte-identical to it.
	livePaneEnvSnapshots map[string]string

	// livePanePidSnapshots backs task 023's "inject-instead never kills or
	// relaunches the pane" criterion: a step captures a live pane's own
	// #{pane_pid} under a label before an inject, and a later step asserts
	// the pid is still identical afterwards -- a restart would produce a
	// brand-new pid, since tmux exec's a fresh process into the pane.
	livePanePidSnapshots map[string]string

	// capturedSessionIDs backs task 107's reap-leaves-no-trace scenario: a
	// step captures a session's durable store id, keyed by its display name,
	// before dd/reap remove the sessions row entirely -- once the row is
	// gone, the id can no longer be looked up by name, but the scenario
	// still needs it to build the $DECK_HOME/captures/<id>/ and history
	// file paths and to match the audit JSONL's own session_id field.
	capturedSessionIDs map[string]string

	// transcriptSnapshots backs task 110's purge/no-purge scenarios
	// (requirements 25/26): a step captures an agent's own declared
	// transcript file's path and bytes under a label, right after the
	// agent has written to it and before dd's own kill/reap can touch
	// anything, so a later step can assert either that the exact same
	// bytes are still there at that exact path (no purge) or that the
	// path is gone (purge chosen).
	transcriptSnapshots map[string]transcriptSnapshot

	// lastGeometryFitResizes/lastGeometryFitErr back task 034's (II-7/II-8)
	// scenario: the number of resize-window calls internal/tmux.Client.
	// FitWindowToPane actually issued the last time deckFitsWindowPaneTo
	// ran, and any error it returned (a non-convergent fit is asserted via
	// this, not by the step itself failing immediately, so a scenario can
	// assert ON the failure shape rather than merely triggering one).
	lastGeometryFitResizes int
	lastGeometryFitErr     error

	// lastNaiveLoopConverged/lastNaiveLoopFinalHeight back task 034's
	// mandatory negative control: the PRD-named naive pane-targeting
	// alternative (resize-window with the WANTED pane size, never
	// compensating for chrome) run to its own bound, and whether it ever
	// reached the wanted size.
	lastNaiveLoopConverged   bool
	lastNaiveLoopFinalHeight int

	// sigwinchCycleGeometries backs task 036's (II-11) full enter/exit
	// SIGWINCH-budget scenario: the WindowGeometry captured by the "enters
	// interactive mode" step, keyed by tmux session, so the matching
	// "exits interactive mode" step has exactly what RestoreWindowGeometry
	// needs without threading it through the Gherkin text itself.
	sigwinchCycleGeometries map[string]tmux.WindowGeometry

	// rawAttachedTmuxClients backs the same scenario's "attached throughout"
	// half: a real `tmux attach-session` client, attached directly on this
	// scenario's own private socket (bypassing deck entirely, the same
	// black-box shape interactive_geometry_test.go and internal/tmux's own
	// restore_test.go already use), keyed by session so the matching detach
	// step can find it again.
	rawAttachedTmuxClients map[string]*rawAttachedTmuxClient

	// optionTableDumps backs task 037's (II-12) byte-exact-restore scenario:
	// every one of tmux's seven option tables for one target, captured under
	// a caller-chosen label ("before"/"entered"/"after"), keyed by
	// target+label so two labels for the same target can be diffed later
	// without re-reading tmux (a second read could itself observe a
	// different state than the one the scenario meant to freeze).
	optionTableDumps map[string]optionTableDump

	// interactiveScrollPagesBack backs features/interactive_scroll.feature's
	// own Shift+PgUp/PgDn symmetry (issue #29): how many WHOLE pages the
	// "scrolls back with shift+pgup until the screen contains ..." step
	// actually had to press for one client, keyed by client name, so the
	// matching "scrolls forward with shift+pgdown by the same number of
	// pages" step can return that client's view to the live bottom exactly.
	// It is a page COUNT rather than a hardcoded number in the Gherkin
	// because the number of pages between the live bottom and a marker now
	// depends on how much of the pane's own tmux history the entry seed
	// pulled into the grid (internal/interactive.CaptureSeedWithHistory),
	// which is a property of the pane's past, not of the scenario -- a fixed
	// count would silently stop landing on the live bottom the moment the
	// harness's own shell banner changed length.
	interactiveScrollPagesBack map[string]int

	// profileDatabaseSnapshots backs features/profile_hook_isolation.feature
	// (task 014, R154): a step captures a named profile's own state.db raw
	// bytes plus its sessions row count under "<profile>/<label>", so a
	// later step can assert the OTHER profile's database is still
	// byte-identical and row-count-identical after a hook fired against the
	// first profile's own session.
	profileDatabaseSnapshots map[string]profileDatabaseSnapshot

	// extraSockets are additional private tmux socket names a scenario
	// handed to a second, independent deck (task 014, R154: profile B's
	// deck runs on its own socket beside profile A's on h.Socket). Close
	// kills and probes each one exactly like h.Socket itself, so a second
	// profile's server can never outlive the scenario.
	extraSockets []string

	// defaultInstallHome is the temp $HOME features/profile_default_unchanged.feature
	// (task 020, R156) resolves a real installation's own $HOME/XDG_* table
	// against, set once by defaultInstallSeeded and reused by every later
	// restart of that same scenario's client -- unlike every other scenario
	// in this package, which points every client at h.Home through the
	// DECK_HOME shortcut instead. It nests under h.Home, so Close's own
	// teardown removes it with everything else.
	defaultInstallHome string
}

var scenarioSequence atomic.Uint64

// Reconciliation includes a real tmux CLI liveness query, so retain a
// practical cadence that permits that external operation and render to finish
// within the one-cadence black-box deadline.
const scenarioReconcileInterval = 250 * time.Millisecond

type scenarioHarnessKey struct{}

func newScenarioHarness(binary string) (*ScenarioHarness, error) {
	home, err := os.MkdirTemp("", "deck-scenario-")
	if err != nil {
		return nil, fmt.Errorf("create scenario DECK_HOME: %w", err)
	}
	// tmux socket names are global to the user, unlike DECK_HOME. Include a
	// process-local sequence as well as the PID so parallel godog runs cannot
	// collide with one another.
	socket := fmt.Sprintf("deck_test_%d_%d", os.Getpid(), scenarioSequence.Add(1))
	return &ScenarioHarness{Home: home, Socket: socket, Binary: binary, namedClients: make(map[string]*ScreenDriver)}, nil
}

// Environment is supplied to every deck client in this scenario. Multiple
// clients deliberately receive the same root and socket.
func (h *ScenarioHarness) Environment(extra ...string) []string {
	env := []string{
		"DECK_HOME=" + h.Home,
		"DECK_TMUX_SOCKET=" + h.Socket,
		"DECK_ASCII=1", "DECK_ANIM=0",
		"DECK_RECONCILE_MS=" + fmt.Sprintf("%d", scenarioReconcileInterval.Milliseconds()), "DECK_PREVIEW_MS=50",
		// GH #52: [ui] attach_on_new is on by default, which would carry
		// every scenario's create straight into interactive mode and hand
		// its next list key to the new pane. Scenarios are written against
		// the list, so the shared fixture turns it off; the scenarios that
		// are about it turn it back on (attachOnNewIsEnabled), and the
		// later entry wins because exec keeps the last of a duplicated key.
		"DECK_ATTACH_ON_NEW=0",
		// The default-on update check would reach the public release
		// endpoint from every launched deck; scenarios are not about it.
		"DECK_UPDATE_CHECK=0",
	}
	// NO_COLOR=1 is the default so every scenario that does not care about
	// colour keeps seeing plain text, but a requirement-1 scenario that does
	// care needs to unset it entirely rather than merely re-set it to "1".
	// An explicit "NO_COLOR=" sentinel (empty value) in clientEnv/extra means
	// exactly that -- config's getenv wrapper cannot distinguish "set to
	// empty" from "unset" anyway, so the sentinel is dropped rather than
	// passed through to exec, and the default is skipped.
	all := append(append([]string{}, h.clientEnv...), extra...)
	noColorOverridden := false
	filtered := make([]string, 0, len(all))
	for _, e := range all {
		if e == "NO_COLOR=" {
			noColorOverridden = true
			continue
		}
		if strings.HasPrefix(e, "NO_COLOR=") {
			noColorOverridden = true
		}
		filtered = append(filtered, e)
	}
	if !noColorOverridden {
		env = append(env, "NO_COLOR=1")
	}
	return append(env, filtered...)
}

// StartClient starts another independent PTY client while retaining ownership
// for teardown. This is the only supported way feature steps create clients.
func (h *ScenarioHarness) StartClient(ctx context.Context, extraEnv ...string) (*ScreenDriver, error) {
	return h.StartClientWithSize(ctx, terminalColumns, terminalRows, extraEnv...)
}

// StartClientWithSize is StartClient with an explicit initial geometry, for
// scenarios that start at a size other than the harness default and
// optionally resize mid-scenario (requirement 1).
func (h *ScenarioHarness) StartClientWithSize(ctx context.Context, cols, rows uint16, extraEnv ...string) (*ScreenDriver, error) {
	if h.Binary == "" {
		return nil, errors.New("scenario deck binary is required")
	}
	if h.agentPATHDir != "" && !hasPATHOverride(extraEnv) {
		extraEnv = append(extraEnv, "PATH="+h.agentPATHDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	if h.agentHOMEDir != "" && !hasHOMEOverride(extraEnv) {
		extraEnv = append(extraEnv, "HOME="+h.agentHOMEDir)
	}
	client, err := StartScreenDriverWithSize(ctx, h.Binary, h.Environment(extraEnv...), cols, rows)
	if err != nil {
		return nil, err
	}
	h.clients = append(h.clients, client)
	h.trackScreen(client)
	return client, nil
}

// StartNamedClientForNewProfile starts a client for profile, a valid but
// not-yet-existing name (task 011, R153, SPEC §3.4): unlike every other
// starter it deliberately does NOT let h.Environment's own
// DECK_TMUX_SOCKET override apply, since the whole point of this scenario
// is proving what config.go itself derives from the positional profile
// argument -- socket "deck-<profile>" -- rather than the harness's usual
// DECK_TMUX_SOCKET override (the server itself still lands on a private
// socket, via the socket-alias fixture tmux in socket_alias_test.go, task
// cure-01-01, R158). Setting DECK_TMUX_SOCKET to the empty
// string (rather than simply never adding it) is what actually clears the
// override: os/exec keeps only the last value for a duplicate key, and an
// explicit empty value is indistinguishable from unset to config.go's
// getenv wrapper, so the resolver falls through to its own
// "deck-"+profile derivation exactly as it would with the variable never
// set at all. This never touches DECK_HOME: the profile still nests under
// this scenario's own temp data root at profiles/<profile>/, per §3.4's
// directory layout table, so teardown's removal of h.Home still takes it
// with everything else. It is registered under name like every other
// named client, so the generic "deck client \"<name>\" ..." steps work on
// it unchanged.
func (h *ScenarioHarness) StartNamedClientForNewProfile(ctx context.Context, name, profile string) (*ScreenDriver, error) {
	if h.Binary == "" {
		return nil, errors.New("scenario deck binary is required")
	}
	if name == "" {
		return nil, errors.New("client name is required")
	}
	if _, exists := h.namedClients[name]; exists {
		return nil, fmt.Errorf("deck client %q is already running", name)
	}
	// deck still derives "deck-<profile>" itself, but ci/tmux-guard.sh
	// refuses that operator namespace outright (task cure-01-01, R158), so
	// the client runs with the socket-alias fixture tmux first on PATH:
	// it records the derived name and moves the server onto a private
	// socket (see socket_alias_test.go).
	aliasPATH, err := h.socketAliasPATHEnv()
	if err != nil {
		return nil, err
	}
	env := append(h.Environment(), "DECK_TMUX_SOCKET=", aliasPATH)
	client, err := StartScreenDriverWithArgs(ctx, h.Binary, env, []string{profile}, terminalColumns, terminalRows)
	if err != nil {
		return nil, err
	}
	// The private server behind the profile's derived socket is
	// registered so Close kills and probes it like h.Socket: a scenario
	// that creates a session on the new profile must never leave its
	// server running.
	h.registerSocketAlias("deck-" + profile)
	h.clients = append(h.clients, client)
	h.trackScreen(client)
	h.namedClients[name] = client
	return client, nil
}

// StartClientInDir starts a client with the released binary's own process
// working directory pinned to dir, so a scenario can assert exactly what
// deck prefills its create modal's cwd field with when it started (task
// 008, SPEC §11.7's no-history fallback) rather than depending on whatever
// directory happens to be the test binary's own cwd.
func (h *ScenarioHarness) StartClientInDir(ctx context.Context, dir string, extraEnv ...string) (*ScreenDriver, error) {
	if h.Binary == "" {
		return nil, errors.New("scenario deck binary is required")
	}
	client, err := StartScreenDriverInDir(ctx, h.Binary, h.Environment(extraEnv...), dir, terminalColumns, terminalRows)
	if err != nil {
		return nil, err
	}
	h.clients = append(h.clients, client)
	h.trackScreen(client)
	return client, nil
}

// hasPATHOverride reports whether extraEnv already sets PATH itself (e.g.
// startClientWithoutTMux/startClientWithTMuxVersion deliberately replace
// PATH entirely), so agentPATHDir must not also append a second PATH entry.
func hasPATHOverride(extraEnv []string) bool {
	for _, entry := range extraEnv {
		if strings.HasPrefix(entry, "PATH=") {
			return true
		}
	}
	return false
}

// hasHOMEOverride mirrors hasPATHOverride for HOME, so a step that already
// passed its own HOME= entry is never overridden by agentHOMEDir.
func hasHOMEOverride(extraEnv []string) bool {
	for _, entry := range extraEnv {
		if strings.HasPrefix(entry, "HOME=") {
			return true
		}
	}
	return false
}

// StartNamedClient gives Gherkin steps a stable external-client handle. Names
// are harness bookkeeping only; no data is passed into the deck binary.
func (h *ScenarioHarness) StartNamedClient(ctx context.Context, name string, extraEnv ...string) (*ScreenDriver, error) {
	return h.StartNamedClientWithSize(ctx, name, terminalColumns, terminalRows, extraEnv...)
}

// StartNamedClientWithSize is StartNamedClient with an explicit initial
// geometry (requirement 1).
func (h *ScenarioHarness) StartNamedClientWithSize(ctx context.Context, name string, cols, rows uint16, extraEnv ...string) (*ScreenDriver, error) {
	if name == "" {
		return nil, errors.New("client name is required")
	}
	if _, exists := h.namedClients[name]; exists {
		return nil, fmt.Errorf("deck client %q is already running", name)
	}
	client, err := h.StartClientWithSize(ctx, cols, rows, extraEnv...)
	if err != nil {
		return nil, err
	}
	h.namedClients[name] = client
	return client, nil
}

// StartNamedClientInDir is StartNamedClient with the released binary's own
// process working directory pinned to dir (task 008).
func (h *ScenarioHarness) StartNamedClientInDir(ctx context.Context, name, dir string, extraEnv ...string) (*ScreenDriver, error) {
	if name == "" {
		return nil, errors.New("client name is required")
	}
	if _, exists := h.namedClients[name]; exists {
		return nil, fmt.Errorf("deck client %q is already running", name)
	}
	client, err := h.StartClientInDir(ctx, dir, extraEnv...)
	if err != nil {
		return nil, err
	}
	h.namedClients[name] = client
	return client, nil
}

func (h *ScenarioHarness) Client(name string) (*ScreenDriver, error) {
	client, ok := h.namedClients[name]
	if !ok {
		return nil, fmt.Errorf("deck client %q has not been started", name)
	}
	return client, nil
}

// StartFakeAgentWithSize starts a bare fake-agent fixture binary directly
// (not deck itself) under this scenario's DECK_HOME, tracked for the same
// teardown as every deck client. Requirement 4's size-recording contract is
// the fixture's own experience, not deck's, so this deliberately bypasses
// h.Binary and every deck-specific launch plumbing.
func (h *ScenarioHarness) StartFakeAgentWithSize(ctx context.Context, binary string, cols, rows uint16, extraEnv ...string) (*ScreenDriver, error) {
	driver, err := StartScreenDriverWithSize(ctx, binary, h.Environment(extraEnv...), cols, rows)
	if err != nil {
		return nil, err
	}
	h.clients = append(h.clients, driver)
	h.trackScreen(driver)
	return driver, nil
}

// KillTMuxServer is the black-box reboot primitive: it removes all live panes
// but leaves the durable DECK_HOME state untouched.
func (h *ScenarioHarness) KillTMuxServer(ctx context.Context) error {
	cmd := exec.CommandContext(ctx, "tmux", "-L", h.Socket, "kill-server")
	output, err := cmd.CombinedOutput()
	if err != nil && !strings.Contains(string(output), "no server running") && !strings.Contains(string(output), "No such file") {
		return fmt.Errorf("kill private tmux server %q: %w: %s", h.Socket, err, strings.TrimSpace(string(output)))
	}
	return nil
}

// scenarioHomeSettle is how long teardown lets a killed agent finish its last
// writes into DECK_HOME before it reports the directory as not removable. The
// kill signals the pane's process group asynchronously, and an agent such as
// the real Copilot CLI runs its sessionEnd hook while it dies, so a removal
// that races that write sees "directory not empty", or succeeds and finds the
// directory made again. Only one still there after the window is a leak.
const scenarioHomeSettle = 3 * time.Second

// removeHomeSettling calls remove on home, repeating while it fails or home is
// there again and window has not passed, and returns the last error.
func removeHomeSettling(remove func(string) error, home string, window time.Duration) error {
	deadline := time.Now().Add(window)
	for {
		err := remove(home)
		_, statErr := os.Lstat(home)
		if (err == nil && errors.Is(statErr, os.ErrNotExist)) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Close is deliberately strict. It cleans every resource it owns, then checks
// that no client, responding socket, or scenario directory survived cleanup.
func (h *ScenarioHarness) Close() error {
	var problems []error
	if h.paneTextPrivate() {
		// The transcripts go with DECK_HOME; their turns must still be
		// withheld from what this teardown reports.
		h.rememberConversationTurns()
	}
	for _, client := range h.clients {
		if err := client.Stop(time.Second); err != nil {
			problems = append(problems, fmt.Errorf("surviving deck client: %w", err))
		}
		select {
		case <-client.done:
		default:
			problems = append(problems, errors.New("surviving deck child after termination"))
		}
	}

	killCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	if err := h.KillTMuxServer(killCtx); err != nil {
		problems = append(problems, err)
	}
	cancel()
	probe := h.tmuxResponds
	if h.tmuxProbe != nil {
		probe = h.tmuxProbe
	}
	if probe() {
		problems = append(problems, fmt.Errorf("private tmux socket %q still responds after teardown", h.Socket))
	}
	for _, socket := range h.extraSockets {
		killCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		killCmd := exec.CommandContext(killCtx, "tmux", "-L", socket, "kill-server")
		output, err := killCmd.CombinedOutput()
		cancel()
		if err != nil && !strings.Contains(string(output), "no server running") && !strings.Contains(string(output), "No such file") {
			problems = append(problems, fmt.Errorf("kill extra private tmux server %q: %w: %s", socket, err, strings.TrimSpace(string(output))))
		}
		probeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		probeCmd := exec.CommandContext(probeCtx, "tmux", "-L", socket, "list-sessions")
		responds := probeCmd.Run() == nil
		cancel()
		if responds {
			problems = append(problems, fmt.Errorf("extra private tmux socket %q still responds after teardown", socket))
		}
	}

	if h.observer != nil {
		_ = h.observer.db.Close()
		h.observer = nil
	}

	removeHome := os.RemoveAll
	if h.removeHome != nil {
		removeHome = h.removeHome
	}
	if err := removeHomeSettling(removeHome, h.Home, scenarioHomeSettle); err != nil {
		problems = append(problems, fmt.Errorf("remove scenario DECK_HOME %q: %w", h.Home, err))
	}
	if _, err := os.Lstat(h.Home); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			problems = append(problems, fmt.Errorf("scenario DECK_HOME %q survived teardown", h.Home))
		} else {
			problems = append(problems, fmt.Errorf("inspect scenario DECK_HOME %q: %w", h.Home, err))
		}
	}
	joined := errors.Join(problems...)
	if joined == nil || (len(h.promptAliases) == 0 && !h.paneTextPrivate()) {
		return joined
	}
	// A client that outlived its scenario is killed; in a scenario whose
	// panes carry conversation text its driver quotes no screen, and
	// anything else a problem quotes is withheld here.
	return scrubbedError{message: h.withholdPrompts(joined.Error()), err: joined}
}

func (h *ScenarioHarness) tmuxResponds() bool {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	// list-sessions returns success only for a responding server which owns at
	// least one session. It does not create a server when none exists.
	return exec.CommandContext(ctx, "tmux", "-L", h.Socket, "list-sessions").Run() == nil
}

func scenarioHarness(ctx context.Context) (*ScenarioHarness, error) {
	harness, ok := ctx.Value(scenarioHarnessKey{}).(*ScenarioHarness)
	if !ok || harness == nil {
		return nil, errors.New("scenario harness was not initialized")
	}
	return harness, nil
}

// scenarioBuildDeadline bounds the per-scenario `go build` in
// registerScenarioLifecycle's Before hook (steer 021 §1/task 219). Before
// this bound existed, that build ran via a bare exec.Command with no
// context and no deadline: `cmd/go` blocks indefinitely on its own
// build/module-cache locks by design, and that cache is a shared docker
// volume across every container on the host, so a stale lock or ANY
// concurrent `go` process sharing that volume converted into an unbounded
// hang here -- upstream of every ScreenDriver wait task 205 already bounded,
// and with no diagnostic at all: a real 45m-timeout run's goroutine dump
// showed a goroutine blocked 42+ minutes inside exactly this call, attributed
// by godog to whichever scenario's Before hook happened to draw the short
// straw (a red herring -- the scenario name in the panic is not where the
// bug is). Five minutes is roughly 60x the normal cost of this build
// (measured ~1-5s) and still far cheaper than the failure mode it replaces.
// A timeout here is an infra/environment fault, not a product bug -- callers
// evaluating a features run for stability must classify it as such, never as
// evidence about deck's own behaviour. Task 021 then restructured the
// once-per-scenario build into one build per build configuration per test
// process (scenario_binary_test.go's goBuildCache), which still applies
// this bound to that one build.
var scenarioBuildDeadline = 5 * time.Minute

func registerScenarioLifecycle(sc *godog.ScenarioContext) {
	sc.Before(func(ctx context.Context, sce *godog.Scenario) (context.Context, error) {
		root, err := filepath.Abs("..")
		if err != nil {
			return ctx, fmt.Errorf("locate repository root: %w", err)
		}
		// Every scenario gets its own copy of the released binary at a unique
		// path; the `go build` behind it runs once per build configuration
		// per test process (scenario_binary_test.go's goBuildCache), still
		// bounded by scenarioBuildDeadline. With GOCOVERDIR set (R146/task
		// 016, ci/suite.sh) the binary is built with `-cover`, so every
		// scenario's deck process writes black-box coverage counters into
		// that directory via its inherited environment (StartScreenDriverInDir's
		// cmd.Env starts from os.Environ()); unset, it is the plain
		// `go build -o binary cmd/deck`.
		binary, err := scenarioBuilds.scenarioBinary(sce.Name, root, os.Getenv("GOCOVERDIR"), os.Getenv("DECK_FEATURES_COVERMODE"))
		if err != nil {
			return ctx, err
		}
		harness, err := newScenarioHarness(binary)
		if err != nil {
			_ = os.Remove(binary)
			return ctx, err
		}
		return context.WithValue(ctx, scenarioHarnessKey{}, harness), nil
	})
	sc.StepContext().Before(func(ctx context.Context, _ *godog.Step) (context.Context, error) {
		if harness, err := scenarioHarness(ctx); err == nil {
			harness.snapshotSessionNames()
		}
		return ctx, nil
	})
	sc.After(func(ctx context.Context, _ *godog.Scenario, scenarioErr error) (context.Context, error) {
		harness, err := scenarioHarness(ctx)
		if err != nil {
			return ctx, err
		}
		closeErr := harness.Close()
		_ = os.Remove(harness.Binary)
		if scenarioErr != nil && closeErr != nil {
			return ctx, errors.Join(scenarioErr, closeErr)
		}
		return ctx, closeErr
	})
}

func TestScenarioHarnessTeardownReportsLeaks(t *testing.T) {
	t.Run("surviving child", func(t *testing.T) {
		harness, err := newScenarioHarness(buildDeckBinary(t))
		if err != nil {
			t.Fatal(err)
		}
		child := exec.Command("sleep", "30")
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		driver := &ScreenDriver{cmd: child, done: make(chan struct{})}
		go func() { _ = child.Wait(); close(driver.done) }()
		harness.clients = append(harness.clients, driver)
		err = harness.Close()
		if err == nil || !strings.Contains(err.Error(), "surviving deck client") {
			t.Fatalf("Close() error = %v, want surviving-client diagnostic", err)
		}
		_ = os.Remove(harness.Binary)
	})

	t.Run("responding socket", func(t *testing.T) {
		harness, err := newScenarioHarness(buildDeckBinary(t))
		if err != nil {
			t.Fatal(err)
		}
		harness.tmuxProbe = func() bool { return true }
		err = harness.Close()
		if err == nil || !strings.Contains(err.Error(), "still responds") {
			t.Fatalf("Close() error = %v, want responding-socket diagnostic", err)
		}
		_ = os.Remove(harness.Binary)
	})

	t.Run("surviving root", func(t *testing.T) {
		harness, err := newScenarioHarness(buildDeckBinary(t))
		if err != nil {
			t.Fatal(err)
		}
		harness.removeHome = func(string) error { return nil }
		err = harness.Close()
		if err == nil || !strings.Contains(err.Error(), "survived teardown") {
			t.Fatalf("Close() error = %v, want surviving-root diagnostic", err)
		}
		if cleanupErr := os.RemoveAll(harness.Home); cleanupErr != nil {
			t.Fatal(cleanupErr)
		}
		_ = os.Remove(harness.Binary)
	})
}

// A removal that races a dying agent's last write succeeds once the write is
// done; one that never succeeds is still reported after the window.
func TestRemoveHomeSettlingWaitsForTheLastWriteOnly(t *testing.T) {
	calls := 0
	racing := func(string) error {
		calls++
		if calls < 3 {
			return syscall.ENOTEMPTY
		}
		return nil
	}
	if err := removeHomeSettling(racing, "/x", time.Second); err != nil || calls != 3 {
		t.Fatalf("racing removal: err=%v after %d calls, want success on the third", err, calls)
	}
	never := func(string) error { return syscall.ENOTEMPTY }
	if err := removeHomeSettling(never, "/x", 120*time.Millisecond); !errors.Is(err, syscall.ENOTEMPTY) {
		t.Fatalf("a removal that never succeeds returned %v, want ENOTEMPTY", err)
	}
	home := filepath.Join(t.TempDir(), "home")
	calls = 0
	remade := func(home string) error {
		calls++
		if err := os.RemoveAll(home); err != nil || calls > 1 {
			return err
		}
		return os.MkdirAll(filepath.Join(home, "log"), 0o700) // the dying agent's own MkdirAll
	}
	if err := removeHomeSettling(remade, home, time.Second); err != nil || calls != 2 {
		t.Fatalf("a home made again after its removal: err=%v after %d calls, want success on the second", err, calls)
	}
	if _, err := os.Lstat(home); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the home made again is still there: %v", err)
	}
}

func TestScenarioHarnessSharesIsolationAndCleansUp(t *testing.T) {
	binary := buildDeckBinary(t)
	harness, err := newScenarioHarness(binary)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	first, err := harness.StartClient(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.WaitForFrame(ctx, false, "No sessions"); err != nil {
		t.Fatal(err)
	}
	// Let the first process initialize the empty database before a second
	// client opens the same durable root; the scenario is still multi-client,
	// just not racing first-use migration.
	second, err := harness.StartClient(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, client := range []*ScreenDriver{second, first} {
		if err := client.WaitForFrame(ctx, false, "No sessions"); err != nil {
			t.Fatal(err)
		}
		if err := client.Send("q"); err != nil {
			t.Fatal(err)
		}
	}
	// The exposed reboot primitive is harmless before a server exists and is
	// what future @reboot steps use after creating live sessions.
	if err := harness.KillTMuxServer(ctx); err != nil {
		t.Fatal(err)
	}
	if err := harness.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(harness.Home); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("scenario root remains after clean teardown: %v", err)
	}
}

// deckBuildArgs returns the `go build` arguments for the per-scenario deck
// binary. With a coverDir (ci/suite.sh's GOCOVERDIR) the binary is built
// with `-cover`, and with a coverMode (ci/suite.sh's DECK_FEATURES_COVERMODE,
// the unit pass's mode) `-covermode=<mode>` too: the nightly's -race unit
// pass writes atomic counters, and `go tool covdata` cannot merge those with
// a set-mode black-box binary's. Neither set: the plain build.
func deckBuildArgs(binary, root, coverDir, coverMode string) []string {
	args := []string{"build", "-o", binary}
	if coverDir != "" {
		args = append(args, "-cover")
		if coverMode != "" {
			args = append(args, "-covermode="+coverMode)
		}
	}
	return append(args, filepath.Join(root, "cmd", "deck"))
}
