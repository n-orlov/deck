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

// TestFakeClaudeResumeWaitsForBothHookEvents (#244) pins the sync point of the
// `fake Claude session "S" resumes in-session into a new conversation` step:
// it returns only once the SessionEnd and SessionStart events of that resume
// are stored. The conversation id's own change event lands between the two, so
// a wait for any two new events returned before SessionStart's status write.
//
// The pane is a plain `cat`, so no hook ever fires; the events are written for
// the session while the step waits.
func TestFakeClaudeResumeWaitsForBothHookEvents(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not on PATH")
	}
	home := t.TempDir()
	socket := fmt.Sprintf("deck_test_resume_events_%d", os.Getpid())
	h := &ScenarioHarness{Home: home, Socket: socket}
	ctx := context.WithValue(context.Background(), scenarioHarnessKey{}, h)
	defer func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() }()

	db, err := store.OpenPath(home, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.CreateSession(ctx, store.CreateSessionInput{
		ID: "resumer-id", Name: "resumer", CWD: home, Agent: "claude", CapturedPath: "/bin",
		Status: "idle", StatusSource: "hook", StatusAt: 10, CreatedAt: 1, ConversationID: "conv-resumer",
	}); err != nil {
		t.Fatal(err)
	}
	slug, err := sessionSlugByName(h, "resumer")
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("tmux", "-L", socket, "new-session", "-d", "-s", "deck_"+slug, "cat >/dev/null").CombinedOutput(); err != nil {
		t.Fatalf("start pane: %v: %s", err, out)
	}

	writeEventsSoon := func(kinds ...string) {
		go func() {
			time.Sleep(300 * time.Millisecond)
			for _, kind := range kinds {
				if _, err := db.DB().Exec(`INSERT INTO events (session_id, at, kind, reason, payload) VALUES (?, ?, ?, '', '')`, "resumer-id", 50, kind); err != nil {
					t.Error(err)
				}
			}
		}()
	}

	// The wait that must fail gets a short limit of its own: long enough for
	// the events to land inside it, far below the shared one.
	limit := defaultWaitDeadline
	defaultWaitDeadline = 2 * time.Second
	defer func() { defaultWaitDeadline = limit }()
	writeEventsSoon("session_end", "set_conversation_id")
	if err := fakeClaudeResumesInSession(ctx, "resumer"); err == nil {
		t.Fatal("the resume step returned although no session_start event was stored")
	}

	defaultWaitDeadline = limit
	writeEventsSoon("session_end", "set_conversation_id", "session_start")
	if err := fakeClaudeResumesInSession(ctx, "resumer"); err != nil {
		t.Fatalf("the resume step did not see the resume's hook events: %v", err)
	}
}
