package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"

	sqlite "modernc.org/sqlite"
)

// busyBoundMargin is how far past the context's deadline a bounded
// transaction's SQLite busy wait may run. SQLite counts in whole milliseconds
// and does not look at the context while it waits, so the wait is set to the
// time left plus this margin: it can never end before the deadline (the caller
// then reads a lock that ran out the bound, not a failure of its own), and
// overshoots it by no more than this.
const busyBoundMargin = 20 * time.Millisecond

// beginWithin starts a write transaction whose wait for SQLite's write lock
// ends with ctx's deadline. The connection's busy_timeout (busyTimeoutMillis)
// does not watch the context, and neither does SQLite's interrupt, which the
// driver raises on cancellation but SQLite only checks between steps, never
// inside a lock wait. So a caller bounded tighter than busy_timeout, such as
// the hook's liveness pass (R416) or a `-ctl wait --timeout` (SPEC §3.4),
// would otherwise wait out the full busy_timeout behind another writer and
// overrun its bound. The shortened wait is set on the pool's one connection,
// held exclusively until the returned done runs, which restores busy_timeout
// and releases the connection; the caller runs done after the transaction has
// committed or rolled back. A context with no deadline, or one at least
// busy_timeout away, takes the ordinary path. Every write transaction the
// store begins goes through here.
func (s *Store) beginWithin(ctx context.Context) (*sql.Tx, func(), error) {
	conn, deadline, done, err := s.boundedConn(ctx)
	if err != nil {
		return nil, nil, err
	}
	if conn == nil {
		tx, err := s.db.BeginTx(ctx, nil)
		return tx, func() {}, err
	}
	var tx *sql.Tx
	err = untilDeadline(ctx, conn, deadline, func() (err error) {
		tx, err = conn.BeginTx(ctx, nil)
		return err
	})
	if err != nil {
		done()
		return nil, nil, err
	}
	return tx, done, nil
}

// execWithin runs one statement outside a transaction, its wait for SQLite's
// write lock ending with ctx's deadline exactly as beginWithin's does. Every
// plain write the store makes goes through here.
func (s *Store) execWithin(ctx context.Context, query string, args ...any) (sql.Result, error) {
	var result sql.Result
	err := s.runWithin(ctx, func(q dbConn) (err error) {
		result, err = q.ExecContext(ctx, query, args...)
		return err
	})
	return result, err
}

// dbConn is what runWithin hands its operation: the pool, or the one
// connection held for a bounded lock wait.
type dbConn interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// runWithin runs op, its waits for another client's lock ending with ctx's
// deadline exactly as beginWithin's does: on the pool's one connection, held
// with a shortened busy_timeout, when ctx's deadline is nearer than
// busy_timeout, and on the pool otherwise.
func (s *Store) runWithin(ctx context.Context, op func(dbConn) error) error {
	conn, deadline, done, err := s.boundedConn(ctx)
	if err != nil {
		return err
	}
	if conn == nil {
		return op(s.db)
	}
	defer done()
	return untilDeadline(ctx, conn, deadline, func() error { return op(conn) })
}

// boundedConn is the pool's connection, held for a lock wait bounded by ctx's
// deadline, and the done that restores busy_timeout and releases it. conn is
// nil when ctx has no deadline tighter than busy_timeout: the caller then
// takes the ordinary path.
func (s *Store) boundedConn(ctx context.Context) (conn *sql.Conn, deadline time.Time, done func(), err error) {
	deadline, bounded := ctx.Deadline()
	remaining := time.Until(deadline)
	if bounded && remaining <= 0 {
		// The deadline has passed even if ctx's timer has not fired yet: no
		// statement starts, and none waits out busy_timeout on the pool.
		return nil, deadline, nil, context.DeadlineExceeded
	}
	if !bounded || remaining+busyBoundMargin >= busyTimeoutMillis*time.Millisecond {
		return nil, deadline, nil, nil
	}
	conn, err = s.db.Conn(ctx)
	if err != nil {
		return nil, deadline, nil, err
	}
	done = func() {
		_, _ = conn.ExecContext(context.Background(), "PRAGMA busy_timeout="+strconv.Itoa(busyTimeoutMillis))
		_ = conn.Close()
	}
	return conn, deadline, done, nil
}

// untilDeadline runs op on conn, waiting for the write lock until deadline.
// SQLite's busy wait can end a few milliseconds before the timeout it was
// given, so a busy answer that arrives before the deadline is retried with
// what is left, and the caller never reads a lock that ran out the bound
// before the bound has passed.
func untilDeadline(ctx context.Context, conn *sql.Conn, deadline time.Time, op func() error) error {
	for {
		wait := (time.Until(deadline) + busyBoundMargin).Milliseconds() + 1
		if _, err := conn.ExecContext(ctx, "PRAGMA busy_timeout="+strconv.FormatInt(wait, 10)); err != nil {
			return fmt.Errorf("bound busy wait: %w", err)
		}
		err := op()
		if err == nil || !isBusy(err) || !time.Now().Before(deadline) {
			return err
		}
	}
}

// isBusy reports whether err is SQLite's "database is locked" answer, in any
// of its extended codes.
func isBusy(err error) bool {
	var sqliteErr *sqlite.Error
	return errors.As(err, &sqliteErr) && sqliteErr.Code()&0xff == sqlite3Busy
}

// IsBusy is isBusy for callers outside the store: a write bounded to a
// deadline (beginWithin) answers busy when the lock outlasts that deadline.
func IsBusy(err error) bool { return isBusy(err) }

// sqlite3Busy is SQLITE_BUSY, the primary result code of a lock wait that ran
// out busy_timeout.
const sqlite3Busy = 5
