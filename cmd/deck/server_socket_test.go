package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/testexec"
	"github.com/n-orlov/deck/internal/tmux"
)

// R526 (SPEC §9.1): DECK_TMUX_SOCKET in a server deck starts is the launching
// deck's own, or absent when it has none.

// serverVariableLine is what show-environment answers for name on socket, ""
// when the server does not hold it.
func serverVariableLine(socket, name string) string {
	output, err := exec.Command("tmux", "-L", socket, "show-environment", "-g", name).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(output))
}

// inPaneOf makes this process look like a deck in a pane of the server on
// socket.
func inPaneOf(t *testing.T, socket string) {
	t.Helper()
	output, err := exec.Command("tmux", "-L", socket, "display-message", "-p", "#{socket_path}").Output()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX", strings.TrimSpace(string(output))+",1,0")
	t.Setenv("DECK_SESSION_ID", "calling-pane")
}

func TestServerSocketVariableIsTheLaunchersOwn(t *testing.T) {
	for _, own := range []bool{true, false} {
		name := "absent in the launcher"
		if own {
			name = "set in the launcher"
		}
		t.Run(name, func(t *testing.T) {
			f := newPaneHookFixture(t)
			first := f.client.Socket
			f.session(t, "row-a", "conv-a", "sleep 600", nil)
			if got := serverVariableLine(first, "DECK_TMUX_SOCKET"); got != "DECK_TMUX_SOCKET="+first {
				t.Fatalf("first server: %q", got)
			}
			// The launcher is a pane of the first server, whose environment
			// names that server's socket.
			inPaneOf(t, first)
			second := tmux.Client{Socket: first + "-2"}
			t.Cleanup(func() { _ = exec.Command("tmux", "-L", second.Socket, "kill-server").Run() })
			want := ""
			t.Setenv("DECK_TMUX_SOCKET", "")
			if own {
				want = "DECK_TMUX_SOCKET=" + second.Socket
				t.Setenv("DECK_TMUX_SOCKET", second.Socket)
			} else if err := os.Unsetenv("DECK_TMUX_SOCKET"); err != nil {
				t.Fatal(err)
			}

			if _, err := second.Create(context.Background(), tmux.Launch{Slug: "row-b", CWD: f.agentDir,
				Command: []string{"/bin/sh", "-c", "sleep 600"}}); err != nil {
				t.Fatal(err)
			}

			if got := serverVariableLine(second.Socket, "DECK_TMUX_SOCKET"); got != want {
				t.Errorf("second server: %q, want %q", got, want)
			}
		})
	}
	t.Run("a hook in the second server finds the second", func(t *testing.T) { secondServerHook(t, false) })
	t.Run("a hook in the second server, started under the pane's own TMUX_TMPDIR, finds the second",
		func(t *testing.T) { secondServerHook(t, true) })
}

