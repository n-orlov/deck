package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// lockedStoreFixture is a database recorded as written by /first/deck, with a
// second client holding its write lock until release runs.
func lockedStoreFixture(t *testing.T, prepare func(other *Store)) (home, path string, release func()) {
	t.Helper()
	home = t.TempDir()
	path = filepath.Join(home, "state.db")
	stubExecutable(t, "/first/deck")
	other, err := OpenPath(home, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Close() })
	if prepare != nil {
		prepare(other)
	}
	lock, err := other.DB().BeginTx(context.Background(), nil) // _txlock=immediate: the write lock
	if err != nil {
		t.Fatal(err)
	}
	released := false
	release = func() {
		if !released {
			released = true
			_ = lock.Rollback()
		}
	}
	t.Cleanup(release)
	stubExecutable(t, "/second/deck")
	return home, path, release
}

// assertWithinBound checks that an operation bounded by bound returned once
// the bound had passed and well before busy_timeout.
func assertWithinBound(t *testing.T, what string, elapsed, bound time.Duration) {
	t.Helper()
	if elapsed < bound {
		t.Fatalf("%s returned after %s, before its context's %s deadline", what, elapsed, bound)
	}
	if limit := bound + time.Second; elapsed > limit {
		t.Fatalf("%s took %s behind the held lock, want it cut off near its %s deadline (< %s), not at busy_timeout", what, elapsed, bound, limit)
	}
}

// SPEC §3.4 (R434): a store opened under a context (OpenContext, the scoped
// pass of a `-ctl wait --timeout`) stops waiting for a held write lock when
// the context's deadline passes: its best-effort writer-binary record gives up
// at the deadline instead of at busy_timeout, writes nothing after it, and
// leaves busy_timeout as it found it.
func TestOpenContextGivesUpOnAHeldWriteLockAtItsDeadline(t *testing.T) {
	home, path, release := lockedStoreFixture(t, nil)
	const bound = 300 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), bound)
	defer cancel()
	started := time.Now()
	s, err := OpenPathContext(ctx, home, path)
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("bounded open behind a held lock: %v, want the open with its writer-binary record abandoned", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	assertWithinBound(t, "the bounded open", elapsed, bound)
	release()
	time.Sleep(50 * time.Millisecond)
	if got, err := s.WriterBinary(); err != nil || got != "/first/deck" {
		t.Fatalf("writer_binary = %q, %v after the bounded open expired, want /first/deck untouched", got, err)
	}
	var timeout int
	if err := s.DB().QueryRow(`PRAGMA busy_timeout`).Scan(&timeout); err != nil || timeout != busyTimeoutMillis {
		t.Fatalf("busy_timeout after the bounded open = %d, %v; want %d", timeout, err, busyTimeoutMillis)
	}
}

// SPEC §3.4: a bounded open whose deadline has already passed runs no
// statement, so it neither waits for the lock nor writes anything.
func TestOpenContextPastItsDeadlineWritesNothing(t *testing.T) {
	home, path, release := lockedStoreFixture(t, nil)
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Millisecond))
	defer cancel()
	started := time.Now()
	s, err := OpenPathContext(ctx, home, path)
	if err == nil {
		_ = s.Close()
		t.Fatal("open past its deadline succeeded, want a deadline failure")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("open past its deadline = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(started); elapsed > 200*time.Millisecond {
		t.Fatalf("open past its deadline took %s: it waited for the held lock", elapsed)
	}
	release()
	stubExecutable(t, "/first/deck")
	check, err := OpenPath(home, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = check.Close() }()
	if got, _ := check.WriterBinary(); got != "/first/deck" {
		t.Fatalf("writer_binary = %q, want /first/deck: the expired open wrote", got)
	}
}

// SPEC §3.4: a migration the bounded open has to run waits for the write lock
// only until the deadline, and fails then, leaving the schema version as it was.
func TestOpenContextMigrationGivesUpOnAHeldWriteLockAtItsDeadline(t *testing.T) {
	home, path, release := lockedStoreFixture(t, func(other *Store) {
		if _, err := other.DB().Exec(`UPDATE meta SET version = ? WHERE key = 'schema_version'`, SchemaVersion-1); err != nil {
			t.Fatal(err)
		}
	})
	const bound = 300 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), bound)
	defer cancel()
	started := time.Now()
	s, err := OpenPathContext(ctx, home, path)
	elapsed := time.Since(started)
	if err == nil {
		_ = s.Close()
		t.Fatal("bounded open needing a migration behind a held lock succeeded")
	}
	if !strings.Contains(err.Error(), "begin state database migration") {
		t.Fatalf("bounded open = %v, want a begin state database migration failure", err)
	}
	assertWithinBound(t, "the bounded migration", elapsed, bound)
	release()
	var version int
	other, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	if err := other.QueryRow(`SELECT version FROM meta WHERE key = 'schema_version'`).Scan(&version); err != nil || version != SchemaVersion-1 {
		t.Fatalf("schema_version = %d, %v after the expired migration, want %d", version, err, SchemaVersion-1)
	}
}
