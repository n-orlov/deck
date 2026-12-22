package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/skill"
	"github.com/n-orlov/deck/internal/store"
)

// surfaceEnv is a throwaway profile with its own tmux server, and a PATH that
// holds tmux and a long-running stub for each of installed, and nothing else.
// tmux itself runs under the PATH this process started with, since the tmux on
// it may be a script.
func surfaceEnv(t *testing.T, installed ...string) (env []string, bin string) {
	t.Helper()
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("no tmux to launch a pane")
	}
	sleepPath, err := exec.LookPath("sleep")
	if err != nil {
		t.Fatal(err)
	}
	clearDeckProfile(t)
	env = tempDeckEnv(t)
	bin = t.TempDir()
	writeTmuxWrapper(t, bin, tmuxPath, "")
	for _, kind := range installed {
		if err := os.WriteFile(filepath.Join(bin, kind), []byte("#!/bin/sh\nexec "+sleepPath+" 30\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	socket := fmt.Sprintf("surf%d-%d", os.Getpid(), time.Now().UnixNano()%1_000_000_000)
	env = append(env, "DECK_TMUX_SOCKET="+socket, "PATH="+bin, "SHELL=/bin/sh")
	t.Cleanup(func() { killTmuxServer(socket) })
	return env, bin
}

// writeTmuxWrapper puts a tmux on bin that runs tmuxPath under the current
// PATH, appending each command line to log when one is named.
func writeTmuxWrapper(t *testing.T, bin, tmuxPath, log string) {
	t.Helper()
	script := "#!/bin/sh\n"
	if log != "" {
		script += "printf '%s\\n' \"$*\" >>'" + log + "'\n"
	}
	script += "PATH='" + os.Getenv("PATH") + "' exec '" + tmuxPath + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(script), 0o755); err != nil { //nolint:gosec // G703: the test writes into its own temporary directory
		t.Fatal(err)
	}
}

// surfaceSessions lists the profile's stored rows.
func surfaceSessions(t *testing.T) []store.Session {
	t.Helper()
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, "")
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(settings.Paths)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	sessions, err := db.ListSessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return sessions
}

// R499: `deck new` and `deck -ctl new` create qwen and agy sessions, from
// --agent and from config.toml's agent key.
func TestNewAndCtlNewCreateQwenAndAgySessions(t *testing.T) {
	for _, kind := range []string{"qwen", "agy"} {
		for _, verb := range [][]string{{"new"}, {"-ctl", "new"}} {
			for _, source := range []string{"flag", "config"} {
				t.Run(kind+"/"+strings.Join(verb, " ")+"/"+source, func(t *testing.T) {
					env, _ := surfaceEnv(t, kind)
					args := slices.Clone(verb)
					args = append(args, "--name", "one", "--cwd", t.TempDir())
					if source == "flag" {
						args = append(args, "--agent", kind)
					} else {
						configured := filepath.Join(deckEnvValue(t, env, "DECK_HOME"), "config.toml")
						if err := os.WriteFile(configured, []byte("agent = \""+kind+"\"\n"), 0o600); err != nil {
							t.Fatal(err)
						}
					}
					code, stdout, stderr := runWithEnv(t, env, args...)
					if code != 0 || strings.TrimSpace(stdout) != "one" {
						t.Fatalf("deck %v: exit=%d stdout=%q stderr=%q", args, code, stdout, stderr)
					}
					sessions := surfaceSessions(t)
					if len(sessions) != 1 || sessions[0].Agent != kind || sessions[0].Name != "one" {
						t.Fatalf("sessions = %+v, want one %s session", sessions, kind)
					}
				})
			}
		}
	}
}

