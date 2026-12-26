package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// R416 (F4): a status write bounded by its context's deadline gives up on a
// held write lock when that deadline passes, not after busy_timeout (5 s), and
// leaves the connection's busy_timeout as it found it.
func TestUpdateSessionStatusGivesUpOnAHeldWriteLockAtItsContextDeadline(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "state.db")
	s, err := OpenPath(home, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	other, err := OpenPath(home, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Close() })
	if _, err := s.CreateSession(context.Background(), CreateSessionInput{
		ID: "row", Name: "row", CWD: home, Agent: "claude", CapturedPath: "/bin",
		Status: "running", StatusSource: "hook", StatusAt: 1000, CreatedAt: 1000,
	}); err != nil {
		t.Fatal(err)
	}
	lock, err := other.DB().BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	released := false
	release := func() {
		if !released {
			released = true
			_ = lock.Rollback()
		}
	}
	defer release()

	update := StatusUpdateInput{SessionID: "row", Status: "stopped", Source: "tmux", At: 2000, EventKind: "tmux.session_gone", Reason: "gone"}
	const bound = 300 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), bound)
	defer cancel()
	started := time.Now()
	err = s.UpdateSessionStatus(ctx, update)
	elapsed := time.Since(started)
	if err == nil || !strings.Contains(err.Error(), "begin session status update") {
		t.Fatalf("update behind a held write lock = %v, want a begin session status update failure", err)
	}
	// Read by the clock: SQLite's busy wait can end the instant the deadline
	// passes, before the context's timer has marked the context done.
	if elapsed < bound {
		t.Fatalf("the update gave up after %s, before its context's %s deadline", elapsed, bound)
	}
	if limit := bound + time.Second; elapsed > limit {
		t.Fatalf("update took %s behind the held lock, want it cut off near its %s deadline (< %s), not at busy_timeout", elapsed, bound, limit)
	}

	release()
	var timeout int
	if err := s.DB().QueryRow(`PRAGMA busy_timeout`).Scan(&timeout); err != nil || timeout != busyTimeoutMillis {
		t.Fatalf("busy_timeout after the bounded update = %d, %v; want %d", timeout, err, busyTimeoutMillis)
	}
	if err := s.UpdateSessionStatus(context.Background(), update); err != nil {
		t.Fatalf("update after the lock was released: %v", err)
	}
}

// SPEC §3.4 (R434): every store write, a plain statement or a transaction,
// stops waiting for a held write lock when its context's deadline passes,
// rather than at busy_timeout, so a `-ctl wait --timeout` that expires during
// a scoped pass's write is not held past its deadline by SQLite. Each case
// leaves busy_timeout as it found it, and the same write succeeds unbounded
// once the lock is gone.
func TestEveryStoreWriteGivesUpOnAHeldWriteLockAtItsContextDeadline(t *testing.T) {
	writes := map[string]func(ctx context.Context, s *Store) error{
		"probe miss (plain update)": func(ctx context.Context, s *Store) error {
			return s.RecordProbeMiss(ctx, "row", 2000)
		},
		"probe sample (plain update)": func(ctx context.Context, s *Store) error {
			return s.RecordProbeSample(ctx, "row", 2000)
		},
		"output stamp (transaction)": func(ctx context.Context, s *Store) error {
			_, _, err := s.RecordOutput(ctx, "row", 2000)
			return err
		},
		"pin (transaction)": func(ctx context.Context, s *Store) error {
			return s.SetSessionsPinned(ctx, []string{"row"}, true, 2000)
		},
		"env value (transaction)": func(ctx context.Context, s *Store) error {
			return s.SetSessionEnvValue(ctx, "row", "KEY", "value", "user", 2000)
		},
	}
	for name, write := range writes {
		t.Run(name, func(t *testing.T) {
			s, other := twoStoresOnOneRow(t)
			lock, err := other.DB().BeginTx(context.Background(), nil)
			if err != nil {
				t.Fatal(err)
			}
			released := false
			release := func() {
				if !released {
					released = true
					_ = lock.Rollback()
				}
			}
			defer release()

			const bound = 300 * time.Millisecond
			ctx, cancel := context.WithTimeout(context.Background(), bound)
			defer cancel()
			started := time.Now()
			err = write(ctx, s)
			elapsed := time.Since(started)
			if err == nil {
				t.Fatal("the write behind a held lock succeeded")
			}
			if limit := bound + time.Second; elapsed > limit {
				t.Fatalf("the write took %s behind the held lock, want it cut off near its %s deadline (< %s), not at busy_timeout", elapsed, bound, limit)
			}

			release()
			var timeout int
			if err := s.DB().QueryRow(`PRAGMA busy_timeout`).Scan(&timeout); err != nil || timeout != busyTimeoutMillis {
				t.Fatalf("busy_timeout after the bounded write = %d, %v; want %d", timeout, err, busyTimeoutMillis)
			}
			if err := write(context.Background(), s); err != nil {
				t.Fatalf("the write after the lock was released: %v", err)
			}
		})
	}
}

// SPEC §3.4: a bounded write that meets no contention completes as before,
// and one whose deadline has already passed fails at once without writing.
func TestBoundedStoreWritesRunUncontendedAndRefuseAnExpiredDeadline(t *testing.T) {
	s, _ := twoStoresOnOneRow(t)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if err := s.RecordProbeMiss(ctx, "row", 2000); err != nil {
		t.Fatalf("an uncontended bounded probe miss: %v", err)
	}
	if err := s.SetSessionsPinned(ctx, []string{"row"}, true, 2000); err != nil {
		t.Fatalf("an uncontended bounded pin: %v", err)
	}
	expired, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Millisecond))
	defer cancelExpired()
	if err := s.RecordProbeMiss(expired, "row", 3000); err == nil {
		t.Fatal("a probe miss under an expired deadline succeeded")
	}
	row, err := s.GetSession(context.Background(), "row")
	if err != nil {
		t.Fatal(err)
	}
	if row.ProbeMissStreak != 1 || row.PinnedAt == 0 {
		t.Fatalf("probe_miss_streak=%d pinned_at=%d, want the one bounded miss and the pin", row.ProbeMissStreak, row.PinnedAt)
	}
}

// twoStoresOnOneRow opens two stores on one database holding the session
// "row": the one under test and another client to contend with it.
func twoStoresOnOneRow(t *testing.T) (s, other *Store) {
	t.Helper()
	home := t.TempDir()
	path := filepath.Join(home, "state.db")
	s, err := OpenPath(home, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	other, err = OpenPath(home, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Close() })
	if _, err := s.CreateSession(context.Background(), CreateSessionInput{
		ID: "row", Name: "row", CWD: home, Agent: "claude", CapturedPath: "/bin",
		Status: "running", StatusSource: "hook", StatusAt: 1000, CreatedAt: 1000,
	}); err != nil {
		t.Fatal(err)
	}
	return s, other
}
