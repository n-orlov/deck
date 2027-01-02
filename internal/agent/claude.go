package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// claudeProfileFlags maps SPEC §5 permission profile names to the exact
// `--permission-mode` value Claude Code accepts. Only structured mode flags
// are ever used — never a `--dangerously-*` flag (SPEC §8 table, ~line 262).
// "safe" carries no entry here (R116): Claude Code renamed this mode's own
// value from "default" to "manual" somewhere between 2.1.71 and 2.1.259, so
// naming either spelling in argv is only ever correct against one side of
// that version line. Omitting the flag entirely is the version-independent
// fix: Claude Code's own unflagged default already behaves as deck's
// "safe" profile, on either side of the rename. claudePermissionArgs below
// treats "safe" as a valid profile that simply contributes no flag.
var claudeProfileFlags = map[string]string{
	"plan":  "plan",
	"edits": "acceptEdits",
	"yolo":  "bypassPermissions",
}

// claudeProfiles is the stable, declared list of profiles the Claude
// adapter supports, in SPEC §5 order.
var claudeProfiles = []string{"safe", "plan", "edits", "yolo"}

// Claude is the adapter for Claude Code. It assigns its own conversation id
// via `--session-id` (deck generates the UUID) and resumes by
// `--resume <uuid>` only — never `--continue` or any "most recent" form
// (SPEC R2).
type Claude struct{}

// NewClaude returns the Claude adapter.
func NewClaude() Claude { return Claude{} }

// Kind returns the registry name of the Claude adapter.
func (Claude) Kind() string { return "claude" }

// Capabilities declares Claude's profiles and that it accepts a caller-assigned,
// resumable conversation id with an on-disk transcript.
func (Claude) Capabilities() Caps {
	return Caps{
		Profiles:              claudeProfiles,
		AssignsConversationID: true,
		Resumable:             true,
		HasTranscript:         true,
		Executable:            "claude",
		InitialMessage:        InitialMessageArgv,
		BracketedPaste:        true,
		TranscriptEnvKeys:     []string{claudeConfigDirKey},
		Name: NameCaps{
			LaunchName: NameLaunchFlag, AutoTitle: true, PushRename: NamePushSendKeys,
			ObserveName: []string{ObserveHook, ObserveTranscript, ObservePaneTitle},
		},
	}
}

// claudeConfigDirKey is the environment key that relocates Claude's own
// config (and with it the transcript directory) away from $HOME/.claude.
const claudeConfigDirKey = "CLAUDE_CONFIG_DIR"

// RelaunchFresh reports whether a relaunch of the conversation in must start
// it again with `--session-id` (Launch on the same id) instead of
// `--resume` (R207). Claude writes no transcript until the first message, so
// `--resume` of a conversation that never received one fails with "No
// conversation found"; the id is still unused, so Launch on it is correct.
//
// It answers true only when the absence of the transcript is positively
// known: the home directory is known, CLAUDE_CONFIG_DIR is not set (the
// transcript may then live anywhere), the conversation id is present, and the
// filesystem confirms that nothing exists at any expected path (a not-exist
// result). Every other state answers false, so the caller resumes as it
// always has: that includes any lookup error that is not a confirmed
// not-exist (permission denied, an I/O error, ...), and an entry that exists
// whose metadata cannot be read.
func (Claude) RelaunchFresh(in TranscriptInput) bool {
	if !claudeRelaunchLooks(in) {
		return false
	}
	_, state := claudeTranscriptLookup(in)
	return state == transcriptAbsent
}

// RelaunchTranscriptExists reports whether the lookup of RelaunchFresh finds
// the conversation's transcript (R542), even one whose metadata cannot be read.
func (Claude) RelaunchTranscriptExists(in TranscriptInput) bool {
	if !claudeRelaunchLooks(in) {
		return false
	}
	_, state := claudeTranscriptLookup(in)
	return state.exists()
}

// HoldsConversation reports whether Claude, started with in's environment,
// has the conversation's transcript: under CLAUDE_CONFIG_DIR when that is set
// (a relative one is read from the session's cwd), else under $HOME/.claude.
func (Claude) HoldsConversation(in TranscriptInput) bool {
	root := in.Env[claudeConfigDirKey]
	switch {
	case root == "" && in.Home != "":
		root = filepath.Join(in.Home, ".claude")
	case root != "" && !filepath.IsAbs(root):
		root = filepath.Join(in.CWD, root)
	}
	if root == "" || !safeConversationID(in.ConversationID) {
		return false
	}
	_, state := claudeTranscriptAt(claudeTranscriptCandidates(root, in.CWD, in.ConversationID))
	return state.exists()
}

