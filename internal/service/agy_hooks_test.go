package service

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/agent"
)

// assertNothingUnderGemini fails when a launch wrote into Antigravity's home.
func (l agyLaunch) assertNothingUnderGemini(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(l.home, ".gemini")); !os.IsNotExist(err) {
		t.Fatalf("the launch created %s/.gemini (stat err %v)", l.home, err)
	}
}

// R495: a launch writes deck's hooks file under the data root, adds that
// directory with --add-dir in front of the initial message, points the pane at
// the deck binary and writes nothing under ~/.gemini. A relaunch does the same.
func TestAgyLaunchInstallsDecksHooksAndAddsItsDirectory(t *testing.T) {
	l := newAgyLaunch(t, "agy-hooks", nil)
	created, err := l.svc.CreateAgent(context.Background(), AgentCreateInput{
		Name: "agy one", CWD: t.TempDir(), Agent: "agy", PermissionProfile: "edits",
		LaunchArgs: []string{"--model", "m1"}, InitialMessage: "hello there",
	})
	if err != nil {
		t.Fatalf("create agy: %v", err)
	}
	l.pane(t)
	dir := filepath.Join(l.svc.DeckHome, "agy")
	want := slices.Concat(agyPlain, []string{"--add-dir", dir, "-i", "<initial message: 11 bytes>"})
	if argv, _ := lastLaunchArgv(t, l.logger.Path()); !slices.Equal(argv, want) {
		t.Fatalf("argv = %q, want %q", argv, want)
	}
	path := filepath.Join(dir, ".agents", "hooks.json")
	if got, err := os.ReadFile(path); err != nil || string(got) != string(agent.AgyHooks()) {
		t.Fatalf("hooks file = %q, %v; want the constant", got, err)
	}
	if info, err := os.Stat(filepath.Dir(path)); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("hooks dir = %v, %v; want mode 0700", info, err)
	}
	assertTMuxEnvironment(t, l.svc.TMux.Socket, created.Slug, "DECK_EXE", l.svc.DeckExecutable)
	if created.HookExecutable != l.svc.DeckExecutable {
		t.Fatalf("HookExecutable = %q, want %q", created.HookExecutable, l.svc.DeckExecutable)
	}
	l.assertNothingUnderGemini(t)

	if _, outcome, err := l.svc.Restart(context.Background(), created.ID); err != nil || outcome != ResumeStarted {
		t.Fatalf("restart: %v, outcome %v", err, outcome)
	}
	l.pane(t)
	if argv, _ := lastLaunchArgv(t, l.logger.Path()); !slices.Equal(argv, l.plain()) {
		t.Fatalf("relaunch argv = %q, want %q", argv, l.plain())
	}
	l.assertNothingUnderGemini(t)
}

// R495: without the hooks deck could never learn the conversation, so a launch
// that cannot write the file fails with an error that names its path, and so
// does a relaunch.
func TestAgyLaunchFailsNamingTheHooksFileItCannotWrite(t *testing.T) {
	l := newAgyLaunch(t, "agy-unwritable", nil)
	// A regular file where the file's directory belongs: MkdirAll fails,
	// whatever user the test runs as.
	l.svc.DeckHome = t.TempDir()
	if err := os.WriteFile(filepath.Join(l.svc.DeckHome, "agy"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(l.svc.DeckHome, "agy", ".agents", "hooks.json")
	created, err := l.svc.CreateAgent(context.Background(), AgentCreateInput{Name: "agy one", CWD: t.TempDir(), Agent: "agy", PermissionProfile: "safe"})
	if err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("create = %v, want an error naming %s", err, path)
	}
	rows, err := l.db.ListSessions(context.Background())
	if err != nil || len(rows) != 1 || rows[0].Status != "error" {
		t.Fatalf("rows = %#v, %v (created %q); want one failed row", rows, err, created.ID)
	}
	if _, err := os.Stat(l.dump); !os.IsNotExist(err) {
		t.Fatalf("agy was started (stat err %v)", err)
	}
	_, _, err = l.svc.Resume(context.Background(), rows[0].ID)
	if err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("resume = %v, want an error naming %s", err, path)
	}
	l.assertNothingUnderGemini(t)
}
