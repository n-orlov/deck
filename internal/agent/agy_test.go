package agent

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const agyTestID = "7c1e5a90-2b3d-4c8f-9a16-4e2d8b7f0c13"

// agyWantFlags pins every profile's own flags.
var agyWantFlags = map[string][]string{
	"safe":  {"--settings", `{"agentMode":"","toolPermission":"request-review"}`},
	"plan":  {"--settings", `{"agentMode":"","toolPermission":"request-review"}`, "--mode", "plan"},
	"edits": {"--settings", `{"agentMode":"","toolPermission":"request-review"}`, "--mode", "accept-edits"},
	"yolo":  {"--dangerously-skip-permissions"},
}

func TestAgyLaunchAndResumeArgvPerProfile(t *testing.T) {
	extra := []string{"--model", "m1"}
	for profile, flags := range agyWantFlags {
		launch, err := NewAgy().Launch(LaunchInput{Profile: profile})
		want := append([]string{"agy"}, flags...)
		if err != nil || !reflect.DeepEqual(launch, want) {
			t.Errorf("%s launch = %q, %v; want %q", profile, launch, err, want)
		}
		launch, err = NewAgy().Launch(LaunchInput{ConversationID: agyTestID, Profile: profile, ExtraArgs: extra, InitialMessage: "fix -the\nbug", Name: "my work"})
		want = append(append([]string{"agy"}, flags...), "--model", "m1", "-i", "fix -the\nbug")
		if err != nil || !reflect.DeepEqual(launch, want) {
			t.Errorf("%s launch with args and message = %q, %v; want %q", profile, launch, err, want)
		}
		resume, err := NewAgy().Resume(ResumeInput{ConversationID: agyTestID, Profile: profile, ExtraArgs: extra, Name: "my work"})
		want = append(append([]string{"agy", "--conversation=" + agyTestID}, flags...), "--model", "m1")
		if err != nil || !reflect.DeepEqual(resume, want) {
			t.Errorf("%s resume = %q, %v; want %q", profile, resume, err, want)
		}
	}
}

func TestAgyRefusesLaunchArgsDeckSetsItself(t *testing.T) {
	flags := []string{"--conversation", "--continue", "-c", "--mode", "--settings", "--dangerously-skip-permissions", "--prompt-interactive", "-i"}
	var cases []string
	for _, flag := range flags {
		cases = append(cases, flag, flag+"=value")
	}
	if len(cases) != 16 {
		t.Fatalf("%d cases, want 16", len(cases))
	}
	for _, arg := range cases {
		t.Run(arg, func(t *testing.T) {
			extra := []string{"--model", "m1", arg}
			flag, _, _ := strings.Cut(arg, "=")
			launch, lerr := NewAgy().Launch(LaunchInput{Profile: "safe", ExtraArgs: extra})
			resume, rerr := NewAgy().Resume(ResumeInput{ConversationID: agyTestID, Profile: "yolo", ExtraArgs: extra})
			for _, got := range []struct {
				argv []string
				err  error
			}{{launch, lerr}, {resume, rerr}} {
				if got.argv != nil || got.err == nil || !strings.Contains(got.err.Error(), flag+" is not allowed in launch args") {
					t.Errorf("argv %q, err %v; want a refusal naming %s", got.argv, got.err, flag)
				}
			}
		})
	}
}

func TestAgyAllowsOtherLaunchArgs(t *testing.T) {
	extra := []string{"--model=m1", "--add-dir", "/x", "--conversations", "-ci"}
	argv, err := NewAgy().Launch(LaunchInput{Profile: "yolo", ExtraArgs: extra})
	if err != nil || !reflect.DeepEqual(argv[2:], extra) {
		t.Fatalf("launch = %q, %v; want %q appended", argv, err, extra)
	}
}

