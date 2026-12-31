package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/racebuild"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/testexec"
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

// ctlLogDir is the log directory of the profile the environment names, removed.
func ctlLogDir(t *testing.T) string {
	t.Helper()
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, "default")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(settings.Paths.LogDir); err != nil {
		t.Fatal(err)
	}
	return settings.Paths.LogDir
}

// R539: following row changes does not make a verb that only reads create the
// audit log.
func TestCtlReadingVerbsCreateNoLogDirectory(t *testing.T) {
	env := seedCtlSessions(t, []string{"alpha"}, nil)
	dir := ctlLogDir(t)
	for _, args := range [][]string{{"list"}, {"show", "alpha"}, {"group", "list"}} {
		if code, _, stderr := runWithEnv(t, env, append([]string{"-ctl"}, args...)...); code != 0 {
			t.Fatalf("-ctl %v: exit %d, %s", args, code, stderr)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("-ctl %v left the log directory %s behind (stat: %v)", args, dir, err)
		}
	}
}

// R539: a -ctl verb whose variable could not be set still says so in the audit
// log, which that failure is the first to create, and the change stands.
func TestCtlVerbLogsASessionVariableItCouldNotSet(t *testing.T) {
	env, variable := liveCtlRow(t, "crewman", "shell")
	if code, _, stderr := runWithEnv(t, env, "-ctl", "group", "move", "crewman", "crew"); code != 0 {
		t.Fatalf("-ctl group move: exit %d, %s", code, stderr)
	}
	dir := ctlLogDir(t)
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\ncase \" $* \" in *\" set-environment \"*) echo refused >&2; exit 1;; esac\nexec %q \"$@\"\n", tmuxPath)
	if err := testexec.WriteFile(filepath.Join(bin, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if code, _, stderr := runWithEnv(t, env, "-ctl", "group", "rename", "crew", "team"); code != 0 {
		t.Fatalf("-ctl group rename: exit %d, %s", code, stderr)
	}
	if got := variable("DECK_SESSION_GROUP"); got != "DECK_SESSION_GROUP=crew" {
		t.Fatalf("the refused variable reads %q", got)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "deck.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if first, _, _ := strings.Cut(string(raw), "\n"); !strings.Contains(first, "session_env.failed DECK_SESSION_GROUP") || strings.Contains(first, "team") {
		t.Fatalf("want the failure logged first, by variable name alone:\n%s", raw)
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
	// Race instrumentation slows the whole hook several times over; the budget
	// costs nothing when tmux answers.
	if racebuild.Enabled {
		t.Setenv("DECK_RECONCILE_MS", "2000")
	}
	requireQuietHook(t, `{"hook_event_name":"SessionStart","session_id":"conversation-new","source":"clear"}`)
	const want = "DECK_SESSION_CONVERSATION_ID=conversation-new"
	if got := variable("DECK_SESSION_CONVERSATION_ID"); got != want {
		t.Fatalf("after the hook: %q, want %q", got, want)
	}
}

// stallSetEnvironment puts a tmux first in PATH that hangs on set-environment
// and is the real one for every other command. It returns a file that exists
// once the hung command was reached.
func stallSetEnvironment(t *testing.T) (reached string) {
	t.Helper()
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	reached = filepath.Join(bin, "reached")
	script := fmt.Sprintf("#!/bin/sh\ncase \" $* \" in *\" set-environment \"*) : >%q; exec sleep 30;; esac\nexec %q \"$@\"\n", reached, tmuxPath)
	if err := testexec.WriteFile(filepath.Join(bin, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return reached
}

// R539, SPEC §10.4: a tmux that hangs on the variable holds the hook neither
// before its event-hook script starts nor past event_hook_timeout plus the
// reconcile budget. The new conversation stands, the event hook has its result,
// the liveness pass still finds the session that is gone, and the failure is
// logged without the value.
func TestAStalledSessionVariableKeepsTheHookInsideItsBound(t *testing.T) {
	const payload = `{"hook_event_name":"SessionStart","session_id":"conversation-new","source":"clear"}`
	for _, tc := range []struct {
		name, script string
	}{
		{"no event hook", ""},
		{"a hung event hook", "sleep 30\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newEventHookFixture(t, "claude", "running")
			t.Setenv("DECK_SESSION_ID", "row-1")
			t.Setenv("DECK_LAUNCH_GENERATION", "")
			f.seedExtraRows(t, 1) // row-2 has no tmux session: the pass's own work
			f.settings.EventHookTimeout = time.Second
			if racebuild.Enabled {
				f.settings.Reconcile = 2 * time.Second
			}
			bound := f.settings.Reconcile
			if tc.script != "" {
				f.script(t, tc.script)
				bound += f.settings.EventHookTimeout
			}
			reached := stallSetEnvironment(t)

			start := time.Now()
			code, stderr := f.run(payload)
			elapsed := time.Since(start)
			if code != 0 || stderr != "" {
				t.Fatalf("hook exit = %d, stderr %q", code, stderr)
			}
			if _, err := os.Stat(reached); err != nil {
				t.Fatalf("the hook never set the variable: %v", err)
			}
			// The second is for the process's own work around the two bounds; the
			// hung command alone would take tmux's own 5 s.
			if limit := bound + time.Second; elapsed > limit {
				t.Fatalf("_hook took %s with a stalled set-environment, want <= %s", elapsed, limit)
			}
			db, err := store.Open(f.paths)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			row, err := db.GetSession(context.Background(), "row-1")
			if err != nil || row.ConversationID != "conversation-new" {
				t.Fatalf("conversation = %q, %v; want the new one", row.ConversationID, err)
			}
			if gone, err := db.GetSession(context.Background(), "row-2"); err != nil || gone.Status != "stopped" {
				t.Fatalf("the liveness pass left row-2 %q, %v; want stopped", gone.Status, err)
			}
			if tc.script != "" {
				f.requireTimedOutResult(t, "started")
			}
			raw, err := os.ReadFile(filepath.Join(f.settings.Paths.LogDir, "deck.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			log := string(raw)
			if !strings.Contains(log, "session_env.failed DECK_SESSION_CONVERSATION_ID") || strings.Contains(log, "conversation-new") {
				t.Fatalf("want the failure logged by variable name alone:\n%s", log)
			}
		})
	}
}
