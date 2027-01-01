package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// agyAskSettings is the per-launch --settings value that makes Antigravity ask
// before it acts. It has no --mode value for that, and without it the CLI can
// start in its `auto` mode from the user's own settings.
const agyAskSettings = `{"agentMode":"","toolPermission":"request-review"}`

// agyProfileFlags maps deck's permission profiles to the flags of Antigravity
// CLI. A --mode flag wins over the --settings in front of it.
var agyProfileFlags = map[string][]string{
	"safe":  {"--settings", agyAskSettings},
	"plan":  {"--settings", agyAskSettings, "--mode", "plan"},
	"edits": {"--settings", agyAskSettings, "--mode", "accept-edits"},
	"yolo":  {"--dangerously-skip-permissions"},
}

// agyProfiles is the stable, declared list of profiles the Antigravity adapter
// supports, in SPEC §5 order.
var agyProfiles = []string{"safe", "plan", "edits", "yolo"}

// agyForbiddenExtra lists the flags refused in launch_args: each sets the
// conversation, the mode, the settings or the initial message, which deck sets
// itself.
var agyForbiddenExtra = []string{
	"--conversation", "--continue", "-c", "--mode", "--settings",
	"--dangerously-skip-permissions", "--prompt-interactive", "-i",
}

// The environment switch every launch sets so that the CLI does not replace
// its own binary under a running session.
const (
	agyNoUpdateKey   = "AGY_CLI_DISABLE_AUTO_UPDATE"
	agyNoUpdateValue = "1"
)

// agyUserHomeKey places Antigravity's data: everything is under
// <HOME>/.gemini.
const agyUserHomeKey = "HOME"

// Agy is the adapter for Antigravity CLI (SPEC §8.6). The CLI mints its
// conversation id at the first prompt, so deck learns it from the agent's own
// hooks and resumes with --conversation.
type Agy struct{}

// NewAgy returns the Antigravity adapter.
func NewAgy() Agy { return Agy{} }

// Kind returns the registry name of the Antigravity adapter.
func (Agy) Kind() string { return "agy" }

// Capabilities declares Antigravity's profiles, its own-minted, resumable
// conversation id and its transcript. Deck does not assign the id, so there is
// no conversation lock and no fresh-once, and it declares no launch name, name
// observation or rename push.
func (Agy) Capabilities() Caps {
	return Caps{
		Profiles:          agyProfiles,
		Resumable:         true,
		HasTranscript:     true,
		Executable:        "agy",
		InitialMessage:    InitialMessageArgv,
		BracketedPaste:    true,
		ProbeBeforeSend:   true,
		TranscriptEnvKeys: []string{agyUserHomeKey},
		// No agy hook says a dialog is open, and the folder-trust dialog comes
		// before any hook.
		WaitingFromPane: true,
	}
}

// DefaultEnv switches the CLI's self-update off, for a launch whose
// environment does not set the switch itself.
func (Agy) DefaultEnv() map[string]string {
	return map[string]string{agyNoUpdateKey: agyNoUpdateValue}
}

// Launch returns `agy`, the profile's flags, ExtraArgs, then `-i <message>`
// when there is an initial message (promptInteractiveArgs). The CLI takes no id for a new
// conversation, so in.ConversationID is not consulted.
func (Agy) Launch(in LaunchInput) ([]string, error) {
	argv, err := agyArgv(nil, in.Profile, in.ExtraArgs)
	if err != nil || in.InitialMessage == "" {
		return argv, err
	}
	return append(argv, promptInteractiveArgs(in.InitialMessage)...), nil
}

// Resume returns the argv Launch returns without a message, with
// `--conversation=<id>` behind `agy`. An empty id is refused.
func (Agy) Resume(in ResumeInput) ([]string, error) {
	if in.ConversationID == "" {
		return nil, fmt.Errorf("agy: resume requires a conversation id")
	}
	return agyArgv([]string{"--conversation=" + in.ConversationID}, in.Profile, in.ExtraArgs)
}

// agyArgv builds the part of the argv Launch and Resume share, with the
// conversation flags of the launch in front of the profile's.
func agyArgv(conversation []string, profile string, extra []string) ([]string, error) {
	flags, ok := agyProfileFlags[profile]
	if !ok {
		return nil, fmt.Errorf("agy: unsupported permission profile %q", profile)
	}
	for _, arg := range extra {
		if name, _, _ := strings.Cut(arg, "="); slices.Contains(agyForbiddenExtra, name) {
			return nil, fmt.Errorf("agy: extra argument %q is refused: %s is not allowed in launch args (deck sets the conversation, the mode, the settings and the initial message itself)", arg, name)
		}
	}
	return slices.Concat([]string{"agy"}, conversation, flags, extra), nil
}

// RelaunchFresh reports whether a relaunch must use Launch instead of
// `--conversation`: the row has no id (R486), or the conversation's transcript
// is confirmed not to exist. The CLI opens an unknown id as a new, empty
// conversation without any error, so deck must not pass one. A location that
// cannot be worked out, or a lookup that fails any other way, answers false,
// so the caller resumes.
func (Agy) RelaunchFresh(in TranscriptInput) bool {
	if in.ConversationID == "" {
		return true
	}
	path := agyTranscriptPath(in)
	return path != "" && transcriptStateAt(path) == transcriptAbsent
}

// Probe classifies a pane with the rules declared for agy.
func (Agy) Probe(pane string) (string, string) { return probe("agy", pane) }

// TranscriptPaths returns the conversation's transcript_full.jsonl under
// <home>/.gemini/antigravity-cli/brain when that file exists, where home is
// HOME as resolved into in.Env (else in.Home) by the caller.
func (Agy) TranscriptPaths(in TranscriptInput) (string, bool) {
	path := agyTranscriptPath(in)
	if path == "" {
		return "", false
	}
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
		return path, true
	}
	return "", false
}

// agyTranscriptPath is where the conversation's transcript is kept, "" when
// that cannot be worked out: no id that is one path component, or no absolute
// home.
func agyTranscriptPath(in TranscriptInput) string {
	brain := agyBrainDir(in)
	if !safeConversationID(in.ConversationID) || brain == "" {
		return ""
	}
	return filepath.Join(brain, in.ConversationID, ".system_generated", "logs", "transcript_full.jsonl")
}

// agyBrainDir is the folder that has one folder for each conversation, "" with
// no absolute home.
func agyBrainDir(in TranscriptInput) string {
	home := in.Env[agyUserHomeKey]
	if home == "" {
		home = in.Home
	}
	if !filepath.IsAbs(home) {
		return ""
	}
	return filepath.Join(home, ".gemini", "antigravity-cli", "brain")
}
