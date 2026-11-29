package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/audit"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/tmux"
)

// slowTranscriptClaude is Claude whose transcript read takes `hold`, unless
// the wait stops it first (TranscriptInput.Done); it reports the reply the
// transcript would hold when it finishes.
type slowTranscriptClaude struct {
	agent.Claude
	hold    time.Duration
	started chan struct{}
	stopped chan struct{}
	reply   string
	err     error
}

func (c slowTranscriptClaude) LastAssistantMessage(in agent.TranscriptInput) (string, error) {
	close(c.started)
	select {
	case <-time.After(c.hold):
		return c.reply, c.err
	case <-in.Done:
		close(c.stopped)
		return "", agent.ErrTranscriptReadStopped
	}
}

// transcriptWaiter is a first-turn wait over a hookless idle claude row whose
// pane is settled, so that finding the reply in the transcript is the only
// thing between it and idle; the transcript read is `reader`.
func transcriptWaiter(t *testing.T, reader slowTranscriptClaude, timeout time.Duration) (*ctlWaiter, store.Session) {
	t.Helper()
	home := t.TempDir()
	screen := filepath.Join(home, "screen.txt")
	body, err := os.ReadFile(filepath.Join("..", "..", "internal", "agent", "testdata", "probes", "claude", "idle-altscreen.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(screen, body, 0o600); err != nil { //nolint:gosec // G703: a fixture written under t.TempDir
		t.Fatal(err)
	}
	clock, err := config.NewClock("2025-01-02T03:04:05Z", "")
	if err != nil {
		t.Fatal(err)
	}
	paths := config.Paths{Home: home, LogDir: filepath.Join(home, "log"), StateDB: filepath.Join(home, "state.db")}
	db, err := store.Open(paths)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	logger, err := audit.New(paths, clock)
	if err != nil {
		t.Fatal(err)
	}
	now := clock.Now().UnixMilli()
	row, err := db.CreateSession(context.Background(), store.CreateSessionInput{
		ID: "00000000-0000-4000-8000-000000000702", Name: "slow-read", CWD: "/work/proj", Agent: "claude", CapturedPath: "/bin",
		Status: "idle", StatusSource: "probe", StatusAt: now, CreatedAt: now,
		ConversationID: "7b0d5f10-6a38-4d52-8d6e-0a1d1d5b3c09",
	})
	if err != nil {
		t.Fatal(err)
	}
	registry := agent.NewRegistry()
	registry.Register(reader)
	script := replyTurnFakeTMux(t, home, row.Slug, screen)
	w := &ctlWaiter{ownTurn: true, deadline: time.Now().Add(timeout), watch: &service.SessionWatch{
		Service: service.Service{
			Store: db, TMux: tmux.Client{Binary: script, Socket: "slow-read"}, Audit: logger, Clock: clock, Agents: registry,
			ConfigEnv: map[string]string{"CLAUDE_CONFIG_DIR": filepath.Join(home, "claude-config")},
		},
		SessionID: row.ID, StaleAfter: 45 * time.Second, CaptureMinInterval: time.Millisecond,
	}}
	w.settings.Reconcile = 10 * time.Millisecond
	return w, row
}

// R434, §3.4: the first-turn wait's deadline covers the transcript inspection
// that infers completion. An inspection still in flight at expiry ends the wait
// with outcome timeout promptly, is told to stop, and the reply it would have
// found a moment later is not accepted: not as the turn's end, and not as a
// late `idle`. Whether the late read would have found the reply, found no
// transcript, or failed, the wait still ends in timeout.
func TestNewWaitDeadlineCoversATranscriptReadInFlight(t *testing.T) {
	cases := []struct {
		name  string
		reply string
		err   error
	}{
		{"the late read finds the reply", "the reply", nil},
		{"the late read finds no transcript", "", agent.ErrNoTranscript},
		{"the late read fails", "", os.ErrPermission},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reader := slowTranscriptClaude{
				hold: 5 * time.Second, started: make(chan struct{}), stopped: make(chan struct{}),
				reply: tc.reply, err: tc.err,
			}
			w, row := transcriptWaiter(t, reader, 400*time.Millisecond)
			started := time.Now()
			got, outcome, err := w.untilTurnEnds(row)
			elapsed := time.Since(started)
			if err != nil || outcome != "timeout" {
				t.Fatalf("outcome %q, err %v, row status %q; want timeout", outcome, err, got.Status)
			}
			select {
			case <-reader.started:
			default:
				t.Fatal("the transcript was never inspected: the test does not exercise a read in flight")
			}
			if elapsed > 2*time.Second {
				t.Errorf("the wait took %s, want it to end shortly after the 400ms deadline, not when the read ends", elapsed)
			}
			select {
			case <-reader.stopped:
			case <-time.After(time.Second):
				t.Error("the expired transcript read was not told to stop")
			}
			if w.replyRead {
				t.Error("the wait accepted a reply read after its deadline")
			}
		})
	}
}

// R434: a transcript read that finishes inside the deadline still ends the
// wait as before (the reply, then a settled probe), and an untimed wait is
// not bounded at all.
func TestNewWaitTranscriptReadWithinTheDeadlineStillCompletes(t *testing.T) {
	for _, timeout := range []time.Duration{0, 30 * time.Second} {
		reader := slowTranscriptClaude{
			hold: 50 * time.Millisecond, started: make(chan struct{}), stopped: make(chan struct{}), reply: "the reply",
		}
		w, row := transcriptWaiter(t, reader, timeout)
		if timeout == 0 {
			w.deadline = time.Time{}
		}
		_, outcome, err := w.untilTurnEnds(row)
		if err != nil || outcome != "idle" {
			t.Fatalf("timeout %s: outcome %q, err %v, want idle", timeout, outcome, err)
		}
		if !w.replyRead {
			t.Errorf("timeout %s: the reply was not read", timeout)
		}
	}
}
