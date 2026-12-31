package main

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

// liveCtlRow seeds one row of agentKind named name with a live tmux session on a
// private server, and returns the run's environment and a read of one variable
// of that session.
func liveCtlRow(t *testing.T, name, agentKind string) (env []string, variable func(key string) string) {
	t.Helper()
	env = seedCtlSessions(t, nil, nil)
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, "default")
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(settings.Paths)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	at := time.Unix(1000, 0).UnixMilli()
	if _, err := db.CreateSession(context.Background(), store.CreateSessionInput{
		ID: "id-" + name, Name: name, CWD: "/work", Agent: agentKind, CapturedPath: "/bin/sh",
		Status: "idle", StatusSource: "hook", StatusAt: at, CreatedAt: at, NameSource: "user", PermissionProfile: "safe",
	}); err != nil {
		t.Fatal(err)
	}
	socket := "rowenv" + strings.ToLower(t.Name())
	socket = socket[max(0, len(socket)-40):]
	t.Setenv("DECK_TMUX_SOCKET", socket)
	env = append(env, "DECK_TMUX_SOCKET="+socket)
	// The row's slug is its name in these tests.
	if out, err := exec.Command("tmux", "-L", socket, "new-session", "-d", "-s", "deck_"+name, "sleep 60").CombinedOutput(); err != nil {
		t.Fatalf("new-session: %v: %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() })
	return env, func(key string) string {
		t.Helper()
		out, err := exec.Command("tmux", "-L", socket, "show-environment", "-t", "=deck_"+name, key).CombinedOutput()
		if err != nil {
			t.Fatalf("show-environment %s: %v: %s", key, err, out)
		}
		return strings.TrimSuffix(string(out), "\n")
	}
}

// R539: every -ctl verb that changes a variable's value sets it in the live
// session, in the -ctl process.
func TestCtlVerbsKeepTheSessionVariablesCurrent(t *testing.T) {
	env, variable := liveCtlRow(t, "crewman", "shell")
	for _, step := range []struct {
		args      []string
		key, want string
	}{
		{[]string{"group", "move", "crewman", "crew"}, "DECK_SESSION_GROUP", "crew"},
		{[]string{"group", "rename", "crew", "team"}, "DECK_SESSION_GROUP", "team"},
		{[]string{"group", "delete", "team", "--move-to-default"}, "DECK_SESSION_GROUP", ""},
		{[]string{"rename", "crewman", "mate"}, "DECK_SESSION_NAME", "mate"},
	} {
		if code, _, stderr := runWithEnv(t, env, append([]string{"-ctl"}, step.args...)...); code != 0 {
			t.Fatalf("-ctl %v: exit %d, %s", step.args, code, stderr)
		}
		if got := variable(step.key); got != step.key+"="+step.want {
			t.Fatalf("after -ctl %v: %q, want %q", step.args, got, step.key+"="+step.want)
		}
	}
}

// R539: the hook that moves the row onto a new conversation sets it in the live
// session.
func TestHookSetsDeckSessionConversationID(t *testing.T) {
	env, variable := liveCtlRow(t, "hooked", "claude")
	for _, kv := range env {
		key, value, _ := strings.Cut(kv, "=")
		t.Setenv(key, value)
	}
	t.Setenv("DECK_SESSION_ID", "id-hooked")
	t.Setenv("DECK_LAUNCH_GENERATION", "")
	if err := os.Unsetenv("DECK_PROFILE"); err != nil {
		t.Fatal(err)
	}
	requireQuietHook(t, `{"hook_event_name":"SessionStart","session_id":"conversation-new","source":"clear"}`)
	const want = "DECK_SESSION_CONVERSATION_ID=conversation-new"
	if got := variable("DECK_SESSION_CONVERSATION_ID"); got != want {
		t.Fatalf("after the hook: %q, want %q", got, want)
	}
}