// secondServerHook starts two servers with different DECK_TMUX_SOCKET values,
// the second from a pane of the first, and runs `deck _hook` with the
// environment a pane of the second has. Its liveness pass sees the second
// server: the live session there stays running and the dead one is recorded.
// With ownDirectory the launching pane has a TMUX_TMPDIR that the first server
// has not: the second server's socket lies there, and its panes do not have
// the variable.
func secondServerHook(t *testing.T, ownDirectory bool) {
	f := newPaneHookFixture(t)
	first := f.client.Socket
	f.session(t, "row-a", "conv-a", "sleep 600", nil)
	// row-a lives on the first server, which the second server's hook does not
	// see; it is not part of what is asserted.
	inPaneOf(t, first)
	directory := os.Getenv("TMUX_TMPDIR")
	if ownDirectory {
		launcherDirectory, err := os.MkdirTemp("/tmp", "dk-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(launcherDirectory) })
		t.Setenv("TMUX_TMPDIR", launcherDirectory)
	}
	f.client = tmux.Client{Socket: first + "-2"}
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", f.client.Socket, "kill-server").Run() })
	t.Setenv("DECK_TMUX_SOCKET", f.client.Socket)

	dump := filepath.Join(t.TempDir(), "pane.env")
	home := os.Getenv("DECK_HOME")
	// session is f.session with the pane variables a launch gives its pane.
	session := func(id, conversation, command string) store.Session {
		row, err := f.db.CreateSession(context.Background(), store.CreateSessionInput{
			ID: id, Name: id, CWD: f.agentDir, Agent: "claude", CapturedPath: "/bin",
			Status: "running", StatusSource: "hook", StatusAt: 1000, CreatedAt: 1000, ConversationID: conversation,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.client.Create(context.Background(), tmux.Launch{Slug: row.Slug, CWD: f.agentDir,
			Command: []string{"/bin/sh", "-c", command},
			Env:     map[string]string{"DECK_SESSION_ID": id, "DECK_HOME": home}}); err != nil {
			t.Fatal(err)
		}
		return row
	}
	session("row-1", "conv-1", "env -0 >'"+dump+".tmp' && mv '"+dump+".tmp' '"+dump+"'; sleep 600")
	session("row-2", "conv-2", "sleep 600")
	waitForRetainedDeadPane(t, f.client, session("row-3", "conv-3", "exit 9").Slug)

	var raw []byte
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var err error
		if raw, err = os.ReadFile(dump); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the pane never wrote its environment: %v", err)
		}
	}
	// This process takes the pane's environment, whatever it held before.
	for _, name := range []string{"DECK_TMUX_SOCKET", "DECK_HOME", "DECK_SESSION_ID", "TMUX", "TMUX_TMPDIR"} {
		t.Setenv(name, "")
	}
	for _, entry := range strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00") {
		if name, value, ok := strings.Cut(entry, "="); ok {
			t.Setenv(name, value)
		}
	}
	if got := os.Getenv("DECK_TMUX_SOCKET"); got != f.client.Socket {
		t.Fatalf("DECK_TMUX_SOCKET in a pane of the second server = %q, want %q", got, f.client.Socket)
	}
	if got := os.Getenv("TMUX_TMPDIR"); got != directory {
		t.Fatalf("TMUX_TMPDIR in a pane of the second server = %q, want the first server's %q", got, directory)
	}
	if got := serverVariableLine(first, "DECK_TMUX_SOCKET"); got != "DECK_TMUX_SOCKET="+first {
		t.Fatalf("the first server's value = %q, want it to differ", got)
	}

	requireQuietHook(t, `{"hook_event_name":"Stop","session_id":"conv-1"}`)

	for id, want := range map[string]string{"row-1": "idle", "row-2": "running", "row-3": "error"} {
		if got := f.status(t, id); got != want {
			t.Errorf("%s status = %q, want %q", id, got, want)
		}
	}
}

// A pane's server that has the hook's socket name and lies elsewhere than that
// name leads to is asked which server is meant. The question is inside the
// bound of the hook's liveness pass, at its default here, and a SessionEnd
// hook, which runs no tmux, does not ask it: a server that never answers holds
// neither.
func TestHookAsksThePanesServerInsideItsBounds(t *testing.T) {
	f := newPaneHookFixture(t)
	for _, id := range []string{"ending", "notifying"} {
		if _, err := f.db.CreateSession(context.Background(), store.CreateSessionInput{
			ID: id, Name: id, CWD: f.agentDir, Agent: "claude", CapturedPath: "/bin",
			Status: "running", StatusSource: "hook", StatusAt: 1000, CreatedAt: 1000, ConversationID: "conv-" + id,
		}); err != nil {
			t.Fatal(err)
		}
	}
	bin := t.TempDir()
	calls := filepath.Join(bin, "calls")
	if err := testexec.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\necho \"$*\" >>'"+calls+"'\nexec sleep 30\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	server := filepath.Join(t.TempDir(), f.client.Socket)
	t.Setenv("TMUX", server+",1,0")

	t.Setenv("DECK_SESSION_ID", "ending")
	requireQuietHook(t, `{"hook_event_name":"SessionEnd","session_id":"conv-ending","reason":"logout"}`)
	if raw, err := os.ReadFile(calls); !os.IsNotExist(err) {
		t.Errorf("SessionEnd ran tmux: %q, %v", raw, err)
	}
	if got := f.status(t, "ending"); got != "stopped" {
		t.Errorf("status after SessionEnd = %q", got)
	}

	t.Setenv("DECK_SESSION_ID", "notifying")
	started := time.Now()
	code, stdout, stderr := runCapture(t, `{"hook_event_name":"Notification","session_id":"conv-notifying","notification_type":"permission_prompt"}`, "_hook")
	// A question outside the pass would take a tmux command's own 5 s first.
	if elapsed := time.Since(started); elapsed >= 5*time.Second {
		t.Errorf("the hook took %s on a stalled server, want it inside its liveness bound", elapsed)
	}
	if code != 0 || stdout != "" || !strings.Contains(stderr, "ran out of its") {
		t.Errorf("_hook exit = %d, stdout %q, stderr %q, want exit 0 and the skipped-pass line", code, stdout, stderr)
	}
	if got := f.status(t, "notifying"); got != "waiting" {
		t.Errorf("status after Notification = %q", got)
	}
	raw, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(raw), "-S "+server+" display-message -p #{pid}\n"; got != want {
		t.Errorf("tmux calls = %q, want the one question %q", got, want)
	}
}
