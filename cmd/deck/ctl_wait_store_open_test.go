package main

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
	_ "modernc.org/sqlite"
)

// elsewhereWriter is the writer binary the contending client records, so the
// wait's store open has a writer-binary row to rewrite (store.recordWriterBinary).
const elsewhereWriter = "/elsewhere/bin/deck"

// lockStoreAsWaitOpens makes the wait's scoped pass open its store while
// another client holds the state database's write lock for hold: just before
// the first open, that client records elsewhereWriter as the writer binary and
// begins an immediate transaction. The open is the real one.
func lockStoreAsWaitOpens(t *testing.T, hold time.Duration) <-chan heldStoreLock {
	t.Helper()
	result := make(chan heldStoreLock, 1)
	open := ctlWaitOpenService
	t.Cleanup(func() { ctlWaitOpenService = open })
	first := true
	ctlWaitOpenService = func(ctx context.Context, settings config.Settings, registry *agent.Registry) (*store.Store, service.Service, error) {
		if first {
			first = false
			if err := takeStoreLock(settings.Paths, hold, result); err != nil {
				result <- heldStoreLock{err: err}
			}
		}
		return open(ctx, settings, registry)
	}
	return result
}

// takeStoreLock records elsewhereWriter and returns once another client holds
// the write lock; a goroutine releases it after hold and reports when.
func takeStoreLock(paths config.Paths, hold time.Duration, result chan<- heldStoreLock) error {
	other, err := store.Open(paths)
	if err != nil {
		return err
	}
	if err := other.SetWriterBinary(elsewhereWriter); err != nil {
		_ = other.Close()
		return err
	}
	lock, err := other.DB().BeginTx(context.Background(), nil) // _txlock=immediate: the write lock
	if err != nil {
		_ = other.Close()
		return err
	}
	go func() {
		time.Sleep(hold)
		_ = lock.Rollback()
		_ = other.Close()
		result <- heldStoreLock{releasedAt: time.Now()}
	}()
	return nil
}

// storedWriterBinary reads the writer-binary row without opening a Store (an
// open records its own binary there).
func storedWriterBinary(t *testing.T) string {
	t.Helper()
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, "default")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+settings.Paths.StateDB+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var path sql.NullString
	err = db.QueryRow(`SELECT CAST(version AS TEXT) FROM meta WHERE key = 'writer_binary'`).Scan(&path)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	return path.String
}

// assertOpenWroteNothingLate checks that the expired open left the contending
// client's writer-binary row as it was, even once the lock was free.
func assertOpenWroteNothingLate(t *testing.T) {
	t.Helper()
	if got := storedWriterBinary(t); got != elsewhereWriter {
		t.Fatalf("writer_binary = %q after the wait expired, want %q: the expired store open wrote after its deadline", got, elsewhereWriter)
	}
}

// R434, SPEC §3.4: new --wait's --timeout covers the scoped pass's store open.
// The open meets a write lock another client holds for 4 s; the 2 s deadline
// ends the wait with exit 5 and outcome timeout while that lock is still held,
// and the open's writer-binary write is abandoned, not made after expiry.
func TestCtlNewWaitDeadlineStopsAContendedStoreOpen(t *testing.T) {
	var held <-chan heldStoreLock
	var deadline time.Time
	code, stdout, stderr, finished := runCtlNewFakeClaudeAfter(t, func() {
		held = lockStoreAsWaitOpens(t, 4*time.Second)
		deadline = time.Now().Add(2 * time.Second)
	}, "--wait", "--timeout=2s", "--json")
	assertEndedWhileLockHeld(t, held, deadline, finished, code, stdout, stderr)
	assertOpenWroteNothingLate(t)
}

// SPEC §3.4: the verb `wait` gives its --timeout the same reach over its
// scoped pass's store open, in its JSON and its human output.
func TestCtlWaitDeadlineStopsAContendedStoreOpen(t *testing.T) {
	for _, asJSON := range []bool{true, false} {
		name := "human"
		if asJSON {
			name = "json"
		}
		t.Run(name, func(t *testing.T) {
			env, slug := seedCtlWaitSession(t, "busy", "claude", "running")
			liveCtlPane(t, slug)
			held := lockStoreAsWaitOpens(t, 3*time.Second)
			args := []string{"-ctl", "wait", "busy", "--timeout=1s"}
			if asJSON {
				args = append(args, "--json")
			}
			deadline := time.Now().Add(time.Second)
			code, stdout, stderr := runWithEnv(t, env, args...)
			finished := time.Now()
			if !asJSON {
				if stdout != "busy: running\n" {
					t.Fatalf("stdout %q: want the `<name>: <status>` line", stdout)
				}
				stdout = `{"outcome":"timeout"}` // the outcome the exit code and stderr carry
			}
			assertEndedWhileLockHeld(t, held, deadline, finished, code, stdout, stderr)
			assertOpenWroteNothingLate(t)
		})
	}
}

// SPEC §3.4: send --wait waits for idle with the same scoped pass, so its
// --timeout ends a wait whose store open meets a held lock with exit 5, and
// nothing is typed.
func TestCtlSendWaitDeadlineStopsAContendedStoreOpen(t *testing.T) {
	env, slug := seedCtlWaitSession(t, "busy", "claude", "running")
	liveCtlPane(t, slug)
	held := lockStoreAsWaitOpens(t, 3*time.Second)
	deadline := time.Now().Add(time.Second)
	code, stdout, stderr := runWithEnv(t, env, "-ctl", "send", "busy", "--wait", "--timeout=1s", "--", "hello")
	finished := time.Now()
	lock := <-held
	if lock.err != nil {
		t.Fatalf("the contending client: %v", lock.err)
	}
	if code != 5 || stdout != "" || !strings.Contains(stderr, "nothing was sent") {
		t.Fatalf("exit=%d stdout=%q stderr=%q, want exit 5 and nothing sent", code, stdout, stderr)
	}
	if finished.Before(deadline) || !finished.Before(lock.releasedAt) {
		t.Fatalf("send ended at %s, deadline %s, lock released %s: want after the deadline and while the lock was held",
			finished.Format(time.StampMilli), deadline.Format(time.StampMilli), lock.releasedAt.Format(time.StampMilli))
	}
	assertOpenWroteNothingLate(t)
}

// SPEC §3.4: a wait with no --timeout keeps the ordinary open: it waits for
// the held lock, records its own binary once the lock is free, and the wait
// then ends as it always did (a live shell: idle, exit 0).
func TestCtlWaitWithoutTimeoutWaitsOutAContendedStoreOpen(t *testing.T) {
	env, slug := seedCtlWaitSession(t, "sh", "shell", "starting")
	liveCtlPane(t, slug)
	held := lockStoreAsWaitOpens(t, 700*time.Millisecond)
	code, stdout, stderr := runWithEnv(t, env, "-ctl", "wait", "sh")
	finished := time.Now()
	lock := <-held
	if lock.err != nil {
		t.Fatalf("the contending client: %v", lock.err)
	}
	if code != 0 || stdout != "sh: idle (status running)\n" || stderr != "" {
		t.Fatalf("exit=%d stdout=%q stderr=%q, want 0 and `sh: idle (status running)`", code, stdout, stderr)
	}
	if finished.Before(lock.releasedAt) {
		t.Fatalf("the untimed wait ended %s before the lock was released", lock.releasedAt.Sub(finished))
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if abs, err := filepath.Abs(exe); err == nil {
		exe = abs
	}
	if got := storedWriterBinary(t); got != exe {
		t.Fatalf("writer_binary = %q, want %q: the untimed open records its binary once the lock is free", got, exe)
	}
}
