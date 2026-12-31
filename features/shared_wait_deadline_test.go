package features

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cucumber/godog"
	"github.com/n-orlov/deck/internal/store"
)

// lateStateDelay is how late the awaited state comes in these tests: longer
// than any fixed limit the waits had before they shared defaultWaitDeadline
// (SPEC §13.2).
const lateStateDelay = 6 * time.Second

// TestHookEventWaitGivesUpOnlyAtTheSharedDeadline drives the step that waits
// for a fake Claude hook to be stored: an event stored late passes, and one
// that is never stored fails at the shared limit, quoting the pane.
func TestHookEventWaitGivesUpOnlyAtTheSharedDeadline(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not on PATH")
	}
	home := t.TempDir()
	socket := fmt.Sprintf("deck_test_late_hook_%d", os.Getpid())
	h := &ScenarioHarness{Home: home, Socket: socket}
	ctx := context.WithValue(context.Background(), scenarioHarnessKey{}, h)
	defer func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() }()

	db, err := store.OpenPath(home, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.CreateSession(ctx, store.CreateSessionInput{
		ID: "late-id", Name: "late", CWD: home, Agent: "claude", CapturedPath: "/bin",
		Status: "running", StatusSource: "hook", StatusAt: 10, CreatedAt: 1, ConversationID: "conv-late",
	}); err != nil {
		t.Fatal(err)
	}
	slug, err := sessionSlugByName(h, "late")
	if err != nil {
		t.Fatal(err)
	}
	// No hook runs in this pane: the test stores the event itself.
	if out, err := exec.Command("tmux", "-L", socket, "new-session", "-d", "-s", "deck_"+slug, "echo stand-in-pane; cat >/dev/null").CombinedOutput(); err != nil {
		t.Fatalf("start stand-in pane: %v: %s", err, out)
	}

	stored := make(chan error, 1)
	go func() {
		time.Sleep(lateStateDelay)
		_, err := db.DB().Exec(`INSERT INTO events (session_id, at, kind, reason, payload) VALUES ('late-id', 50, 'session_start', '', '')`)
		stored <- err
	}()
	waitErr := fakeClaudeFires(ctx, "late", "SessionStart", "late", "conversation", &godog.Table{})
	if err := <-stored; err != nil {
		t.Fatal(err)
	}
	if waitErr != nil {
		t.Fatalf("an event stored after %s was not waited for: %v", lateStateDelay, waitErr)
	}

	limit := defaultWaitDeadline
	defaultWaitDeadline = 500 * time.Millisecond
	defer func() { defaultWaitDeadline = limit }()
	err = fakeClaudeFires(ctx, "late", "SessionStart", "late", "conversation", &godog.Table{})
	if err == nil {
		t.Fatal("the wait passed although no further event was stored")
	}
	if !strings.Contains(err.Error(), "stand-in-pane") {
		t.Fatalf("the failure does not quote the pane: %v", err)
	}
}

// TestClientExitWaitGivesUpOnlyAtTheSharedDeadline drives the step that waits
// for a client to exit: a client that exits late passes, and one that never
// exits fails at the shared limit, quoting the frame.
func TestClientExitWaitGivesUpOnlyAtTheSharedDeadline(t *testing.T) {
	// The stand-in client reads the step's "q" and then runs then.
	start := func(t *testing.T, banner, then string) context.Context {
		t.Helper()
		script := "stty raw -echo; echo " + banner + "; dd bs=1 count=1 of=/dev/null 2>/dev/null; " + then
		client, err := StartScreenDriverWithArgs(context.Background(), "sh", nil, []string{"-c", script}, terminalColumns, terminalRows)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = client.Stop(0) })
		if err := client.WaitForFrame(context.Background(), false, banner); err != nil {
			t.Fatal(err)
		}
		h := &ScenarioHarness{Home: t.TempDir(), namedClients: map[string]*ScreenDriver{"A": client}}
		return context.WithValue(context.Background(), scenarioHarnessKey{}, h)
	}

	ctx := start(t, "client-exits-late", fmt.Sprintf("exec sleep %d", int(lateStateDelay.Seconds())))
	if err := clientExitsCleanly(ctx, "A"); err != nil {
		t.Fatalf("a client that exits after %s was not waited for: %v", lateStateDelay, err)
	}

	ctx = start(t, "client-never-exits", "exec sleep 600")
	limit := defaultWaitDeadline
	defaultWaitDeadline = 500 * time.Millisecond
	defer func() { defaultWaitDeadline = limit }()
	err := clientExitsCleanly(ctx, "A")
	if err == nil {
		t.Fatal("the wait passed although the client never exits")
	}
	if frame, _, _ := strings.Cut(err.Error(), "\nraw "); !strings.Contains(frame, "frame:") || !strings.Contains(frame, "client-never-exits") {
		t.Fatalf("the failure does not quote the frame: %v", err)
	}
}