// R499: a missing qwen or agy executable is reported as for the other kinds,
// by `deck new` and `deck -ctl new`, with no row left behind.
func TestNewAndCtlNewReportAMissingQwenAndAgy(t *testing.T) {
	for _, kind := range []string{"qwen", "agy", "copilot"} {
		for _, verb := range [][]string{{"new"}, {"-ctl", "new"}} {
			t.Run(kind+"/"+strings.Join(verb, " "), func(t *testing.T) {
				env, _ := surfaceEnv(t)
				args := append(slices.Clone(verb), "--agent", kind, "--name", "one", "--cwd", t.TempDir())
				code, stdout, stderr := runWithEnv(t, env, args...)
				if code == 0 || stdout != "" || !strings.Contains(stderr, kind) || !strings.Contains(stderr, "not found on PATH") {
					t.Fatalf("deck %v: exit=%d stdout=%q stderr=%q, want the missing-executable refusal", args, code, stdout, stderr)
				}
				if sessions := surfaceSessions(t); len(sessions) != 0 {
					t.Fatalf("sessions = %+v, want none", sessions)
				}
			})
		}
	}
}

// R499: `-ctl send` probes the pane of a qwen or agy row before typing and
// refuses a dialog even though the row is stored idle. A claude, codex, copilot
// or pi row is not probed: its pane, showing that agent's own dialog where deck
// has a rule for one, is never captured and takes the message.
func TestCtlSendProbesOnlyQwenAndAgyPanes(t *testing.T) {
	cases := []struct {
		kind, capture string
		probed        bool
	}{
		{kind: "claude", capture: "claude/waiting-permission.txt"},
		{kind: "codex", capture: "codex/waiting.txt"},
		{kind: "copilot", capture: "copilot/permission.txt"},
		{kind: "pi"},
		{kind: "qwen", capture: "qwen/waiting-permission.txt", probed: true},
		{kind: "agy", capture: "agy/waiting-permission.txt", probed: true},
	}
	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			pane := ""
			if tc.capture != "" {
				path, err := filepath.Abs(filepath.Join("..", "..", "internal", "agent", "testdata", "probes", tc.capture))
				if err != nil {
					t.Fatal(err)
				}
				body, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				adapter, ok := newAgentRegistry().Lookup(tc.kind)
				if !ok {
					t.Fatalf("no adapter for %s", tc.kind)
				}
				if status, _ := adapter.Probe(string(body)); status != "waiting" {
					t.Fatalf("%s reads as %q, want a dialog the kind's own probe sees", tc.capture, status)
				}
				pane = path
			}
			checkCtlSendProbe(t, tc.kind, pane, tc.probed)
		})
	}
}

// checkCtlSendProbe seeds one idle row of kind whose pane shows the file dialog,
// sends it a message through a tmux that logs its commands, and checks whether
// the pane was captured and whether anything was typed.
func checkCtlSendProbe(t *testing.T, kind, dialog string, probed bool) {
	t.Helper()
	env, bin := surfaceEnv(t)
	realTmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "tmux.log")
	writeTmuxWrapper(t, bin, realTmux, log)
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		t.Setenv(k, v)
	}
	seedIdleRow(t, kind)
	// The pane shows the dialog and nothing after it, as the agent draws it.
	show, last := "printf 'row-ready'", "row-ready"
	if dialog != "" {
		body, err := os.ReadFile(dialog)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(body)), "\n")
		show, last = "/bin/cat '"+dialog+"'", strings.TrimSpace(lines[len(lines)-1])
	}
	socket := deckEnvValue(t, env, "DECK_TMUX_SOCKET")
	if out, err := exec.Command(filepath.Join(bin, "tmux"), "-L", socket, "new-session", "-d", "-s", "deck_row", "-x", "120", "-y", "60",
		"/bin/sh", "-c", show+"; exec /bin/cat").CombinedOutput(); err != nil {
		t.Fatalf("start the pane: %v\n%s", err, out)
	}
	waitPaneHolds(t, filepath.Join(bin, "tmux"), socket, last)
	if err := os.WriteFile(log, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := runWithEnv(t, env, "-ctl", "send", "row", "typed-by-send")
	commands, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	captured := strings.Contains(string(commands), "capture-pane")
	typed := strings.Contains(string(commands), "send-keys")
	if captured != probed {
		t.Errorf("%s: pane captured = %v, want %v; tmux commands:\n%s", kind, captured, probed, commands)
	}
	if probed {
		if code != ctlExitRefused || stdout != "" || !strings.Contains(stderr, "waiting for an answer") || typed {
			t.Errorf("%s: exit=%d stdout=%q stderr=%q typed=%v, want the waiting refusal and no key; tmux commands:\n%s", kind, code, stdout, stderr, typed, commands)
		}
		return
	}
	if code != 0 || strings.TrimSpace(stdout) != "row: sent" || !typed {
		t.Errorf("%s: exit=%d stdout=%q stderr=%q typed=%v, want the message sent", kind, code, stdout, stderr, typed)
	}
}

