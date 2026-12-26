package agent

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const qwenTestID = "3f8b1c2a-9d4e-4f6a-8b7c-1a2b3c4d5e6f"

// qwenModes pins every profile's --approval-mode value.
var qwenModes = map[string]string{"safe": "default", "plan": "plan", "edits": "auto-edit", "yolo": "yolo"}

func TestQwenLaunchAndResumeArgvPerProfile(t *testing.T) {
	extra := []string{"--model", "m1"}
	for profile, mode := range qwenModes {
		launch, err := NewQwen().Launch(LaunchInput{ConversationID: qwenTestID, Profile: profile})
		want := []string{"qwen", "--session-id", qwenTestID, "--approval-mode", mode}
		if err != nil || !reflect.DeepEqual(launch, want) {
			t.Errorf("%s launch = %q, %v; want %q", profile, launch, err, want)
		}
		launch, err = NewQwen().Launch(LaunchInput{ConversationID: qwenTestID, Profile: profile, ExtraArgs: extra, InitialMessage: "fix -the\nbug"})
		want = []string{"qwen", "--session-id", qwenTestID, "--approval-mode", mode, "--model", "m1", "-i", "fix -the\nbug"}
		if err != nil || !reflect.DeepEqual(launch, want) {
			t.Errorf("%s launch with args and message = %q, %v; want %q", profile, launch, err, want)
		}
		resume, err := NewQwen().Resume(ResumeInput{ConversationID: qwenTestID, Profile: profile, ExtraArgs: extra, Name: "my work"})
		want = []string{"qwen", "--resume=" + qwenTestID, "--approval-mode", mode, "--model", "m1"}
		if err != nil || !reflect.DeepEqual(resume, want) {
			t.Errorf("%s resume = %q, %v; want %q", profile, resume, err, want)
		}
	}
}

func TestQwenPassesNoName(t *testing.T) {
	argv, err := NewQwen().Launch(LaunchInput{ConversationID: qwenTestID, Profile: "safe", Name: "my work"})
	if err != nil || strings.Contains(strings.Join(argv, " "), "my work") {
		t.Fatalf("launch = %q, %v; want no name", argv, err)
	}
}

