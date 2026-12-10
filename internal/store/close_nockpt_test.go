package store

import (
	"bytes"
	"context"
	"database/sql/driver"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// closeFixture opens a fresh store, commits one session whose name is marker,
// and returns the store with state.db's raw bytes as they stand before any
// close.
func closeFixture(t *testing.T, marker string) (s *Store, home, path string, before []byte) {
	t.Helper()
	home = t.TempDir()
	path = filepath.Join(home, "state.db")
	s, err := OpenPath(home, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateSession(context.Background(), CreateSessionInput{
		ID: "kept", Name: marker, CWD: "/work", Agent: "claude", CapturedPath: "/bin",
		Status: "running", StatusSource: "hook", StatusAt: 10, CreatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	before, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(before, []byte(marker)) {
		t.Fatal("the committed row is already in state.db before any close; the fixture needs its frames to still sit in the WAL")
	}
	return s, home, path, before
}

// TestCloseWithoutCheckpointWritesNothingToStateDB: a quitting TUI must not
// wait on a disk fsync, and the only fsyncs a close performs belong to
// SQLite's closing checkpoint (a stalled disk once held deck's exit there for
// more than five seconds, the attach_on_click scenario's exit step). The
// close must skip that checkpoint whole -- never just its syncs -- so it
// writes nothing to state.db: the file is byte-for-byte what it was before
// the close, the committed row is still in state.db-wal, and a reopened store
// reads it back.
func TestCloseWithoutCheckpointWritesNothingToStateDB(t *testing.T) {
	const marker = "close-marker-6f1d"
	s, home, path, before := closeFixture(t, marker)
	if err := s.CloseWithoutCheckpoint(); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("state.db changed across CloseWithoutCheckpoint: the close ran SQLite's closing checkpoint, whose fsyncs can hold a quitting deck on a stalled disk")
	}
	wal, err := os.ReadFile(path + "-wal")
	if err != nil {
		t.Fatalf("state.db-wal after CloseWithoutCheckpoint: %v", err)
	}
	if !bytes.Contains(wal, []byte(marker)) {
		t.Fatal("the committed row is not in state.db-wal after CloseWithoutCheckpoint")
	}

	s, err = OpenPath(home, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.GetSession(context.Background(), "kept")
	if err != nil {
		t.Fatalf("row committed before the close is not readable after reopening: %v", err)
	}
	if got.Name != marker {
		t.Fatalf("reopened row name = %q, want %q", got.Name, marker)
	}
	var integrity string
	if err := s.db.QueryRowContext(context.Background(), `PRAGMA integrity_check`).Scan(&integrity); err != nil {
		t.Fatal(err)
	}
	if integrity != "ok" {
		t.Fatalf("integrity_check after reopening = %q, want ok", integrity)
	}
}

// TestCloseStillCheckpoints keeps Close itself unchanged: every caller other
// than the quitting TUI still gets SQLite's checkpointing close, which copies
// the committed frames into state.db.
func TestCloseStillCheckpoints(t *testing.T) {
	const marker = "close-marker-9a2c"
	s, _, path, _ := closeFixture(t, marker)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(after, []byte(marker)) {
		t.Fatal("Close left the committed row out of state.db: its closing checkpoint did not run")
	}
}

// TestDriverHandleRefusesAConnectionWithoutTheHandleFields: when the driver's
// connection type no longer carries the db/tls fields, CloseWithoutCheckpoint
// must fall back to the checkpointing close instead of touching memory it
// cannot vouch for.
func TestDriverHandleRefusesAConnectionWithoutTheHandleFields(t *testing.T) {
	for _, dc := range []any{42, &struct{ db int }{}, &struct {
		db  uintptr
		tls *int
	}{}} {
		if _, _, err := driverHandle(dc); err == nil {
			t.Errorf("driverHandle(%T) = nil error, want a refusal", dc)
		}
		if err := disableCheckpointOnClose(dc); err == nil {
			t.Errorf("disableCheckpointOnClose(%T) = nil error, want a refusal", dc)
		}
	}
}

// TestCloseWithoutCheckpointSkipsTheCheckpointWhileAStatementIsInFlight: a
// quitting TUI can still have a background store write in flight (a resume or
// create launch finishing its status row) when it closes the store. The pool
// holds one connection, so that write holds it, and a close that only skips
// the checkpoint when the connection is idle falls back to the checkpointing
// close exactly then -- and a stalled disk holds the quitting deck in its
// fsyncs again (the permission_modes resume scenario's exit step, build #242).
// The close must wait for the in-flight statement, then skip the checkpoint
// like any other quit: state.db stays byte-identical, the row stays in the WAL.
func TestCloseWithoutCheckpointSkipsTheCheckpointWhileAStatementIsInFlight(t *testing.T) {
	const marker = "close-marker-3e7b"
	s, home, path, before := closeFixture(t, marker)

	inFlight, err := s.db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	go func() { closed <- s.CloseWithoutCheckpoint() }()

	// The close is observably queued behind the in-flight statement: the pool
	// reports a waiter for its single connection.
	deadline := time.Now().Add(10 * time.Second)
	for s.db.Stats().WaitCount == 0 {
		if time.Now().After(deadline) {
			t.Fatal("CloseWithoutCheckpoint never queued for the in-flight statement's connection")
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case err := <-closed:
		t.Fatalf("CloseWithoutCheckpoint returned (%v) while a statement still held the connection", err)
	default:
	}
	if err := inFlight.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-closed; err != nil {
		t.Fatal(err)
	}

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("state.db changed across a CloseWithoutCheckpoint that met an in-flight statement: the close ran SQLite's closing checkpoint, whose fsyncs can hold a quitting deck on a stalled disk")
	}
	wal, err := os.ReadFile(path + "-wal")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(wal, []byte(marker)) {
		t.Fatal("the committed row is not in state.db-wal after the close")
	}
	reopened, err := OpenPath(home, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got, err := reopened.GetSession(context.Background(), "kept"); err != nil || got.Name != marker {
		t.Fatalf("row committed before the close after reopening = %+v, %v", got, err)
	}
}

// TestCloseWithoutCheckpointGivesUpWaitingOnAStuckStatement: the wait for an
// in-flight statement is bounded, so a statement that never finishes cannot
// hold the quit; the close then takes the checkpointing path instead of
// hanging.
func TestCloseWithoutCheckpointGivesUpWaitingOnAStuckStatement(t *testing.T) {
	s, _, _, _ := closeFixture(t, "close-marker-5d10")
	stuck, err := s.db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer stuck.Close()
	done := make(chan error, 1)
	go func() { done <- s.CloseWithoutCheckpoint() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("CloseWithoutCheckpoint is still waiting on a stuck statement after 10s")
	}
}

// TestCloseWithoutCheckpointSkipsTheCheckpointWhenItsWaitRunsOut: when the
// in-flight statement outlasts the close's bounded wait, the store still
// closes, and the busy connection closes later, when its statement releases
// it. That later close is still the quitting TUI's close: it must skip
// SQLite's closing checkpoint too, so state.db stays byte-identical and the
// row stays in the WAL. A close that fell back to the checkpointing close here
// ran the checkpoint's fsyncs whenever a write outlived the wait.
func TestCloseWithoutCheckpointSkipsTheCheckpointWhenItsWaitRunsOut(t *testing.T) {
	const marker = "close-marker-81c4"
	s, home, path, before := closeFixture(t, marker)
	held, err := s.db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CloseWithoutCheckpoint(); err != nil {
		t.Fatal(err)
	}
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	if open := s.db.Stats().OpenConnections; open != 0 {
		t.Fatalf("open connections after the held statement released its connection = %d, want 0: the connection never closed", open)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("state.db changed when the statement that outlasted CloseWithoutCheckpoint's wait released its connection: that close ran SQLite's closing checkpoint, whose fsyncs can hold a quitting deck on a stalled disk")
	}
	wal, err := os.ReadFile(path + "-wal")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(wal, []byte(marker)) {
		t.Fatal("the committed row is not in state.db-wal after the close")
	}
	reopened, err := OpenPath(home, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got, err := reopened.GetSession(context.Background(), "kept"); err != nil || got.Name != marker {
		t.Fatalf("row committed before the close after reopening = %+v, %v", got, err)
	}
}

// TestStoreConnectionsCloseThroughQuitConn: the quitting close reaches a
// connection only through quitConn, so every connection the store's pool
// opens must be one; a driver whose connection lacks part of the method set
// database/sql uses would silently come back unwrapped and keep the
// checkpointing close.
func TestStoreConnectionsCloseThroughQuitConn(t *testing.T) {
	s, _, _, _ := closeFixture(t, "close-marker-c02e")
	defer s.Close()
	conn, err := s.db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.Raw(func(dc any) error {
		if _, ok := dc.(*quitConn); !ok {
			t.Errorf("store connection is %T, want *quitConn", dc)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// bareConn is a driver connection without the optional interfaces quitConn
// forwards.
type bareConn struct{ driver.Conn }

type bareConnector struct{ driver.Connector }

func (bareConnector) Connect(context.Context) (driver.Conn, error) { return bareConn{}, nil }

// TestQuitConnectorHandsBackAConnectionItCannotForwardUnwrapped: a connection
// missing part of the method set is returned as it is, keeping SQLite's
// default close, rather than wrapped in a quitConn that would hide its
// methods from database/sql.
func TestQuitConnectorHandsBackAConnectionItCannotForwardUnwrapped(t *testing.T) {
	var quitting atomic.Bool
	dc, err := quitConnector{Connector: bareConnector{}, quitting: &quitting}.Connect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := dc.(bareConn); !ok {
		t.Fatalf("Connect returned %T, want the bare connection unwrapped", dc)
	}
}
