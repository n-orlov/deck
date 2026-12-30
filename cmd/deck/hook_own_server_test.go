package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/store"
)

// SPEC §9.1 (R526): the liveness pass of a hook looks at the server that holds
// the hook's pane, also when that server lies elsewhere than its name leads to
// and a server of the same name answers there. So does its name adoption.
func TestHookReachesItsOwnServerBesideASameNamedOne(t *testing.T) {
	for _, row := range []struct {
		name string
		// marker is what lies beside the own server's socket, "" for nothing.
		marker string
		// serverHasOther gives the own server another TMUX_TMPDIR than the
		// hook has, as when the session's profile sets one for the pane.
		serverHasOther bool
		// noNamed leaves the place the name leads to without a server.
		noNamed bool
	}{
		{name: "no marker"},
		{name: "a marker for another TMUX_TMPDIR", marker: "TMUX_TMPDIR=/elsewhere\n"},
		{name: "a TMUX_TMPDIR of the pane's own", serverHasOther: true},
		{name: "a TMUX_TMPDIR of the pane's own, and no server there", serverHasOther: true, noNamed: true},
	} {
		t.Run(row.name, func(t *testing.T) {
			f := newPaneHookFixture(t)
			ownDirectory, namedDirectory := shortDirectory(t), shortDirectory(t)
			ownPath := filepath.Join(ownDirectory, fmt.Sprintf("tmux-%d", os.Getuid()), f.client.Socket)
			if err := os.Mkdir(filepath.Dir(ownPath), 0o700); err != nil {
				t.Fatal(err)
			}
			serverDirectory := namedDirectory
			if row.serverHasOther {
				serverDirectory = shortDirectory(t)
			}
			own := func(args ...string) string {
				t.Helper()
				command := exec.Command("tmux", append([]string{"-S", ownPath}, args...)...)
				command.Env = append(os.Environ(), "TMUX_TMPDIR="+serverDirectory)
				output, err := command.CombinedOutput()
				if err != nil {
					t.Fatalf("tmux -S %v: %v: %s", args, err, output)
				}
				return strings.TrimSpace(string(output))
			}
			t.Cleanup(func() { _ = exec.Command("tmux", "-S", ownPath, "kill-server").Run() })
			live, dead := runningRow(t, f, "live"), runningRow(t, f, "dead")
			own("new-session", "-d", "-s", "deck_"+live.Slug, "sleep 600")
			own("select-pane", "-t", "=deck_"+live.Slug+":", "-T", "✳ title on the own server")
			own("set-option", "-g", "remain-on-exit", "on")
			own("new-session", "-d", "-s", "deck_"+dead.Slug, "exit 9")
			t.Setenv("TMUX_TMPDIR", ownDirectory)
			waitForRetainedDeadPane(t, f.client, dead.Slug)
			if row.marker != "" {
				if err := os.WriteFile(ownPath+".deck-placed", []byte(row.marker), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			t.Setenv("TMUX_TMPDIR", namedDirectory)
			if !row.noNamed {
				if output, err := exec.Command("tmux", "-L", f.client.Socket, "new-session", "-d", "-s", "decoy", "sleep 600").CombinedOutput(); err != nil {
					t.Fatalf("start the same-named server: %v: %s", err, output)
				}
				t.Cleanup(func() {
					command := exec.Command("tmux", "-L", f.client.Socket, "kill-server")
					command.Env = append(os.Environ(), "TMUX_TMPDIR="+namedDirectory)
					_ = command.Run()
				})
			}
			t.Setenv("TMUX", own("display-message", "-p", "#{socket_path},#{pid},0"))
			t.Setenv("DECK_SESSION_ID", live.ID)

			requireQuietHook(t, `{"hook_event_name":"Stop","session_id":"conv-live"}`)

			for id, want := range map[string]string{live.ID: "idle", dead.ID: "error"} {
				if got := f.status(t, id); got != want {
					t.Errorf("%s status = %q, want %q", id, got, want)
				}
			}
			after, err := f.db.GetSession(context.Background(), live.ID)
			if err != nil {
				t.Fatal(err)
			}
			if want := "title on the own server"; after.Name != want {
				t.Errorf("adopted name = %q, want the pane title %q", after.Name, want)
			}
		})
	}
}

// shortDirectory is a directory for TMUX_TMPDIR short enough for a socket.
func shortDirectory(t *testing.T) string {
	t.Helper()
	directory, err := os.MkdirTemp("/tmp", "dk-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(directory) })
	return directory
}

// runningRow adds a running Claude row without a tmux session.
func runningRow(t *testing.T, f paneHookFixture, id string) store.Session {
	t.Helper()
	row, err := f.db.CreateSession(context.Background(), store.CreateSessionInput{
		ID: id, Name: id, CWD: f.agentDir, Agent: "claude", CapturedPath: "/bin",
		Status: "running", StatusSource: "hook", StatusAt: 1000, CreatedAt: 1000, ConversationID: "conv-" + id,
		NameSource: "derived",
	})
	if err != nil {
		t.Fatal(err)
	}
	return row
}
