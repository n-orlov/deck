package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/testexec"
)

// qwenLaunch is a test service whose "qwen" writes the value of
// QWEN_CODE_SYSTEM_DEFAULTS_PATH its own process sees to dump.
type qwenLaunch struct {
	svc             Service
	socket, home    string
	qwenHome, dump  string
	hostDefaultPath string
}

const qwenUnset = "<unset>"

func newQwenLaunch(t *testing.T, seed string, configEnv map[string]string, hostDefaults bool) qwenLaunch {
	t.Helper()
	l := qwenLaunch{home: isolateAgentHome(t), qwenHome: t.TempDir(), dump: filepath.Join(t.TempDir(), "defaults-env")}
	t.Setenv("QWEN_HOME", l.qwenHome)
	t.Setenv("QWEN_RUNTIME_DIR", "")
	bin := t.TempDir()
	script := "#!/bin/sh\nprintf '%s' \"${QWEN_CODE_SYSTEM_DEFAULTS_PATH-" + qwenUnset + "}\" > '" + l.dump + ".tmp'\nmv '" + l.dump + ".tmp' '" + l.dump + "'\nexec sleep 60\n"
	if err := testexec.WriteFile(filepath.Join(bin, "qwen"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	l.hostDefaultPath = filepath.Join(t.TempDir(), "system-defaults.json")
	if hostDefaults {
		if err := os.WriteFile(l.hostDefaultPath, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	svc, _, _, socket := newAgentTestService(t, configEnv, seed)
	svc.Agents.Register(agent.Qwen{HostDefaults: l.hostDefaultPath})
	l.svc, l.socket = svc, socket
	return l
}

// effective is the value the pane's own process saw, once it has written it.
func (l qwenLaunch) effective(t *testing.T) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		content, err := os.ReadFile(l.dump)
		if err == nil {
			if err := os.Remove(l.dump); err != nil {
				t.Fatal(err)
			}
			return string(content)
		}
		if time.Now().After(deadline) {
			t.Fatalf("the fake qwen never reported its environment: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// assertNothingUnderQwenHomes fails when the launch wrote into Qwen's own homes.
func (l qwenLaunch) assertNothingUnderQwenHomes(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(l.home, ".qwen")); !os.IsNotExist(err) {
		t.Fatalf("the launch created %s/.qwen (stat err %v)", l.home, err)
	}
	if entries, err := os.ReadDir(l.qwenHome); err != nil || len(entries) != 0 {
		t.Fatalf("QWEN_HOME holds %v, %v; want nothing", entries, err)
	}
}

func sessionNotes(t *testing.T, svc Service, sessionID string) []string {
	t.Helper()
	events, err := svc.Store.ListEvents(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	var notes []string
	for _, event := range events {
		if event.Kind == "note" && event.SessionID == sessionID {
			notes = append(notes, event.Reason)
		}
	}
	return notes
}

// R490: a launch installs deck's settings file under the data root, points the
// pane at it and at the deck binary, and writes nothing under Qwen's homes. A
// relaunch from the same environment does the same.
func TestQwenLaunchPointsThePaneAtDecksSettingsFile(t *testing.T) {
	l := newQwenLaunch(t, "qwen-hooks", nil, false)
	created, err := l.svc.CreateAgent(context.Background(), AgentCreateInput{Name: "Qwen: hooks", CWD: t.TempDir(), Agent: "qwen", PermissionProfile: "safe"})
	if err != nil {
		t.Fatalf("create qwen: %v", err)
	}
	path := agent.QwenSettingsPath(l.svc.DeckHome)
	if got := l.effective(t); got != path {
		t.Fatalf("pane sees %q, want %q", got, path)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != string(agent.QwenSettings()) {
		t.Fatalf("settings file = %q, %v; want the constant", got, err)
	}
	if info, err := os.Stat(filepath.Dir(path)); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("settings dir = %v, %v; want mode 0700", info, err)
	}
	assertTMuxEnvironment(t, l.socket, created.Slug, "DECK_EXE", l.svc.DeckExecutable)
	if created.HookExecutable != l.svc.DeckExecutable {
		t.Fatalf("HookExecutable = %q, want %q", created.HookExecutable, l.svc.DeckExecutable)
	}
	if _, outcome, err := l.svc.Restart(context.Background(), created.ID); err != nil || outcome != ResumeStarted {
		t.Fatalf("restart: %v, outcome %v", err, outcome)
	}
	if got := l.effective(t); got != path {
		t.Fatalf("relaunched pane sees %q, want %q", got, path)
	}
	if notes := sessionNotes(t, l.svc, created.ID); len(notes) != 0 {
		t.Fatalf("notes = %q, want none", notes)
	}
	l.assertNothingUnderQwenHomes(t)
}

// R490's three fallbacks: the launch and the relaunch succeed, a note says why
// and what is lost, and the pane's effective value of the variable is the
// user's own, from whichever layer set it, or unset.
func TestQwenLaunchWithoutHooksLeavesTheVariableAlone(t *testing.T) {
	const own = "/home/me/qwen-defaults.json"
	for name, tc := range map[string]struct {
		sessionEnv, configEnv map[string]string
		processValue          string
		hostDefaults          bool
		decksFileIn           string // the layer that already names deck's own file
		unwritable            bool
		want, note            string
	}{
		"set in the session env": {sessionEnv: map[string]string{agent.QwenDefaultsEnv: own}, want: own, note: "is already set"},
		"set in config env":      {configEnv: map[string]string{agent.QwenDefaultsEnv: own}, want: own, note: "is already set"},
		"inherited by tmux":      {processValue: own, want: own, note: "is already set"},
		"decks file in the env":  {decksFileIn: "session", note: "is already set"},
		"decks file inherited":   {decksFileIn: "process", note: "is already set"},
		"host defaults exist":    {hostDefaults: true, want: qwenUnset, note: "exists"},
		"file not writable":      {unwritable: true, want: qwenUnset, note: "qwen hook instrumentation unavailable"},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.processValue != "" {
				t.Setenv(agent.QwenDefaultsEnv, tc.processValue)
			}
			l := newQwenLaunch(t, "qwen-fallback-"+strings.ReplaceAll(name, " ", "-"), tc.configEnv, tc.hostDefaults)
			switch path := agent.QwenSettingsPath(l.svc.DeckHome); tc.decksFileIn {
			case "session":
				tc.sessionEnv, tc.want = map[string]string{agent.QwenDefaultsEnv: path}, path
			case "process":
				t.Setenv(agent.QwenDefaultsEnv, path)
				tc.want = path
			}
			if tc.unwritable {
				// A regular file where the file's directory belongs: MkdirAll
				// fails, whatever user the test runs as.
				l.svc.DeckHome = t.TempDir()
				if err := os.WriteFile(filepath.Join(l.svc.DeckHome, "qwen"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			created, err := l.svc.CreateAgent(context.Background(), AgentCreateInput{Name: "Qwen: fallback", CWD: t.TempDir(), Agent: "qwen", PermissionProfile: "safe", Env: tc.sessionEnv})
			if err != nil {
				t.Fatalf("create qwen: %v", err)
			}
			if created.Status == "error" {
				t.Fatalf("the launch left the row in %q", created.Status)
			}
			if got := l.effective(t); got != tc.want {
				t.Fatalf("pane sees %q, want %q", got, tc.want)
			}
			notes := sessionNotes(t, l.svc, created.ID)
			if len(notes) != 1 || !strings.Contains(notes[0], tc.note) || !strings.Contains(notes[0], "/clear") {
				t.Fatalf("notes = %q, want one saying %q and that /clear is not followed", notes, tc.note)
			}
			assertTMuxEnvironmentAbsent(t, l.socket, created.Slug, "DECK_EXE")
			if _, err := os.Stat(agent.QwenSettingsPath(l.svc.DeckHome)); err == nil {
				t.Fatal("deck wrote its settings file for a launch that goes without it")
			}
			if _, outcome, err := l.svc.Restart(context.Background(), created.ID); err != nil || outcome != ResumeStarted {
				t.Fatalf("restart: %v, outcome %v", err, outcome)
			}
			if got := l.effective(t); got != tc.want {
				t.Fatalf("relaunched pane sees %q, want %q", got, tc.want)
			}
			if again := sessionNotes(t, l.svc, created.ID); len(again) != 2 {
				t.Fatalf("notes after the relaunch = %q, want a second one", again)
			}
			l.assertNothingUnderQwenHomes(t)
		})
	}
}

// R490: a pane of a running server never sees the environment of the process
// that asks for the launch (`deck -ctl new` run inside a qwen pane carries the
// variable), so that value sets nothing in the session's environment and the
// launch keeps its hooks.
func TestQwenLaunchKeepsHooksWhenOnlyTheCallerSetsTheVariable(t *testing.T) {
	l := newQwenLaunch(t, "qwen-caller-env", nil, false)
	create := func(name string) string {
		t.Helper()
		created, err := l.svc.CreateAgent(context.Background(), AgentCreateInput{Name: name, CWD: t.TempDir(), Agent: "qwen", PermissionProfile: "safe"})
		if err != nil {
			t.Fatalf("create qwen: %v", err)
		}
		return created.ID
	}
	path := agent.QwenSettingsPath(l.svc.DeckHome)
	create("Qwen: starts the server")
	if got := l.effective(t); got != path {
		t.Fatalf("first pane sees %q, want %q", got, path)
	}
	t.Setenv(agent.QwenDefaultsEnv, "/callers/own.json")
	id := create("Qwen: from inside a pane")
	if got := l.effective(t); got != path {
		t.Fatalf("second pane sees %q, want %q", got, path)
	}
	if notes := sessionNotes(t, l.svc, id); len(notes) != 0 {
		t.Fatalf("notes = %q, want none", notes)
	}
	// Without deck's hooks the same pane has the variable unset, not the
	// caller's value.
	if err := os.WriteFile(l.hostDefaultPath, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	create("Qwen: host defaults")
	if got := l.effective(t); got != qwenUnset {
		t.Fatalf("third pane sees %q, want it unset", got)
	}
}
