package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/audit"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/tmux"
)

// silentComposer is a Codex pane whose composer takes keys and never shows
// them: every read is the empty prompt.
type silentComposer struct {
	screen string
	mu     sync.Mutex
	sent   []string
}

func (p *silentComposer) Screen(context.Context, string) (string, error) { return p.screen, nil }

func (p *silentComposer) SendPlan(_ context.Context, _ string, plan []string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent = append(p.sent, plan...)
	return nil
}

func (p *silentComposer) keys() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return strings.Join(p.sent, "|")
}

// TestTUIReconcileDoesNotWaitForARenamesComposer is R538 over the pass the TUI
// runs: with a launch name and a due name both typed and neither shown by its
// composer, the pass still writes the next row's status and returns, and the
// waits go on beside it.
func TestTUIReconcileDoesNotWaitForARenamesComposer(t *testing.T) {
	ctx := context.Background()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	settings, paths := hookCapSettings(t)
	settings.StaleAfter, settings.EventRetentionDays = time.Hour, 30
	db, err := store.Open(paths)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	socket := "priv-typing-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() })

	now := settings.Clock.Now().UnixMilli()
	row := func(order int64, id, kind, status, source string) store.Session {
		t.Helper()
		session, err := db.CreateSession(ctx, store.CreateSessionInput{
			ID: id, Name: "name " + id, CWD: t.TempDir(), Agent: kind, CapturedPath: "/bin",
			Status: status, StatusSource: source, StatusAt: now, CreatedAt: order, NameSource: "user",
		})
		if err != nil {
			t.Fatal(err)
		}
		return session
	}
	// The pass takes the rows in this order: the two that type, then one whose
	// pane is gone.
	launching := row(1, "launching", "codex", "starting", "tmux")
	due := row(2, "due", "codex", "idle", "hook")
	row(3, "gone", "shell", "running", "tmux")
	if err := db.SetPushDue(ctx, due.ID, due.RenameRevision, "due name", ""); err != nil {
		t.Fatal(err)
	}
	for _, live := range []store.Session{launching, due} {
		if out, err := exec.Command("tmux", "-L", socket, "new-session", "-d", "-s", "deck_"+live.Slug, "sleep", "600").CombinedOutput(); err != nil {
			t.Fatalf("new-session: %v: %s", err, out)
		}
	}

	screen, err := os.ReadFile(filepath.Join("..", "..", "internal", "agent", "testdata", "probes", "codex", "idle.txt"))
	if err != nil {
		t.Fatal(err)
	}
	// The placeholder is faint in a pane captured with its styles.
	pane := &silentComposer{screen: strings.Replace(string(screen), "› Ask Codex to do anything", "\x1b[1m›\x1b[0m \x1b[2mAsk Codex to do anything\x1b[0m", 1)}
	waiting, release := make(chan struct{}, 2), make(chan struct{})
	registry := agent.NewRegistry()
	registry.Register(agent.NewShell())
	registry.Register(agent.NewCodex())
	logger, err := audit.New(paths, settings.Clock)
	if err != nil {
		t.Fatal(err)
	}
	reconcile := newTUIReconcile(db, service.Service{
		Store: db, TMux: tmux.Client{Socket: socket}, Audit: logger, Clock: settings.Clock,
		IDs: config.NewIDGenerator(""), Agents: registry, NamePane: pane,
		// The short pause is a wait for the composer; each holds there.
		Pause: func(_ context.Context, d time.Duration) error {
			if d < 100*time.Millisecond {
				select {
				case waiting <- struct{}{}:
				default:
				}
				<-release
			}
			return nil
		},
	}, settings)

	// free reports that no attempt holds the row's pane.
	free := func(id string) bool {
		t.Helper()
		at := settings.Clock.Now()
		locked, err := db.LockPane(ctx, id, "test", at.UnixMilli(), at.Add(time.Second).UnixMilli())
		if err != nil {
			t.Fatal(err)
		}
		if locked {
			if err := db.UnlockPane(ctx, id, "test"); err != nil {
				t.Fatal(err)
			}
		}
		return locked
	}
	passed := make(chan error, 1)
	t.Cleanup(func() {
		close(release)
		for deadline := time.Now().Add(time.Minute); !free(launching.ID) || !free(due.ID); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Error("an attempt never ended")
				return
			}
		}
	})
	go func() { passed <- reconcile(ctx) }()
	select {
	case err := <-passed:
		if err != nil {
			t.Fatalf("reconcile: %v", err)
		}
	case <-time.After(time.Minute):
		t.Fatalf("the pass did not return while the composers showed nothing; keys %q", pane.keys())
	}
	if got, err := db.GetSession(ctx, "gone"); err != nil || got.Status != "stopped" {
		t.Fatalf("the other row after the pass: status %q, %v, want stopped", got.Status, err)
	}
	for range 2 {
		select {
		case <-waiting:
		case <-time.After(time.Minute):
			t.Fatalf("an attempt never reached its wait for the composer; keys %q", pane.keys())
		}
	}
	for _, id := range []string{launching.ID, due.ID} {
		if free(id) {
			t.Errorf("row %s has no attempt waiting; keys %q", id, pane.keys())
		}
	}
	keys := pane.keys()
	for _, want := range []string{"/rename name launching", "/rename due name"} {
		if !strings.Contains(keys, want) {
			t.Errorf("keys %q lack %q", keys, want)
		}
	}
	if strings.Contains(keys, "Enter") {
		t.Errorf("Enter followed a command the composer never showed: %q", keys)
	}
}