// R499: a dialog found after a wait ends the send with exit 6, as a stored
// `waiting` that came up during the wait does, and a pane that cannot be read
// ends it with exit 1; nothing is typed by either.
func TestCtlSendPaneRefusalAfterAWaitAndWithNoPane(t *testing.T) {
	env, bin := surfaceEnv(t)
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		t.Setenv(k, v)
	}
	seedIdleRow(t, "qwen")
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, "")
	if err != nil {
		t.Fatal(err)
	}
	db, sessions, err := openDetachedService(settings, newAgentRegistry())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	row := surfaceSessions(t)[0]
	var stderr strings.Builder
	sender := ctlSender{inv: ctlInvocation{verb: "send", stderr: &stderr}}

	if code := sender.paneRefusal(sessions, row, false); code != ctlExitFailure || !strings.Contains(stderr.String(), "no live tmux pane") {
		t.Fatalf("no pane: exit=%d stderr=%q, want %d and the reason", code, stderr.String(), ctlExitFailure)
	}
	dialog, err := filepath.Abs(filepath.Join("..", "..", "internal", "agent", "testdata", "probes", "qwen", "waiting-permission.txt"))
	if err != nil {
		t.Fatal(err)
	}
	tmuxBin := filepath.Join(bin, "tmux")
	socket := deckEnvValue(t, env, "DECK_TMUX_SOCKET")
	if out, err := exec.Command(tmuxBin, "-L", socket, "new-session", "-d", "-s", "deck_row", "-x", "120", "-y", "60",
		"/bin/sh", "-c", "/bin/cat '"+dialog+"'; exec /bin/cat").CombinedOutput(); err != nil {
		t.Fatalf("start the pane: %v\n%s", err, out)
	}
	waitPaneHolds(t, tmuxBin, socket, "Waiting for user confirmation")
	stderr.Reset()
	if code := sender.paneRefusal(sessions, row, true); code != ctlExitWaiting || !strings.Contains(stderr.String(), "nothing was sent") {
		t.Fatalf("after a wait: exit=%d stderr=%q, want %d", code, stderr.String(), ctlExitWaiting)
	}
}

// R499: install-skill gains no target with the new kinds.
func TestInstallSkillTargetsAreUnchanged(t *testing.T) {
	if want := []string{"claude", "codex", "pi", "copilot"}; !slices.Equal(skill.Agents, want) {
		t.Fatalf("skill targets = %v, want %v", skill.Agents, want)
	}
	for _, kind := range []string{"qwen", "agy"} {
		env := tempDeckEnv(t)
		clearDeckProfile(t)
		code, _, stderr := runWithEnv(t, env, "-ctl", "install-skill", "--agent", kind)
		if code == 0 || !strings.Contains(stderr, "is not a skill target") {
			t.Errorf("install-skill --agent %s: exit=%d stderr=%q, want it refused", kind, code, stderr)
		}
	}
}

// seedIdleRow stores one session named row, of kind, on status idle.
func seedIdleRow(t *testing.T, kind string) {
	t.Helper()
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, "")
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(settings.Paths)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.CreateSession(context.Background(), store.CreateSessionInput{
		ID: "row-id", Name: "row", CWD: t.TempDir(), Agent: kind, CapturedPath: "/bin",
		Status: "idle", StatusSource: "hook", StatusAt: time.Now().UnixMilli(), CreatedAt: time.Now().UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
}

// waitPaneHolds waits until the row's pane, scrollback included, shows want.
func waitPaneHolds(t *testing.T, tmuxPath, socket, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		out, err := exec.Command(tmuxPath, "-L", socket, "capture-pane", "-p", "-S", "-", "-t", "deck_row").CombinedOutput()
		if err == nil && strings.Contains(string(out), want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the pane never showed %q: %v\n%s", want, err, out)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
