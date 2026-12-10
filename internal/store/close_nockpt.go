package store

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"reflect"
	"sync/atomic"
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
// has in flight (a launch finishing its status row) holds it. The close
// therefore never sets the option itself: it marks the store as quitting, and
// every pooled connection closes through quitConn, which sets the option on
// its own connection just before closing it once the store is quitting. The
// close waits for an in-flight statement for at most closeConnWait so the
// write can finish before deck exits; when that wait runs out, the store
// closes anyway and the busy connection closes without the checkpoint once its
// statement releases it. A close that skipped the option whenever the
// connection was busy ran the checkpointing close exactly when a quit met a
// launch, and its fsyncs held the exit on a stalled disk. Only a driver that
// does not expose the handle the option needs keeps SQLite's checkpointing
// close.
func (s *Store) CloseWithoutCheckpoint() error {
	s.quitting.Store(true)
	ctx, cancel := context.WithTimeout(context.Background(), closeConnWait)
	defer cancel()
	if conn, err := s.db.Conn(ctx); err == nil {
		_ = conn.Close()
	}
	return s.db.Close()
}

// closeConnWait bounds CloseWithoutCheckpoint's wait for the connection an
// in-flight statement holds.
const closeConnWait = time.Second

// pooledConn is the method set database/sql uses on a modernc.org/sqlite
// connection. quitConn embeds it, so every statement, transaction, session
// reset and validity check reaches the driver's connection unchanged.
type pooledConn interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.ExecerContext
	driver.QueryerContext
	driver.SessionResetter
	driver.Validator
	driver.Pinger
}

// quitConnector opens the store's pooled connections through the driver's own
// connector and wraps each one in a quitConn bound to the store's quitting
// flag.
type quitConnector struct {
	driver.Connector
	quitting *atomic.Bool
}

// Connect opens one driver connection. A connection without the method set
// database/sql needs is handed back unwrapped, with SQLite's default close.
func (c quitConnector) Connect(ctx context.Context) (driver.Conn, error) {
	dc, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	pc, ok := dc.(pooledConn)
	if !ok {
		return dc, nil
	}
	return &quitConn{pooledConn: pc, quitting: c.quitting}, nil
}

// quitConn is a pooled store connection that closes without SQLite's closing
// checkpoint once its store is quitting. database/sql closes a connection
// only while no statement uses it -- at once when it is idle, or when the
// statement that holds it releases it after DB.Close -- so the option is set
// on a connection nothing else is using.
type quitConn struct {
	pooledConn
	quitting *atomic.Bool
}

// Close closes the driver connection, first setting
// SQLITE_DBCONFIG_NO_CKPT_ON_CLOSE on it when the store is quitting.
func (c *quitConn) Close() error {
	if c.quitting.Load() {
		_ = disableCheckpointOnClose(c.pooledConn)
	}
	return c.pooledConn.Close()
}

// disableCheckpointOnClose sets SQLITE_DBCONFIG_NO_CKPT_ON_CLOSE on one
// modernc.org/sqlite connection.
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
