package store

import (
	"context"
	"path/filepath"
	"testing"
)

// TestCloseSkipsTheFinalCheckpointFsync: quitting deck must not wait on a disk
// fsync. Closing the last connection checkpoints the WAL, and that checkpoint
// syncs the WAL and state.db unless the connection's synchronous setting is
// OFF when it runs. A stalled disk once held a quitting deck in that fsync for
// more than five seconds (the attach_on_click scenario's exit step). So the
// connection the pool closes last must read synchronous=OFF, while every
// commit before the close keeps the NORMAL the store configures, and the rows
// written before the close are still there afterwards.
func TestCloseSkipsTheFinalCheckpointFsync(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "state.db")
	s, err := OpenPath(home, path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := s.CreateSession(ctx, CreateSessionInput{
		ID: "kept", Name: "kept", CWD: "/work", Agent: "claude", CapturedPath: "/bin",
		Status: "running", StatusSource: "hook", StatusAt: 10, CreatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	const normal, off = 1, 0
	var before int
	if err := s.db.QueryRowContext(ctx, `PRAGMA synchronous`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if before != normal {
		t.Fatalf("synchronous before the close = %d, want NORMAL (%d)", before, normal)
	}
	seen := -1
	s.beforeFinalClose = func() {
		if err := s.db.QueryRowContext(ctx, `PRAGMA synchronous`).Scan(&seen); err != nil {
			t.Errorf("read synchronous at the final close: %v", err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if seen != off {
		t.Fatalf("synchronous when the last connection closes = %d, want OFF (%d): its checkpoint would fsync and a stalled disk would hold deck's exit", seen, off)
	}

	s, err = OpenPath(home, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.GetSession(ctx, "kept"); err != nil {
		t.Fatalf("row written before the close is not readable after reopening: %v", err)
	}
	var after int
	if err := s.db.QueryRowContext(ctx, `PRAGMA synchronous`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != normal {
		t.Fatalf("synchronous on the reopened store = %d, want NORMAL (%d): the close must not leak into the next open", after, normal)
	}
}
