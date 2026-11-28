package features

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"

	"github.com/n-orlov/deck/internal/store"
)

// registerCtlWaitSteps drives `deck -ctl wait` with no TUI: sessions are seeded
// through the store, a live pane stands in for the agent's process, and what
// the agent's hook (or its death) would change happens while the wait runs.
func registerCtlWaitSteps(sc *godog.ScenarioContext) {
	sc.Step(`^the session "([^"]+)" has a live tmux pane$`, ctlSessionHasLivePane)
	sc.Step(`^I run deck with the arguments "([^"]*)" and a pipe on stdin while the session "([^"]+)" is set to "([^"]+)" by its hook after (\d+) ms$`, ctlRunWhileHook)
	sc.Step(`^I run deck with the arguments "([^"]*)" and a pipe on stdin while the tmux pane of session "([^"]+)" is killed after (\d+) ms$`, ctlRunWhilePaneKilled)
	sc.Step(`^the state database session "([^"]+)" has status "([^"]+)"$`, ctlSessionHasStatus)
	sc.Step(`^the deck stdout JSON object has "([^"]+)" equal to "([^"]*)"$`, ctlStdoutObjectField)
	sc.Step(`^the state database event count is recorded$`, ctlRecordEventCount)
	sc.Step(`^the state database event count is unchanged$`, ctlEventCountUnchanged)
	sc.Step(`^the state database holds no event whose kind starts with "([^"]+)"$`, ctlNoEventKindPrefix)
}

func ctlOpenStore(h *ScenarioHarness) (*store.Store, error) {
	return store.OpenPath(h.Home, filepath.Join(h.Home, "state.db"))
}

// ctlSeededSession reads session name's identity and status from the state
// database for an observer. It never opens the database through the store:
// that would create the file and run the schema migration, and an observer
// that does so while the launched deck is creating its own state database races
// deck's schema initialization. The database is opened read-only and is not
// read at all until its schema is complete; before that the session simply does
// not exist yet. Only ID, Name, Slug and Status of the returned session are set.
func ctlSeededSession(ctx context.Context, h *ScenarioHarness, name string) (store.Session, error) {
	path := filepath.Join(h.Home, "state.db")
	if _, err := os.Stat(path); err != nil {
		return store.Session{}, fmt.Errorf("the state database does not exist yet: %w", err)
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(2000)")
	if err != nil {
		return store.Session{}, err
	}
	defer func() { _ = db.Close() }()
	var version int
	if err := db.QueryRowContext(ctx, `SELECT version FROM meta WHERE key = 'schema_version'`).Scan(&version); err != nil {
		return store.Session{}, fmt.Errorf("the state database schema is not initialised yet: %w", err)
	}
	if version != store.SchemaVersion {
		return store.Session{}, fmt.Errorf("the state database schema is at version %d, not %d yet", version, store.SchemaVersion)
	}
	var s store.Session
	err = db.QueryRowContext(ctx, `SELECT id, name, slug, status FROM sessions WHERE name = ? AND deleted_at = 0`, name).Scan(&s.ID, &s.Name, &s.Slug, &s.Status)
	if errors.Is(err, sql.ErrNoRows) {
		return store.Session{}, fmt.Errorf("the state database holds no session %q", name)
	}
	return s, err
}

func ctlSessionHasLivePane(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	s, err := ctlSeededSession(ctx, h, name)
	if err != nil {
		return err
	}
	out, err := exec.CommandContext(ctx, "tmux", "-L", h.Socket, "-f", "/dev/null", "new-session", "-d", "-s", "deck_"+s.Slug, "sleep 120").CombinedOutput()
	if err != nil {
		return fmt.Errorf("start the pane of session %q: %w: %s", name, err, out)
	}
	return nil
}

// ctlRunWhile runs deck while change happens once after delayMS, and reports a
// failure of change after the run has finished.
func ctlRunWhile(ctx context.Context, args string, delayMS int, change func() error) error {
	done := make(chan error, 1)
	go func() {
		time.Sleep(time.Duration(delayMS) * time.Millisecond)
		done <- change()
	}()
	runErr := ctlRunDeck(ctx, args, false)
	changeErr := <-done
	if runErr != nil {
		return runErr
	}
	return changeErr
}

func ctlRunWhileHook(ctx context.Context, args, name, status string, delayMS int) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	s, err := ctlSeededSession(ctx, h, name)
	if err != nil {
		return err
	}
	return ctlRunWhile(ctx, args, delayMS, func() error {
		db, err := ctlOpenStore(h)
		if err != nil {
			return err
		}
		defer func() { _ = db.Close() }()
		return db.UpdateSessionStatus(ctx, store.StatusUpdateInput{
			SessionID: s.ID, Status: status, Reason: "the agent's hook said so", Source: "hook",
			At: time.Now().UnixMilli(), EventKind: "hook." + status,
		})
	})
}