func TestAgyRefusesAMissingIDAndAnUnknownProfile(t *testing.T) {
	for name, in := range map[string]ResumeInput{
		"no id":           {Profile: "safe"},
		"unknown profile": {ConversationID: agyTestID, Profile: "auto"},
	} {
		if argv, err := NewAgy().Resume(in); err == nil {
			t.Errorf("%s: resume = %q, want an error", name, argv)
		}
	}
	if argv, err := NewAgy().Launch(LaunchInput{Profile: "auto"}); err == nil {
		t.Errorf("unknown profile: launch = %q, want an error", argv)
	}
}

// R493: deck does not assign the id, so there is no conversation lock and no
// fresh-once; the CLI's self-update is switched off; no name is declared.
func TestAgyCapabilities(t *testing.T) {
	caps := NewAgy().Capabilities()
	if caps.AssignsConversationID || caps.FreshRelaunchWhenLocked || !caps.MintsOwnConversationID() {
		t.Errorf("caps = %+v; want an id the CLI mints, with no lock or fresh-once", caps)
	}
	if !reflect.DeepEqual(caps.Profiles, []string{"safe", "plan", "edits", "yolo"}) || caps.Executable != "agy" {
		t.Errorf("caps = %+v", caps)
	}
	if NewAgy().Kind() != "agy" || caps.InitialMessage != InitialMessageArgv || !caps.BracketedPaste {
		t.Errorf("kind %q, caps %+v", NewAgy().Kind(), caps)
	}
	if got := NewAgy().DefaultEnv(); !reflect.DeepEqual(got, map[string]string{"AGY_CLI_DISABLE_AUTO_UPDATE": "1"}) {
		t.Errorf("default env = %v", got)
	}
}

func TestAgyRelaunchFreshAndTranscriptLocation(t *testing.T) {
	home := t.TempDir()
	in := TranscriptInput{Home: "/nonexistent-home", ConversationID: agyTestID, Env: map[string]string{"HOME": home}}
	path := filepath.Join(home, ".gemini", "antigravity-cli", "brain", agyTestID, ".system_generated", "logs", "transcript_full.jsonl")

	if !NewAgy().RelaunchFresh(in) {
		t.Error("a missing transcript: want a fresh launch")
	}
	if got, ok := NewAgy().TranscriptPaths(in); ok {
		t.Errorf("a missing transcript was located at %q", got)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if NewAgy().RelaunchFresh(in) {
		t.Error("an existing transcript: want a resume")
	}
	if got, ok := NewAgy().TranscriptPaths(in); !ok || got != path {
		t.Errorf("transcript = %q, %v; want %q", got, ok, path)
	}
	in.Env = nil
	in.Home = home
	if got, ok := NewAgy().TranscriptPaths(in); !ok || got != path {
		t.Errorf("transcript under the caller's home = %q, %v; want %q", got, ok, path)
	}
	if !NewAgy().RelaunchFresh(TranscriptInput{Home: home}) {
		t.Error("no id: want a fresh launch")
	}
}

// A location that cannot be worked out answers "resume".
func TestAgyResumesWhenTheTranscriptLocationIsUnknown(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, in := range map[string]TranscriptInput{
		"no home":             {ConversationID: agyTestID},
		"a relative home":     {ConversationID: agyTestID, Env: map[string]string{"HOME": "relative"}},
		"an unsafe id":        {ConversationID: "../x", Home: t.TempDir()},
		"a lookup that fails": {ConversationID: agyTestID, Home: file},
	} {
		if NewAgy().RelaunchFresh(in) {
			t.Errorf("%s: want a resume", name)
		}
		if got, ok := NewAgy().TranscriptPaths(in); ok {
			t.Errorf("%s: located %q", name, got)
		}
	}
}

// R498: only agy declares that its waiting state is read from the pane.
func TestOnlyAgyIsReadForWaiting(t *testing.T) {
	for _, adapter := range []Adapter{NewClaude(), NewCodex(), NewCopilot(), NewPi(), NewQwen(), NewShell(), NewAgy()} {
		if got, want := adapter.Capabilities().WaitingFromPane, adapter.Kind() == "agy"; got != want {
			t.Errorf("%s: WaitingFromPane = %v, want %v", adapter.Kind(), got, want)
		}
	}
}
