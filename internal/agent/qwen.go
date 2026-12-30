package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// qwenApprovalModes maps deck's permission profiles to the value of Qwen
// Code's --approval-mode. The flag is always passed: without it the mode comes
// from the user's own settings, so "safe" has to say `default`.
var qwenApprovalModes = map[string]string{
	"safe":  "default",
	"plan":  "plan",
	"edits": "auto-edit",
	"yolo":  "yolo",
}

// qwenProfiles is the stable, declared list of profiles the Qwen adapter
// supports, in SPEC §5 order.
var qwenProfiles = []string{"safe", "plan", "edits", "yolo"}

// qwenForbiddenExtra lists the flags refused in launch_args: each sets the
// session, the resume target, the approval mode or the initial message, which
// deck sets itself.
var qwenForbiddenExtra = []string{
	"--session-id", "--resume", "-r", "--continue", "-c",
	"--approval-mode", "--yolo", "-y", "--prompt-interactive", "-i",
}

// The environment keys that place Qwen's runtime root: the two that move it,
// and HOME under which it is `.qwen` otherwise.
const (
	qwenRuntimeDirKey = "QWEN_RUNTIME_DIR"
	qwenHomeKey       = "QWEN_HOME"
	qwenUserHomeKey   = "HOME"
)

// qwenSlugOutside matches each character Qwen replaces with `-` when it names
// a project directory after the working directory.
var qwenSlugOutside = regexp.MustCompile(`[^a-zA-Z0-9]`)

// Qwen is the adapter for Qwen Code (SPEC §8.5). Deck assigns the conversation
// id at launch with --session-id and resumes with --resume.
type Qwen struct {
	// HostDefaults overrides the host's system defaults file, whose presence
	// keeps deck's hooks out of a launch. Empty means Qwen Code's own path.
	HostDefaults string
}

// NewQwen returns the Qwen adapter.
func NewQwen() Qwen { return Qwen{} }

// Kind returns the registry name of the Qwen adapter.
func (Qwen) Kind() string { return "qwen" }

// Capabilities declares Qwen's profiles, its caller-assigned, resumable
// conversation id and its transcript. A locked row follows the same relaunch
// rule as any other, because its id stays the same. It declares no launch
// name, name observation or rename push.
func (Qwen) Capabilities() Caps {
	return Caps{
		Profiles:                qwenProfiles,
		AssignsConversationID:   true,
		Resumable:               true,
		FreshRelaunchWhenLocked: true,
		HasTranscript:           true,
		Executable:              "qwen",
		InitialMessage:          InitialMessageArgv,
		BracketedPaste:          true,
		ProbeBeforeSend:         true,
		TranscriptEnvKeys:       []string{qwenRuntimeDirKey, qwenHomeKey, qwenUserHomeKey},
	}
}

// Launch returns `qwen --session-id <id> --approval-mode <mode>`, then
// ExtraArgs, then `-i <message>` when there is an initial message
// (promptInteractiveArgs).
func (Qwen) Launch(in LaunchInput) ([]string, error) {
	argv, err := qwenArgv("--session-id", in.ConversationID, in.Profile, in.ExtraArgs)
	if err != nil || in.InitialMessage == "" {
		return argv, err
	}
	return append(argv, promptInteractiveArgs(in.InitialMessage)...), nil
}

// Resume returns the argv Launch returns without a message, with the one
// element `--resume=<id>` in place of `--session-id <id>`.
func (Qwen) Resume(in ResumeInput) ([]string, error) {
	return qwenArgv("--resume", in.ConversationID, in.Profile, in.ExtraArgs)
}

// qwenArgv builds the part of the argv Launch and Resume share.
func qwenArgv(sessionFlag, conversationID, profile string, extra []string) ([]string, error) {
	mode, ok := qwenApprovalModes[profile]
	if !ok {
		return nil, fmt.Errorf("qwen: unsupported permission profile %q", profile)
	}
	if conversationID == "" {
		return nil, fmt.Errorf("qwen: %s requires a conversation id", sessionFlag)
	}
	for _, arg := range extra {
		if bad := qwenForbiddenExtraFlag(arg); bad != "" {
			return nil, fmt.Errorf("qwen: extra argument %q is refused: %s is not allowed in launch args (deck sets the session, the approval mode and the initial message itself)", arg, bad)
		}
	}
	argv := append([]string{"qwen"}, qwenSessionArgs(sessionFlag, conversationID)...)
	return append(append(argv, "--approval-mode", mode), extra...), nil
}

