package agent

import (
	"fmt"
	"path/filepath"
	"strings"
)

// piProfileFlags maps SPEC §5 permission profile names pi actually
// supports to the exact flag pi accepts. pi has no "plan" mode and no
// "safe" flag of its own — "safe" is simply the absence of --approve.
var piProfileFlags = map[string]string{
	"edits": "--approve",
	"yolo":  "--approve",
}

// piProfiles is the stable, declared list of profiles the pi adapter
// honestly supports (SPEC §5). "plan" is deliberately absent: pi has no
// plan mode, so requesting it must degrade rather than silently pretend.
var piProfiles = []string{"safe", "edits", "yolo"}

// Pi is the adapter for the pi coding agent. Unlike Claude, pi uses the
// same `--session-id <id>` flag for both launch and resume: the id is
// caller-assigned and pi creates the conversation if it does not already
// exist (SPEC §8 table).
type Pi struct{}

// NewPi returns the Pi adapter.
func NewPi() Pi { return Pi{} }

// Kind returns the registry name of the Pi adapter.
func (Pi) Kind() string { return "pi" }

// Capabilities declares Pi's profiles and conversation-id behaviour.
func (Pi) Capabilities() Caps {
	return Caps{
		Profiles:              piProfiles,
		AssignsConversationID: true,
		Resumable:             true,
		HasTranscript:         true,
		Executable:            "pi",
		InitialMessage:        InitialMessageArgv,
		BracketedPaste:        true,
		Name:                  NameCaps{LaunchName: NameLaunchFlag, AutoTitle: false, PushRename: NamePushSendKeys, ObserveName: []string{ObserveExtension}},
	}
}

// Launch returns the argv that starts Pi under in.Profile, then `--name <n>`
// for a row whose name deck owns (in.Name is non-blank only for `user` rows,
// R261), followed by in.ExtraArgs.
func (p Pi) Launch(in LaunchInput) ([]string, error) {
	if in.ConversationID == "" {
		return nil, fmt.Errorf("pi: launch requires a caller-assigned conversation id")
	}
	return piArgv(in.ConversationID, in.Profile, in.Name, in.ExtraArgs, in.InitialMessage)
}

// Resume returns the argv that resumes the Pi session named by
// in.ConversationID under in.Profile, then `--name <n>` for a `user` row,
// followed by in.ExtraArgs.
func (p Pi) Resume(in ResumeInput) ([]string, error) {
	if in.ConversationID == "" {
		return nil, fmt.Errorf("pi: resume requires a conversation id")
	}
	return piArgv(in.ConversationID, in.Profile, in.Name, in.ExtraArgs, "")
}

// piArgv builds the argv Launch and Resume share: Pi reuses --session-id for
// both. -n/--name in extra is refused; a blank name passes no flag. A
// non-empty message is the last element: positional (`[messages...]`) as it
// is, or `--deck-initial-message=<message>` when it begins with `-`, which
// pi's parser would otherwise read as an option (it has no `--`); deck's
// extension registers that flag and submits its value as the first prompt.
func piArgv(conversationID, profile, name string, extra []string, message string) ([]string, error) {
	for _, arg := range extra {
		if bad := piForbiddenExtraFlag(arg); bad != "" {
			return nil, fmt.Errorf("pi: extra argument %q is refused: %s is not allowed in launch args (deck passes the session name itself)", arg, bad)
		}
	}
	argv := []string{"pi", "--session-id", conversationID}
	if flag, ok := piProfileFlags[profile]; ok {
		argv = append(argv, flag)
	} else if profile != "safe" && profile != "" {
		return nil, fmt.Errorf("pi: unsupported permission profile %q", profile)
	}
	if clean, ok := SanitisePushName("pi", name); ok {
		// Two elements: Pi does not accept `--name=<n>` (R487), and takes the
		// element after --name as the name even when it begins with `-`.
		argv = append(argv, "--name", clean)
	}
	argv = append(argv, extra...)
	switch {
	// pi reads a leading `-` as an option and a leading `@` as a file to
	// attach, so such a message rides in the extension's attached flag.
	case strings.HasPrefix(message, "-"), strings.HasPrefix(message, "@"):
		argv = append(argv, "--"+PiInitialMessageFlag+"="+message)
	case message != "":
		argv = append(argv, message)
	}
	return argv, nil
}

// piForbiddenExtraFlag returns the name flag arg spells (`-n`, `--name`,
// `--name=<x>`, `-n=<x>` or the attached short form `-nFOO`), and "" when arg
// is allowed.
func piForbiddenExtraFlag(arg string) string { return nameFlagSpelled(arg) }

