package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

// seedCtlWaitSession seeds one session of the default profile with the given
// agent and status (source hook, verdict stamped now so it is not stale) and
// returns env for runWithEnv and the row's slug. A private tmux socket keeps
// the run away from any real server.
func seedCtlWaitSession(t *testing.T, name, agentKind, status string) (env []string, slug string) {
	t.Helper()
	env = seedCtlSessions(t, nil, nil)
	socket := "ctlwait" + strings.ReplaceAll(strings.ToLower(t.Name()), "/", "")
	if len(socket) > 40 {
		socket = socket[len(socket)-40:]
	}
	t.Setenv("DECK_TMUX_SOCKET", socket)
	env = append(env, "DECK_TMUX_SOCKET="+socket)
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, "default")
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(settings.Paths)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	now := time.Now().UnixMilli()
	row, err := db.CreateSession(context.Background(), store.CreateSessionInput{
		ID: "id-" + name, Name: name, CWD: "/work", Agent: agentKind, CapturedPath: "/bin/sh",
		Status: status, StatusSource: "hook", StatusAt: now, CreatedAt: now, NameSource: "user", PermissionProfile: "safe",
	})
	if err != nil {
		t.Fatal(err)
	}
	return env, row.Slug
}

// liveCtlPane starts a real pane named for slug on the profile's tmux socket.
func liveCtlPane(t *testing.T, slug string) {
	t.Helper()
	socket := os.Getenv("DECK_TMUX_SOCKET")
	if out, err := exec.Command("tmux", "-L", socket, "-f", "/dev/null", "new-session", "-d", "-s", "deck_"+slug, "sleep 60").CombinedOutput(); err != nil { //nolint:gosec // a test's own private tmux socket
		t.Skipf("no usable tmux to hold a live pane: %v: %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() }) //nolint:gosec // a test's own private tmux socket
}

// R436: wait --json is one document for every exit that ends a wait.
func TestCtlWaitJSONIsOneDocument(t *testing.T) {
	for _, tc := range []struct {
		status, outcome string
		code            int
	}{{"idle", "idle", 0}, {"waiting", "waiting", 6}, {"error", "error", 7}} {
		env, _ := seedCtlWaitSession(t, "one", "claude", tc.status)
		code, stdout, _ := runWithEnv(t, env, "-ctl", "wait", "one", "--json")
		var got ctlWaitView
		if err := json.Unmarshal([]byte(stdout), &got); err != nil {
			t.Fatalf("status %s: stdout %q is not one JSON document: %v", tc.status, stdout, err)
		}
		if code != tc.code || got.Outcome != tc.outcome || got.Status != tc.status || got.Session != "one" || got.ID != "id-one" {
			t.Errorf("status %s: exit=%d doc=%+v, want exit %d outcome %s", tc.status, code, got, tc.code, tc.outcome)
		}
	}
}

// R436: wait takes one session and a positive Go duration.
func TestCtlWaitUsageErrors(t *testing.T) {
	env, _ := seedCtlWaitSession(t, "one", "claude", "idle")
	for _, args := range [][]string{{"wait"}, {"wait", "a", "b"}, {"wait", "one", "--timeout"}, {"wait", "one", "--timeout", "soon"},
		{"wait", "one", "--timeout=0s"}, {"wait", "one", "--timeout", "1s", "--timeout=2s"}, {"wait", "one", "--timeout=-1s"}, {"wait", "one", "--bogus"}} {
		code, stdout, stderr := runWithEnv(t, env, append([]string{"-ctl"}, args...)...)
		if code != 2 || stdout != "" || !strings.HasPrefix(stderr, "deck -ctl wait: ") {
			t.Errorf("deck -ctl %q: exit=%d stdout=%q stderr=%q, want 2 and `deck -ctl wait: <cause>`", args, code, stdout, stderr)
		}
	}
}

// R436: a shell session has no turn; its pane being alive and promoted ends the
// wait with 0, and the scoped reconcile is what promotes it with no TUI.
func TestCtlWaitPromotesALiveShellWithoutATUI(t *testing.T) {
	env, slug := seedCtlWaitSession(t, "sh", "shell", "starting")
	liveCtlPane(t, slug)
	code, stdout, stderr := runWithEnv(t, env, "-ctl", "wait", "sh", "--timeout", "20s")
	if code != 0 || stdout != "sh: idle (status running)\n" || stderr != "" {
		t.Fatalf("exit=%d stdout=%q stderr=%q, want 0 and `sh: idle (status running)`", code, stdout, stderr)
	}
}