// qwenSessionArgs spells the session flag and its id. A resume joins the two,
// so the id can never be read as an option of its own (R518).
func qwenSessionArgs(flag, conversationID string) []string {
	if flag == "--resume" {
		return []string{flag + "=" + conversationID}
	}
	return []string{flag, conversationID}
}

// qwenForbiddenExtraFlag returns the refused flag arg spells, bare or in
// --flag=value form, and "" when arg is allowed.
func qwenForbiddenExtraFlag(arg string) string {
	name, _, _ := strings.Cut(arg, "=")
	for _, bad := range qwenForbiddenExtra {
		if name == bad {
			return bad
		}
	}
	return ""
}

// RelaunchFresh reports whether a relaunch must use `--session-id` with the
// same id instead of `--resume`: Qwen saves a conversation with its first
// prompt, and `--resume` of one that never received a prompt exits 1. It
// answers true only when the transcript is confirmed not to exist; a location
// that cannot be worked out, or a lookup that fails any other way, answers
// false, so the caller resumes.
func (Qwen) RelaunchFresh(in TranscriptInput) bool {
	paths := qwenTranscriptCandidates(in)
	for _, path := range paths {
		if transcriptStateAt(path) != transcriptAbsent {
			return false
		}
	}
	return len(paths) > 0
}

// RelaunchTranscriptExists reports whether the lookup of RelaunchFresh finds
// the conversation's transcript (R542), even one whose metadata cannot be read.
func (Qwen) RelaunchTranscriptExists(in TranscriptInput) bool {
	for _, path := range qwenTranscriptCandidates(in) {
		if transcriptStateAt(path).exists() {
			return true
		}
	}
	return false
}

// Probe classifies a pane with the rules declared for qwen.
func (Qwen) Probe(pane string) (string, string) { return probe("qwen", pane) }

// TranscriptPaths returns <root>/projects/<slug>/chats/<id>.jsonl when that
// file exists, where root is QWEN_RUNTIME_DIR, else QWEN_HOME, else
// <home>/.qwen, as resolved into in.Env (and in.Home) by the caller.
func (Qwen) TranscriptPaths(in TranscriptInput) (string, bool) {
	for _, path := range qwenTranscriptCandidates(in) {
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return path, true
		}
	}
	return "", false
}

// qwenTranscriptCandidates lists where the conversation's transcript can be:
// under the slug of the cleaned working directory and, when that directory is
// reached through a symlink, under the slug of the directory it resolves to
// (which is what a process started there sees as its cwd). It returns nothing
// when the location cannot be worked out: no id that is one path component, no
// working directory, or no absolute root.
func qwenTranscriptCandidates(in TranscriptInput) []string {
	root := qwenRoot(in)
	if !safeConversationID(in.ConversationID) || in.CWD == "" || !filepath.IsAbs(root) {
		return nil
	}
	cwds := []string{filepath.Clean(in.CWD)}
	if resolved, err := filepath.EvalSymlinks(cwds[0]); err == nil && resolved != cwds[0] {
		cwds = append(cwds, resolved)
	}
	paths := make([]string, len(cwds))
	for i, cwd := range cwds {
		paths[i] = filepath.Join(root, "projects", qwenSlugOutside.ReplaceAllString(cwd, "-"), "chats", in.ConversationID+".jsonl")
	}
	return paths
}

// qwenRoot is Qwen's runtime root for the session, "" when unknown.
func qwenRoot(in TranscriptInput) string {
	for _, key := range []string{qwenRuntimeDirKey, qwenHomeKey} {
		if root := in.Env[key]; root != "" {
			return root
		}
	}
	home := in.Env[qwenUserHomeKey]
	if home == "" {
		home = in.Home
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".qwen")
}