func ctlRunWhilePaneKilled(ctx context.Context, args, name string, delayMS int) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	s, err := ctlSeededSession(ctx, h, name)
	if err != nil {
		return err
	}
	return ctlRunWhile(ctx, args, delayMS, func() error {
		out, err := exec.Command("tmux", "-L", h.Socket, "kill-session", "-t", "deck_"+s.Slug).CombinedOutput()
		if err != nil {
			return fmt.Errorf("kill the pane of session %q: %w: %s", name, err, out)
		}
		return nil
	})
}

func ctlSessionHasStatus(ctx context.Context, name, want string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	s, err := ctlSeededSession(ctx, h, name)
	if err != nil {
		return err
	}
	if s.Status != want {
		return fmt.Errorf("session %q has status %q, want %q", name, s.Status, want)
	}
	return nil
}

func ctlEventCount(h *ScenarioHarness) (int, error) {
	db, err := ctlOpenStore(h)
	if err != nil {
		return 0, err
	}
	defer func() { _ = db.Close() }()
	var n int
	err = db.DB().QueryRow(`SELECT count(*) FROM events`).Scan(&n)
	return n, err
}

// ctlEventCounts remembers, per scenario, the count the record step took.
var (
	ctlEventCounts   = map[*ScenarioHarness]int{}
	ctlEventCountsMu sync.Mutex
)

func ctlRecordEventCount(ctx context.Context) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	n, err := ctlEventCount(h)
	if err != nil {
		return err
	}
	ctlEventCountsMu.Lock()
	ctlEventCounts[h] = n
	ctlEventCountsMu.Unlock()
	return nil
}

func ctlEventCountUnchanged(ctx context.Context) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	ctlEventCountsMu.Lock()
	want, ok := ctlEventCounts[h]
	ctlEventCountsMu.Unlock()
	if !ok {
		return fmt.Errorf("no event count was recorded in this scenario")
	}
	got, err := ctlEventCount(h)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("the events table holds %d rows, want the %d recorded before", got, want)
	}
	return nil
}

func ctlNoEventKindPrefix(ctx context.Context, prefix string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := ctlOpenStore(h)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	var n int
	if err := db.DB().QueryRow(`SELECT count(*) FROM events WHERE kind LIKE ?`, strings.ReplaceAll(prefix, "%", "")+"%").Scan(&n); err != nil {
		return err
	}
	if n != 0 {
		return fmt.Errorf("the events table holds %d rows whose kind starts with %q, want none", n, prefix)
	}
	return nil
}

func ctlStdoutObjectField(ctx context.Context, key, want string) error {
	objects, err := ctlStdoutObjects(ctx)
	if err != nil {
		return err
	}
	if len(objects) != 1 {
		return fmt.Errorf("deck stdout holds %d JSON objects, want 1", len(objects))
	}
	if got, ok := objects[0][key].(string); !ok || got != want {
		return fmt.Errorf("deck stdout JSON %q = %v, want %q", key, objects[0][key], want)
	}
	return nil
}
