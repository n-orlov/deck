package store

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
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
