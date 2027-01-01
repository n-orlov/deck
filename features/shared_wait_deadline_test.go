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

// standInClient starts a stand-in deck client that shows banner and then runs
// the shell text then.
func standInClient(t *testing.T, banner, then string) *ScreenDriver {
	t.Helper()
	script := "stty raw -echo; printf '" + banner + "\\r\\n'; " + then
	client, err := StartScreenDriverWithArgs(context.Background(), "sh", nil, []string{"-c", script}, terminalColumns, terminalRows)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Stop(0) })
	if err := client.WaitForFrame(context.Background(), false, banner); err != nil {
		t.Fatal(err)
	}
	return client
}

// afterLateStateDelay is shell text that runs then once the late state is due,
// and leaves the stand-in client running.
func afterLateStateDelay(then string) string {
	return fmt.Sprintf("sleep %d; %s; exec sleep 600", int(lateStateDelay.Seconds()), then)
}

// drawSidebarRow is shell text that draws one sidebar row, and redrawSidebarRow
// is the same on a cleared screen.
func drawSidebarRow(row string) string {
	return "printf '| " + row + " | pane |\\r\\n'"
}

func redrawSidebarRow(row string) string {
	return "printf '\\033[2J\\033[H'; " + drawSidebarRow(row)
}

// requireFrameInFailures checks that each wait failed and quoted its frame,
// not only the raw terminal bytes after it.
func requireFrameInFailures(t *testing.T, failures map[string]error, shown map[string]string) {
	t.Helper()
	for name, err := range failures {
		if err == nil {
			t.Errorf("%s: the wait passed although its state never comes", name)
			continue
		}
		frame, _, _ := strings.Cut(err.Error(), "\nraw")
		if !strings.Contains(frame, "frame:") || !strings.Contains(frame, shown[name]) {
			t.Errorf("%s: the failure does not quote the frame: %v", name, err)
		}
	}
}

// runLateWaits runs the waits side by side, each on its own stand-in client,
// and fails the test for each that gave up before its state came.
func runLateWaits(t *testing.T, waits map[string]func() error) {
	t.Helper()
	type outcome struct {
		name string
		err  error
	}
	done := make(chan outcome, len(waits))
	for name, wait := range waits {
		go func() { done <- outcome{name, wait()} }()
	}
	for range waits {
		if o := <-done; o.err != nil {
			t.Errorf("%s: a state that comes after %s was not waited for: %v", o.name, lateStateDelay, o.err)
		}
	}
}

// TestScreenAndRowWaitsGiveUpOnlyAtTheSharedDeadline drives the screen step of
// assertions_test.go and the row step of codex_hooks_test.go: text and a row
// status drawn late pass, and ones never drawn fail at the shared limit,
// quoting the frame.
func TestScreenAndRowWaitsGiveUpOnlyAtTheSharedDeadline(t *testing.T) {
	home := t.TempDir()
	writeSyntheticSessionNames(t, home, "alpha")
	h := &ScenarioHarness{Home: home, namedClients: map[string]*ScreenDriver{
		"screen": standInClient(t, "screen-client", afterLateStateDelay("echo late-screen-text")),
		"row":    standInClient(t, "row-client", drawSidebarRow("> alpha starting")+"; "+afterLateStateDelay(redrawSidebarRow("> alpha waiting"))),
	}}
	ctx := context.WithValue(context.Background(), scenarioHarnessKey{}, h)

	runLateWaits(t, map[string]func() error{
		"screen": func() error { return clientScreenContains(ctx, "screen", "late-screen-text") },
		"row": func() error {
			return clientRowContainsWithinThreeSeconds(ctx, "row", "alpha", "waiting")
		},
	})
	if t.Failed() {
		return
	}

	limit := defaultWaitDeadline
	defaultWaitDeadline = 500 * time.Millisecond
	defer func() { defaultWaitDeadline = limit }()
	requireFrameInFailures(t, map[string]error{
		"screen": clientScreenContains(ctx, "screen", "never-drawn-text"),
		"row":    clientRowContainsWithinThreeSeconds(ctx, "row", "alpha", "error"),
	}, map[string]string{"screen": "late-screen-text", "row": "alpha waiting"})
}

// TestReconcileIntervalStepWaitsGiveUpOnlyAtTheSharedDeadline drives the steps
// that say "within one configured reconcile interval": text drawn late, text
// gone late, a row status drawn late and a launch record written late pass,
// and ones that never come fail at the shared limit, quoting the frame.
func TestReconcileIntervalStepWaitsGiveUpOnlyAtTheSharedDeadline(t *testing.T) {
	home := t.TempDir()
	ctx := context.Background()
	db, err := store.OpenPath(home, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.CreateSession(ctx, store.CreateSessionInput{
		ID: "alpha-id", Name: "alpha", CWD: home, Agent: "shell", CapturedPath: "/bin",
		Status: "running", StatusSource: "tmux", StatusAt: 10, CreatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	h := &ScenarioHarness{Home: home, namedClients: map[string]*ScreenDriver{
		"appear": standInClient(t, "appear-client", afterLateStateDelay("echo late-screen-text")),
		"leave":  standInClient(t, "leaving-text", afterLateStateDelay("printf '\\033[2J\\033[Hgone-now\\r\\n'")),
		"row":    standInClient(t, "row-client", drawSidebarRow("> alpha starting")+"; "+afterLateStateDelay(redrawSidebarRow("> alpha running"))),
	}}
	ctx = context.WithValue(ctx, scenarioHarnessKey{}, h)

	written := make(chan error, 1)
	go func() {
		time.Sleep(lateStateDelay)
		path := filepath.Join(home, "log", "deck.jsonl")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			written <- err
			return
		}
		written <- os.WriteFile(path, []byte(`{"event":"launch","session_id":"alpha-id","argv":["sh"]}`+"\n"), 0o600)
	}()
	runLateWaits(t, map[string]func() error{
		"appear": func() error {
			return clientScreenContainsWithinReconcileInterval(ctx, "appear", "late-screen-text")
		},
		"leave": func() error {
			return clientScreenDoesNotContainWithinReconcileInterval(ctx, "leave", "leaving-text")
		},
		"row": func() error { return clientRowContainsWithinReconcile(ctx, "row", "alpha", "running") },
		"audit": func() error {
			return auditHasLaunchRecordCountForSessionWithinReconcileInterval(ctx, 1, "alpha")
		},
	})
	if err := <-written; err != nil {
		t.Fatal(err)
	}
	if t.Failed() {
		return
	}

	limit := defaultWaitDeadline
	defaultWaitDeadline = 500 * time.Millisecond
	defer func() { defaultWaitDeadline = limit }()
	requireFrameInFailures(t, map[string]error{
		"appear": clientScreenContainsWithinReconcileInterval(ctx, "appear", "never-drawn-text"),
		"leave":  clientScreenDoesNotContainWithinReconcileInterval(ctx, "leave", "gone-now"),
		"row":    clientRowContainsWithinReconcile(ctx, "row", "alpha", "error"),
	}, map[string]string{"appear": "late-screen-text", "leave": "gone-now", "row": "alpha running"})
	if err := auditHasLaunchRecordCountForSessionWithinReconcileInterval(ctx, 2, "alpha"); err == nil {
		t.Error("the audit wait passed although no second launch record is written")
	}
}