// claudeRelaunchLooks reports whether a relaunch can tell where the transcript
// of the conversation in is, and so looks for it.
func claudeRelaunchLooks(in TranscriptInput) bool {
	return in.Home != "" && safeConversationID(in.ConversationID) && in.Env[claudeConfigDirKey] == ""
}

// transcriptState is the outcome of looking for a transcript file.
type transcriptState int

const (
	// transcriptUnknown: the lookup failed for a reason other than a confirmed
	// not-exist, so nothing is known about the file.
	transcriptUnknown transcriptState = iota
	// transcriptPresent: a transcript file exists.
	transcriptPresent
	// transcriptAbsent: the filesystem confirmed that nothing is there (or
	// that the entry is a directory, which is no transcript).
	transcriptAbsent
	// transcriptUnreadable: an entry exists whose target cannot be read (a
	// dangling symlink, a permission or I/O error).
	transcriptUnreadable
)

// exists reports that a transcript is there, readable or not.
func (s transcriptState) exists() bool {
	return s == transcriptPresent || s == transcriptUnreadable
}

// claudeTranscriptLookup looks for the transcript where Claude keeps it under
// $HOME/.claude (claudeTranscriptCandidates) and classifies what is there.
// Lstat is used first, so an entry that exists (a symlink, a file whose target
// metadata cannot be read) is never mistaken for absent; only an explicit
// not-exist result is absence.
func claudeTranscriptLookup(in TranscriptInput) (string, transcriptState) {
	return claudeTranscriptAt(claudeTranscriptCandidates(filepath.Join(in.Home, ".claude"), in.CWD, in.ConversationID))
}

// transcriptStateAt classifies what is at a transcript's expected path (see
// claudeTranscriptLookup).
func transcriptStateAt(path string) transcriptState {
	if _, err := os.Lstat(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return transcriptAbsent
		}
		return transcriptUnknown
	}
	info, err := os.Stat(path)
	switch {
	case err == nil && info.IsDir():
		return transcriptAbsent
	case err == nil:
		return transcriptPresent
	default:
		return transcriptUnreadable // never absent
	}
}

// TranscriptPaths locates Claude's on-disk transcript for a conversation,
// following exactly the convention recorded in
// docs/reports/phase3-findings.md's provenance section (established against
// a real, authenticated Claude Code 2.1.237's own hook payload):
// $HOME/.claude/projects/<folder of the cwd, ClaudeProjectDir>/<conversation
// id>.jsonl, else the same under the directory a linked cwd resolves to. It
// returns ok=false -- never an error -- when
// Home or ConversationID is empty, when ConversationID is not a single safe
// path component (a separator, "." or ".."), or when the computed path does
// not exist: a missing HOME and "no matching file" both degrade to "cannot
// locate", exactly as cmd/fake-claude's transcriptPath already does for its
// fixture.
func (Claude) TranscriptPaths(in TranscriptInput) (string, bool) {
	if in.Home == "" || !safeConversationID(in.ConversationID) {
		return "", false
	}
	path, state := claudeTranscriptLookup(in)
	if state != transcriptPresent {
		return "", false
	}
	return path, true
}

// Launch returns the argv that starts Claude on the caller-assigned
// conversation id under in.Profile, followed by in.ExtraArgs. An empty
// ConversationID or an unknown profile is an error.
func (c Claude) Launch(in LaunchInput) ([]string, error) {
	if in.ConversationID == "" {
		return nil, fmt.Errorf("claude: launch requires a caller-assigned conversation id")
	}
	permArgs, err := claudePermissionArgs(in.Profile)
	if err != nil {
		return nil, err
	}
	return claudeArgv([]string{"claude", "--session-id", in.ConversationID}, permArgs, in.Name, in.ExtraArgs, in.InitialMessage)
}

// Resume returns the argv that resumes the Claude conversation named by
// in.ConversationID under in.Profile, followed by in.ExtraArgs. An empty
// ConversationID or an unknown profile is an error.
func (c Claude) Resume(in ResumeInput) ([]string, error) {
	if in.ConversationID == "" {
		return nil, fmt.Errorf("claude: resume requires a conversation id")
	}
	permArgs, err := claudePermissionArgs(in.Profile)
	if err != nil {
		return nil, err
	}
	return claudeArgv([]string{"claude", "--resume", in.ConversationID}, permArgs, in.Name, in.ExtraArgs, "")
}

