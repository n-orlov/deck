package store

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"
	"unsafe"

	"modernc.org/libc"
	sqlite3 "modernc.org/sqlite/lib"
)

// CloseWithoutCheckpoint closes the store the way a quitting TUI does: the
// last connection closes without SQLite's closing WAL checkpoint
// (SQLITE_DBCONFIG_NO_CKPT_ON_CLOSE).
//
// That checkpoint is the only disk sync a plain Close performs: under
// synchronous=NORMAL it fsyncs state.db-wal before copying frames into
// state.db and fsyncs state.db afterwards. On a stalled disk those fsyncs once
// held a quitting deck for more than five seconds after its screen was
// already restored (SPEC section 6.4). Skipping the checkpoint skips both
// barriers together with the writes they guard, so nothing is written to
// state.db at all and the on-disk state is exactly the one a process exit
// leaves: every committed transaction stays in state.db-wal, which persists
// across closes (persistWAL), and the next connection reads it from there. A
// later checkpoint -- the WAL autocheckpoint in some writer's commit, or the
// last connection of another deck process closing with Close -- copies the
// frames over with both of NORMAL's syncs.
//
// The pool holds one connection, and a background write a quitting TUI still
// has in flight (a launch finishing its status row) holds it. The close waits
// for that statement, for at most closeConnWait, and sets the option on the
// connection once it is free: a close that skipped the option whenever the
// connection was busy ran the checkpointing close exactly when a quit met a
// launch, and its fsyncs held the exit on a stalled disk. When the wait runs
// out, or the driver does not expose the handle the option needs,
// CloseWithoutCheckpoint falls back to Close's checkpointing close rather
// than failing.
func (s *Store) CloseWithoutCheckpoint() error {
	ctx, cancel := context.WithTimeout(context.Background(), closeConnWait)
	defer cancel()
	if conn, err := s.db.Conn(ctx); err == nil {
		_ = conn.Raw(disableCheckpointOnClose)
		_ = conn.Close()
	}
	return s.db.Close()
}

// closeConnWait bounds CloseWithoutCheckpoint's wait for the connection an
// in-flight statement holds.
const closeConnWait = time.Second

// disableCheckpointOnClose sets SQLITE_DBCONFIG_NO_CKPT_ON_CLOSE on one
// modernc.org/sqlite connection; it is the database/sql Conn.Raw callback.
func disableCheckpointOnClose(dc any) error {
	handle, tls, err := driverHandle(dc)
	if err != nil {
		return err
	}
	return setNoCheckpointOnClose(tls, handle)
}

// libcTLSType is the type of the driver's per-connection libc thread state.
var libcTLSType = reflect.TypeOf((*libc.TLS)(nil))

// driverHandle returns the sqlite3 handle and libc thread state of a
// modernc.org/sqlite connection. The driver keeps them in the unexported conn
// fields db and tls and offers no wrapper for the option this file needs, so
// the two fields are located by name and type through reflection; a driver
// whose conn no longer has them is reported as an error, and the connection
// keeps SQLite's default close.
func driverHandle(dc any) (uintptr, *libc.TLS, error) {
	v := reflect.Indirect(reflect.ValueOf(dc))
	if v.Kind() != reflect.Struct {
		return 0, nil, fmt.Errorf("sqlite connection %T is not a struct", dc)
	}
	db, tls := v.FieldByName("db"), v.FieldByName("tls")
	if !db.IsValid() || !tls.IsValid() || db.Kind() != reflect.Uintptr || tls.Type() != libcTLSType {
		return 0, nil, fmt.Errorf("sqlite connection %T has no db/tls handle fields", dc)
	}
	return uintptr(db.Uint()), (*libc.TLS)(unsafe.Pointer(tls.Pointer())), nil //nolint:gosec // G103: the driver's own *libc.TLS, type-checked above
}

// setNoCheckpointOnClose calls sqlite3_db_config(db,
// SQLITE_DBCONFIG_NO_CKPT_ON_CLOSE, 1, NULL). libc.VaList packs each vararg
// into an 8-byte slot, so the two arguments need 16 bytes.
func setNoCheckpointOnClose(tls *libc.TLS, handle uintptr) error {
	const vaSlot = 8
	bp := libc.Xmalloc(tls, 2*vaSlot)
	if bp == 0 {
		return errors.New("sqlite3_db_config: out of memory")
	}
	defer libc.Xfree(tls, bp)
	if rc := sqlite3.Xsqlite3_db_config(tls, handle, sqlite3.SQLITE_DBCONFIG_NO_CKPT_ON_CLOSE, libc.VaList(bp, int32(1), uintptr(0))); rc != sqlite3.SQLITE_OK {
		return fmt.Errorf("sqlite3_db_config(NO_CKPT_ON_CLOSE) returned %d", rc)
	}
	return nil
}
