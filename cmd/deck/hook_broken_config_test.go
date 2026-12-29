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
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/testexec"
	"github.com/n-orlov/deck/internal/tmux"
)

// The R525 fixture: an isolated deck root holding session row-1, with its own
// adoption setting on and a live pane, and session row-2, whose pane is dead
// and not yet noticed.
type brokenConfigFixture struct {
	paths  config.Paths
	script string
	calls  string
}

// titledStop is a Stop hook of row-1's conversation carrying a title
// adoption would take.
const titledStop = `{"hook_event_name":"Stop","session_id":"conv-1","session_title":"Fix the parser"}`

func newBrokenConfigFixture(t *testing.T) brokenConfigFixture {
	t.Helper()
	path := os.Getenv("PATH")
	isolateDeckEnv(t)
	t.Setenv("PATH", path)
	t.Setenv("TMUX", "")
	socket := fmt.Sprintf("priv-bc-%d-%d", os.Getpid(), time.Now().UnixNano())
	t.Setenv("DECK_TMUX_SOCKET", socket)
	t.Setenv("DECK_SESSION_ID", "row-1")
	t.Setenv("DECK_RECONCILE_MS", "5000")

	paths := defaultPathsFor(os.Getenv("DECK_HOME"))
	out := t.TempDir()
	f := brokenConfigFixture{paths: paths, script: filepath.Join(out, "hook.sh"), calls: filepath.Join(out, "calls")}
	body := fmt.Sprintf("#!/bin/sh\nprintf '%%s %%s\\n' \"$1\" \"$DECK_SESSION_ID\" >> %q\n", f.calls)
	if err := testexec.WriteFile(f.script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	db, err := store.Open(paths)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	client := tmux.Client{Socket: socket}
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() })
	for i, pane := range []struct{ id, name, command string }{
		{"row-1", "api", "sleep 600"},
		{"row-2", "unattended", "exit 9"},
	} {
		row, err := db.CreateSession(ctx, store.CreateSessionInput{
			ID: pane.id, Name: pane.name, NameSource: "derived", CWD: paths.Home, Agent: "claude", CapturedPath: "/bin",
			Status: "running", StatusSource: "hook", StatusAt: 1000, CreatedAt: int64(1000 + i),
			ConversationID: fmt.Sprintf("conv-%d", i+1),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := client.Create(ctx, tmux.Launch{Slug: row.Slug, CWD: paths.Home,
			Command: []string{"/bin/sh", "-c", pane.command}}); err != nil {
			t.Fatal(err)
		}
		if pane.id == "row-2" {
			waitForRetainedDeadPane(t, client, row.Slug)
		}
	}
	on := true
	if err := db.SetHarnessNameAdopt(ctx, "row-1", &on, "user", 1000); err != nil {
		t.Fatal(err)
	}
	return f
}

// validConfig names the fixture's script for both events a hook run offers.
func (f brokenConfigFixture) validConfig() string {
	return fmt.Sprintf("event_hook = %q\nevent_hook_default = true\nevent_hook_events = [\"idle\", \"error\"]\n"+
		"[env]\nSECRET_KEY = \"s3cret-from-the-file\"\n", f.script)
}

// unparsableConfig is validConfig with a seventh line the parser refuses with
// an error that quotes the line's value.
func (f brokenConfigFixture) unparsableConfig() string {
	return f.validConfig() + "[ui]\nmouse = \"s3cret-bad-value\"\n"
}

func (f brokenConfigFixture) writeConfig(t *testing.T, content string) {
	t.Helper()
	if err := os.WriteFile(f.paths.ConfigFile, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f brokenConfigFixture) session(t *testing.T, id string) store.Session {
	t.Helper()
	db, err := store.Open(f.paths)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	session, err := db.GetSession(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return session
}

// requireRunOnDefaults is what a hook run on a broken config leaves: exit 0,
// both statuses recorded, no script run, no name adopted and one stderr line
// naming the file.
func (f brokenConfigFixture) requireRunOnDefaults(t *testing.T) {
	t.Helper()
	code, stdout, stderr := runCapture(t, titledStop, "_hook")
	if code != 0 || stdout != "" {
		t.Fatalf("_hook exit = %d, stdout %q, stderr %q, want 0 and no stdout", code, stdout, stderr)
	}
	if got := f.session(t, "row-1"); got.Status != "idle" || got.Name != "api" {
		t.Fatalf("row-1 = status %q name %q, want idle recorded and the name %q kept", got.Status, got.Name, "api")
	}
	if got := f.session(t, "row-2"); got.Status != "error" {
		t.Fatalf("row-2 status = %q, want the liveness pass to record its death", got.Status)
	}
	if calls, err := os.ReadFile(f.calls); !os.IsNotExist(err) {
		t.Fatalf("the event-hook script ran: %q (%v)", calls, err)
	}
	if strings.Count(stderr, "\n") != 1 || !strings.HasSuffix(stderr, "\n") || !strings.Contains(stderr, f.paths.ConfigFile) {
		t.Fatalf("stderr = %q, want one line naming %s", stderr, f.paths.ConfigFile)
	}
	for _, quoted := range []string{"s3cret", "SECRET_KEY", "mouse", "event_hook", "hook.sh", "true or false"} {
		if strings.Contains(stderr, quoted) {
			t.Fatalf("stderr = %q quotes %q from the file", stderr, quoted)
		}
	}
}

// R525: an unparsable config.toml does not stop status. The control row shows
// that the same file without its bad line runs the script for both events and
// adopts the title.
func TestHookOnUnparsableConfigRecordsStatus(t *testing.T) {
	t.Run("unparsable", func(t *testing.T) {
		f := newBrokenConfigFixture(t)
		f.writeConfig(t, f.unparsableConfig())
		f.requireRunOnDefaults(t)
	})
	t.Run("control", func(t *testing.T) {
		f := newBrokenConfigFixture(t)
		f.writeConfig(t, f.validConfig())
		if code, _, stderr := runCapture(t, titledStop, "_hook"); code != 0 || stderr != "" {
			t.Fatalf("_hook exit = %d, stderr %q", code, stderr)
		}
		calls, err := os.ReadFile(f.calls)
		if err != nil || !strings.Contains(string(calls), "idle row-1\n") || !strings.Contains(string(calls), "error row-2\n") {
			t.Fatalf("event hook calls = %q (%v), want idle for row-1 and error for row-2", calls, err)
		}
		if got := f.session(t, "row-1"); got.Name != "Fix the parser" {
			t.Fatalf("row-1 name = %q, want the adopted title", got.Name)
		}
	})
}

// R525: a config.toml that cannot be read is treated as an unparsable one.
func TestHookOnUnreadableConfigRecordsStatus(t *testing.T) {
	f := newBrokenConfigFixture(t)
	if err := os.Mkdir(f.paths.ConfigFile, 0o700); err != nil {
		t.Fatal(err)
	}
	f.requireRunOnDefaults(t)
}

// R525: the environment still counts over the defaults that stand in for a
// broken file, and a bad value in it still fails the hook.
func TestHookOnUnparsableConfigKeepsEnvironment(t *testing.T) {
	t.Run("bad DECK_CLOCK", func(t *testing.T) {
		f := newBrokenConfigFixture(t)
		f.writeConfig(t, f.unparsableConfig())
		t.Setenv("DECK_CLOCK", "noon")
		code, _, stderr := runCapture(t, titledStop, "_hook")
		if code != 1 || !strings.HasPrefix(stderr, "deck configuration: DECK_CLOCK must be RFC3339") {
			t.Fatalf("_hook exit = %d, stderr %q, want 1 and the DECK_CLOCK error", code, stderr)
		}
		if got := f.session(t, "row-1"); got.Status != "running" || got.StatusAt != 1000 {
			t.Fatalf("row-1 = %q at %d, want it untouched", got.Status, got.StatusAt)
		}
	})
	t.Run("valid DECK_CLOCK", func(t *testing.T) {
		f := newBrokenConfigFixture(t)
		f.writeConfig(t, f.unparsableConfig())
		t.Setenv("DECK_CLOCK", "2031-02-03T04:05:06Z")
		if code, _, stderr := runCapture(t, titledStop, "_hook"); code != 0 {
			t.Fatalf("_hook exit = %d, stderr %q", code, stderr)
		}
		want := time.Date(2031, 2, 3, 4, 5, 6, 0, time.UTC).UnixMilli()
		if got := f.session(t, "row-1"); got.Status != "idle" || got.StatusAt != want {
			t.Fatalf("row-1 = %q at %d, want idle at the frozen %d", got.Status, got.StatusAt, want)
		}
	})
}

// R525 is about a broken file and about `_hook` only: a missing file stays
// silent, and another command refuses a broken one as before.
func TestBrokenConfigScope(t *testing.T) {
	t.Run("_hook with no config.toml", func(t *testing.T) {
		f := newBrokenConfigFixture(t)
		code, _, stderr := runCapture(t, titledStop, "_hook")
		if code != 0 || stderr != "" {
			t.Fatalf("_hook exit = %d, stderr %q, want 0 and silence", code, stderr)
		}
		if got := f.session(t, "row-1"); got.Status != "idle" {
			t.Fatalf("row-1 status = %q, want idle", got.Status)
		}
	})
	t.Run("-ctl list with an unparsable config.toml", func(t *testing.T) {
		f := newBrokenConfigFixture(t)
		f.writeConfig(t, f.unparsableConfig())
		code, stdout, stderr := runCapture(t, "", "-ctl", "list")
		want := fmt.Sprintf("deck -ctl list: configuration: %s:7: ui.mouse must be true or false, got %q\n",
			f.paths.ConfigFile, `"s3cret-bad-value"`)
		if code != ctlExitFailure || stdout != "" || stderr != want {
			t.Fatalf("-ctl list = %d, stdout %q, stderr %q, want %d and %q", code, stdout, stderr, ctlExitFailure, want)
		}
	})
}
