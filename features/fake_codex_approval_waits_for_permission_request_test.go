package features

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/store"
)

// TestFakeCodexApprovalWaitsForThePermissionRequestEvent pins the sync point
// of the `fake Codex session "N" requests approval to run tool "T"` step: it
// may return only once the PermissionRequest hook's own event is stored for
// that session, after the step began. A probe writes "probe.running" events
// for the same row, and counting any event let the step return before the
// hook had landed (codex_hooks.feature:13).
//
// The pane here is a plain `cat`, so no hook ever fires; the events are
// written by the test while the step waits.
func TestFakeCodexApprovalWaitsForThePermissionRequestEvent(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not on PATH")
	}
	home := t.TempDir()
	socket := fmt.Sprintf("deck_test_codex_approval_%d", os.Getpid())
	h := &ScenarioHarness{Home: home, Socket: socket}
	ctx := context.WithValue(context.Background(), scenarioHarnessKey{}, h)
	defer func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() }()

	db, err := store.OpenPath(home, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, name := range []string{"asker", "other"} {
		if _, err := db.CreateSession(ctx, store.CreateSessionInput{
			ID: name + "-id", Name: name, CWD: home, Agent: "codex", CapturedPath: "/bin",
			Status: "running", StatusSource: "hook", StatusAt: 10, CreatedAt: 1,
		}); err != nil {
			t.Fatal(err)
		}
	}
	slug, err := sessionSlugByName(h, "asker")
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("tmux", "-L", socket, "new-session", "-d", "-s", "deck_"+slug, "cat >/dev/null").CombinedOutput(); err != nil {
		t.Fatalf("start asker pane: %v: %s", err, out)
	}

	writeEvent := func(sessionID, kind string) {
		if _, err := db.DB().Exec(`INSERT INTO events (session_id, at, kind, reason, payload) VALUES (?, ?, ?, '', '')`, sessionID, 50, kind); err != nil {
			t.Error(err)
		}
	}
	// step runs the step and writes one event while it waits.
	step := func(sessionID, kind string) error {
		done := make(chan struct{})
		go func() {
			defer close(done)
			time.Sleep(300 * time.Millisecond)
			writeEvent(sessionID, kind)
		}()
		err := fakeCodexRequestsApprovalForTool(ctx, "asker", "apply_patch")
		<-done
		return err
	}

	// The two waits that must fail get a short limit of their own: long enough
	// for the written event to land inside it, far below the shared one.
	limit := defaultWaitDeadline
	defaultWaitDeadline = 2 * time.Second
	defer func() { defaultWaitDeadline = limit }()
	writeEvent("asker-id", "permission_request") // from before the step began
	if err := step("asker-id", "probe.running"); err == nil {
		t.Fatal(`the step returned although only a "probe.running" event was stored after it began`)
	}
	if err := step("other-id", "permission_request"); err == nil {
		t.Fatal(`the step returned on another session's "permission_request" event`)
	}
	defaultWaitDeadline = limit
	if err := step("asker-id", "permission_request"); err != nil {
		t.Fatalf("the step did not see the session's own permission_request event: %v", err)
	}
}