// Instrument installs deck's Pi extension (PiExtensionSource) with `-e` and
// hands it the launching deck binary's absolute path, verbatim, through
// PiHookExecutableEnv; the extension runs it with `_hook` as a separate argv
// element and no shell (SPEC §8.3). Like Claude and Codex
// it adds DECK_LAUNCH_GENERATION when the launch holds a lease. The extension
// file itself is written by the launcher (InstrumentFiles), never here.
func (Pi) Instrument(in LaunchInput) ([]string, map[string]string) {
	env := map[string]string{PiHookExecutableEnv: in.DeckExecutable}
	if in.LaunchGeneration != "" {
		env[LaunchGenerationEnv] = in.LaunchGeneration
	}
	if in.DeckHome != "" {
		env[PiControlDirEnv] = PiControlDir(in.DeckHome)
	}
	return []string{"-e", PiExtensionPath(in.DeckHome)}, env
}

// Probe is Pi's sampled status source before its extension's first event and
// for the transitions the extension has no event for (SPEC §8.3).
func (Pi) Probe(pane string) (string, string) { return probe("pi", pane) }

// TranscriptPaths locates pi's on-disk transcript for a conversation,
// following exactly the convention recorded in
// docs/reports/phase3-findings.md's provenance section (established against
// the real, installed pi 0.84.1 binary and its compiled
// getDefaultSessionDirPath — see
// docs/reports/phase3-fake-pi-transcript-provenance.md for the capture):
// directory $HOME/.pi/agent/sessions/--<cwd with a single leading
// separator stripped, then every remaining "/", "\" or ":" replaced with
// "-">--, file "<timestamp>_<conversation id>.jsonl". Because the filename
// carries a creation timestamp a caller who only knows the id cannot
// predict, locating it means scanning the directory for a plain "_<id>.jsonl"
// suffix match (never a glob pattern), mirroring cmd/fake-pi's findExistingTranscript exactly. It
// returns ok=false -- never an error -- when Home or ConversationID is
// empty, ConversationID is not a single safe path component (a separator,
// "." or "..", or a glob character), the directory does not exist, or no entry matches: a missing HOME
// and "no matching file" both degrade to "cannot locate". A lookup whose
// in.Done closes stops reading and scanning the directory and declines.
func (Pi) TranscriptPaths(in TranscriptInput) (string, bool) {
	if in.Home == "" || !safeConversationID(in.ConversationID) {
		return "", false
	}
	dir := piSessionsDir(in)
	entries, err := piReadDir(dir, in.Done)
	if err != nil {
		return "", false
	}
	suffix := "_" + in.ConversationID + ".jsonl"
	for _, entry := range entries {
		if readStopped(in.Done) {
			return "", false
		}
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), suffix) {
			return filepath.Join(dir, entry.Name()), true
		}
	}
	return "", false
}

// piSessionsDir is the folder pi keeps the conversations of the working
// directory in, "" without a Home.
func piSessionsDir(in TranscriptInput) string {
	if in.Home == "" {
		return ""
	}
	// Clean the cwd first so a trailing slash, a doubled slash or a "."/".."
	// element encodes to the same directory pi recorded the transcript
	// under (an empty cwd stays empty, not ".").
	cwd := in.CWD
	if cwd != "" {
		cwd = filepath.Clean(cwd)
	}
	return filepath.Join(in.Home, ".pi", "agent", "sessions", piEncodeCwd(cwd))
}

// piReadDir is the directory read Pi's TranscriptPaths performs; a package
// variable so a test can observe that an unsafe id is declined before the
// transcript directory is touched at all, and can hold the lookup mid-scan.
// It stops reading once done (TranscriptInput.Done) is closed.
var piReadDir = readDirUntil

// piEncodeCwd reproduces pi's own encoding exactly (pi-mono's
// session-manager.ts getDefaultSessionDirPath, and cmd/fake-pi's own
// encodeCwd copy of it): strip a single leading "/" or "\\", then replace
// every remaining "/", "\\" or ":" with "-", and wrap the result in a
// literal "--" prefix/suffix.
func piEncodeCwd(cwd string) string {
	trimmed := cwd
	if len(trimmed) > 0 && (trimmed[0] == '/' || trimmed[0] == '\\') {
		trimmed = trimmed[1:]
	}
	replaced := strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == ':' {
			return '-'
		}
		return r
	}, trimmed)
	return "--" + replaced + "--"
}