// claudeArgv assembles head, the permission flags, the name flag and extra.
// A non-blank name rides as the single attached element `--name=<name>`
// (R254, R268), sanitised like Pi's and Copilot's, so a name that begins with
// `-` is never a flag of its own: Claude shows it in its own session list and
// resume picker. A blank name passes no flag at all, so
// a derived or harness row keeps Claude's own auto-title. Extra arguments
// that spell the name flag are refused: deck owns the name. A non-empty
// message is the last element, after `--` so that a leading `-` is text and
// not an option and a variadic option in extra cannot take it as a value.
func claudeArgv(head, permArgs []string, name string, extra []string, message string) ([]string, error) {
	for _, arg := range extra {
		if bad := claudeForbiddenExtraFlag(arg); bad != "" {
			return nil, fmt.Errorf("claude: extra argument %q is refused: %s is not allowed in launch args (deck passes the session name itself)", arg, bad)
		}
	}
	argv := append(append([]string{}, head...), permArgs...)
	if clean, ok := SanitisePushName("claude", name); ok {
		argv = append(argv, "--name="+clean)
	}
	argv = append(argv, extra...)
	if message != "" {
		argv = append(argv, "--", message)
	}
	return argv, nil
}

// claudeForbiddenExtraFlag returns the name flag arg spells (`-n`, `--name`,
// `--name=<x>`, `-n=<x>` or the attached short form `-nFOO`), and "" when arg
// is allowed.
func claudeForbiddenExtraFlag(arg string) string { return nameFlagSpelled(arg) }

var claudeHookEvents = []string{
	"SessionStart",
	"UserPromptSubmit",
	"Notification",
	"Stop",
	"StopFailure",
	"SessionEnd",
}

type claudeHookSettings struct {
	Hooks map[string][]claudeHookGroup `json:"hooks"`
}

type claudeHookGroup struct {
	Hooks []claudeHook `json:"hooks"`
}

type claudeHook struct {
	Type    string `json:"type"`
	Command string `json:"command"`
}

// Probe provides the sampled fallback used when Claude's live hook verdict is stale.
func (Claude) Probe(pane string) (string, string) { return probe("claude", pane) }

// Instrument supplies Claude's per-process --settings JSON. Claude merges
// this settings source with user and project settings, so deck adds its hooks
// without reading or modifying either source. Marshal cannot fail for these
// concrete string-only structures.
//
// DECK_SESSION_ID and DECK_HOME are no longer set here (SPEC §6.1, R104):
// they moved to internal/service's own deck-owned session-context map,
// which every adapter now carries -- including pi and shell, which never
// had them before. Their VALUES are unchanged, since the new source reads
// the identical row facts (session id, DeckHome) this adapter used to be
// handed directly. What Claude keeps is what it alone owns: the --settings
// hook JSON and DECK_LAUNCH_GENERATION, whose absent-when-no-lease
// semantics (see below) are a Claude-specific hook-routing fact, not a
// session property, and so are not part of that shared map.
func (Claude) Instrument(in LaunchInput) ([]string, map[string]string) {
	command := shellQuote(in.DeckExecutable) + " _hook"
	hooks := make(map[string][]claudeHookGroup, len(claudeHookEvents))
	for _, event := range claudeHookEvents {
		hooks[event] = []claudeHookGroup{{Hooks: []claudeHook{{
			Type: "command", Command: command,
		}}}}
	}
	settings, _ := json.Marshal(claudeHookSettings{Hooks: hooks})
	// The launch generation lets every hook this pane's agent runs say WHICH
	// launch of that row it belongs to (issue #11, R74): the session id
	// alone cannot distinguish a hook from the pane deck just started from a
	// late hook from the pane it replaced. Omitted when the launch holds no
	// lease-minted token, so a hook never sees an empty token it would have
	// to interpret, and there is otherwise nothing left for Claude to
	// instrument into the environment at all.
	var env map[string]string
	if in.LaunchGeneration != "" {
		env = map[string]string{LaunchGenerationEnv: in.LaunchGeneration}
	}
	return []string{"--settings", string(settings)}, env
}

// shellQuote quotes one argv path for Claude's command-hook shell. Always
// quoting also prevents a path beginning with '-' from becoming an option.
func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

// claudePermissionArgs returns the `--permission-mode` argument pair to
// append for profile, or nil for "safe" (R116): "safe" is a supported
// profile (see claudeProfiles) that simply composes no --permission-mode
// flag at all, rather than naming a mode value whose own spelling Claude
// Code renamed from "default" to "manual" between 2.1.71 and 2.1.259 --
// omitting the flag is the fix that holds on either side of that rename.
func claudePermissionArgs(profile string) ([]string, error) {
	if profile == "safe" {
		return nil, nil
	}
	flag, ok := claudeProfileFlags[profile]
	if !ok {
		return nil, fmt.Errorf("claude: unsupported permission profile %q", profile)
	}
	return []string{"--permission-mode", flag}, nil
}