func TestQwenRefusesLaunchArgsDeckSetsItself(t *testing.T) {
	flags := []string{"--session-id", "--resume", "-r", "--continue", "-c", "--approval-mode", "--yolo", "-y", "--prompt-interactive", "-i"}
	var cases []string
	for _, flag := range flags {
		cases = append(cases, flag, flag+"=value")
	}
	if len(cases) != 20 {
		t.Fatalf("%d cases, want 20", len(cases))
	}
	for _, arg := range cases {
		t.Run(arg, func(t *testing.T) {
			extra := []string{"--model", "m1", arg}
			flag, _, _ := strings.Cut(arg, "=")
			launch, lerr := NewQwen().Launch(LaunchInput{ConversationID: qwenTestID, Profile: "safe", ExtraArgs: extra})
			resume, rerr := NewQwen().Resume(ResumeInput{ConversationID: qwenTestID, Profile: "safe", ExtraArgs: extra})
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

func TestQwenAllowsOtherLaunchArgs(t *testing.T) {
	extra := []string{"--model=m1", "--include-directories", "/x", "--checkpointing", "-d"}
	argv, err := NewQwen().Launch(LaunchInput{ConversationID: qwenTestID, Profile: "safe", ExtraArgs: extra})
	if err != nil || !reflect.DeepEqual(argv[5:], extra) {
		t.Fatalf("launch = %q, %v; want %q appended", argv, err, extra)
	}
}

func TestQwenRefusesAMissingIDAndAnUnknownProfile(t *testing.T) {
	for name, in := range map[string]ResumeInput{
		"no id":   {Profile: "safe"},
		"profile": {ConversationID: qwenTestID, Profile: "auto"},
	} {
		if argv, err := NewQwen().Resume(in); err == nil {
			t.Errorf("%s: resume = %q, want an error", name, argv)
		}
		if argv, err := NewQwen().Launch(LaunchInput{ConversationID: in.ConversationID, Profile: in.Profile}); err == nil {
			t.Errorf("%s: launch = %q, want an error", name, argv)
		}
	}
}

func TestQwenDeclaresItsCapabilities(t *testing.T) {
	caps := NewQwen().Capabilities()
	if !reflect.DeepEqual(caps.Profiles, []string{"safe", "plan", "edits", "yolo"}) || caps.Executable != "qwen" ||
		!caps.AssignsConversationID || !caps.Resumable || !caps.FreshRelaunchWhenLocked {
		t.Fatalf("capabilities = %#v", caps)
	}
	if !reflect.DeepEqual(caps.Name, NameCaps{}) {
		t.Fatalf("qwen declares a name capability: %#v", caps.Name)
	}
	if NewClaude().Capabilities().FreshRelaunchWhenLocked {
		t.Fatal("claude relaunches a locked row fresh")
	}
}

// writeQwenTranscript puts a transcript for qwenTestID under root for the
// project directory slug.
func writeQwenTranscript(t *testing.T, root, slug string) string {
	t.Helper()
	path := filepath.Join(root, "projects", slug, "chats", qwenTestID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestQwenRelaunchFreshUntilTheTranscriptExists(t *testing.T) {
	home := t.TempDir()
	in := TranscriptInput{Home: home, CWD: "/work/my_app.v2/", ConversationID: qwenTestID}
	if !NewQwen().RelaunchFresh(in) {
		t.Fatal("no transcript: want a fresh launch")
	}
	if path, ok := NewQwen().TranscriptPaths(in); ok {
		t.Fatalf("TranscriptPaths = %q for a missing file", path)
	}
	want := writeQwenTranscript(t, filepath.Join(home, ".qwen"), "-work-my-app-v2")
	if NewQwen().RelaunchFresh(in) {
		t.Fatal("transcript saved: want a resume")
	}
	if path, ok := NewQwen().TranscriptPaths(in); !ok || path != want {
		t.Fatalf("TranscriptPaths = %q, %v; want %q", path, ok, want)
	}
}

func TestQwenTranscriptRootFollowsTheSessionEnvironment(t *testing.T) {
	runtimeDir, qwenHome, envHome, home := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	cases := []struct {
		env  map[string]string
		root string
	}{
		{map[string]string{"QWEN_RUNTIME_DIR": runtimeDir, "QWEN_HOME": qwenHome, "HOME": envHome}, runtimeDir},
		{map[string]string{"QWEN_HOME": qwenHome, "HOME": envHome}, qwenHome},
		{map[string]string{"HOME": envHome}, filepath.Join(envHome, ".qwen")},
		{nil, filepath.Join(home, ".qwen")},
	}
	for _, tc := range cases {
		in := TranscriptInput{Home: home, CWD: "/w", ConversationID: qwenTestID, Env: tc.env}
		want := writeQwenTranscript(t, tc.root, "-w")
		if path, ok := NewQwen().TranscriptPaths(in); !ok || path != want {
			t.Errorf("env %v: TranscriptPaths = %q, %v; want %q", tc.env, path, ok, want)
		}
		if NewQwen().RelaunchFresh(in) {
			t.Errorf("env %v: want a resume", tc.env)
		}
		if err := os.RemoveAll(tc.root); err != nil {
			t.Fatal(err)
		}
		if !NewQwen().RelaunchFresh(in) {
			t.Errorf("env %v: transcript gone: want a fresh launch", tc.env)
		}
	}
}

func TestQwenResumesWhenTheTranscriptLocationCannotBeWorkedOut(t *testing.T) {
	home := t.TempDir()
	notADirectory := filepath.Join(home, "file")
	if err := os.WriteFile(notADirectory, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, in := range map[string]TranscriptInput{
		"no home":       {CWD: "/w", ConversationID: qwenTestID},
		"relative root": {Home: home, CWD: "/w", ConversationID: qwenTestID, Env: map[string]string{"QWEN_HOME": "state"}},
		"no cwd":        {Home: home, ConversationID: qwenTestID},
		"unsafe id":     {Home: home, CWD: "/w", ConversationID: "../x"},
		"no id":         {Home: home, CWD: "/w"},
		"lookup error":  {Home: home, CWD: "/w", ConversationID: qwenTestID, Env: map[string]string{"QWEN_HOME": notADirectory}},
	} {
		if NewQwen().RelaunchFresh(in) {
			t.Errorf("%s: want a resume", name)
		}
		if path, ok := NewQwen().TranscriptPaths(in); ok {
			t.Errorf("%s: TranscriptPaths = %q", name, path)
		}
	}
}

// A process started in a symlinked directory sees the directory it resolves
// to, so a transcript under either slug is a saved conversation.
func TestQwenFindsATranscriptOfASymlinkedCwd(t *testing.T) {
	home, base := t.TempDir(), t.TempDir()
	base, err := filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatal(err)
	}
	target, link := filepath.Join(base, "target"), filepath.Join(base, "link")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	in := TranscriptInput{Home: home, CWD: link, ConversationID: qwenTestID}
	want := writeQwenTranscript(t, filepath.Join(home, ".qwen"), qwenSlugOutside.ReplaceAllString(target, "-"))
	if path, ok := NewQwen().TranscriptPaths(in); !ok || path != want || NewQwen().RelaunchFresh(in) {
		t.Fatalf("TranscriptPaths = %q, %v; want %q and a resume", path, ok, want)
	}
}
