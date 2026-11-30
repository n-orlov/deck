package main

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/audit"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

// R466 (#136): `deck _hook` treats a liveness pass as having run out of its
// bound only when the pass's deadline has passed AND the error is
// timeout-shaped: context.DeadlineExceeded, the bounded store begin's SQLite
// busy answer, or the `signal: killed` of a tmux child the deadline killed.
// Any other error that lands at the deadline is still a failure: exit 1 and no
// "skipped" line.

type livenessFixture struct {
	settings config.Settings
	db       *store.Store
	logger   *audit.Logger
	stderr   bytes.Buffer
}

func newLivenessFixture(t *testing.T, budget time.Duration) *livenessFixture {
	t.Helper()
	settings, paths := hookCapSettings(t)
	settings.Socket = "priv-liveness-shape"
	settings.Reconcile = budget
	db, err := store.Open(paths)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateSession(context.Background(), store.CreateSessionInput{
		ID: "live", Name: "live", CWD: paths.Home, Agent: "claude", CapturedPath: "/bin",
		Status: "running", StatusSource: "hook", StatusAt: 1000, CreatedAt: 1000,
	}); err != nil {
		t.Fatal(err)
	}
	logger, err := audit.New(paths, settings.Clock)
	if err != nil {
		t.Fatal(err)
	}
	return &livenessFixture{settings: settings, db: db, logger: logger}
}

// run is the hook's pass and the exit status its error earns.
func (f *livenessFixture) run() (int, string) {
	err := runLivenessPass(context.Background(), f.db, f.logger, f.settings, &f.stderr)
	return hookExitCode(err, &f.stderr), f.stderr.String()
}

func fakeTmux(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
}

func requireSkipped(t *testing.T, code int, stderr, want string) {
	t.Helper()
	if code != 0 {
		t.Fatalf("exit = %d, stderr %q; want 0 (the pass ran out of its bound)", code, stderr)
	}
	if !strings.Contains(stderr, "liveness pass skipped") || !strings.Contains(stderr, want) {
		t.Fatalf("stderr %q; want the skipped line naming %q", stderr, want)
	}
}

func TestHookLivenessNonTimeoutErrorAtTheDeadlineStillFailsTheHook(t *testing.T) {
	f := newLivenessFixture(t, time.Nanosecond)
	if err := f.db.Close(); err != nil { // "sql: database is closed" is no timeout, and is answered before the spent context is read
		t.Fatal(err)
	}
	code, stderr := f.run()
	if code != 1 {
		t.Fatalf("exit = %d, stderr %q; want 1", code, stderr)
	}
	if strings.Contains(stderr, "skipped") || strings.Contains(stderr, "ran out") {
		t.Fatalf("a failure was reported as running out of the bound: %q", stderr)
	}
}

func TestHookLivenessDeadlineExceededAtTheDeadlineExitsZero(t *testing.T) {
	f := newLivenessFixture(t, time.Nanosecond)
	defer f.db.Close()
	code, stderr := f.run()
	requireSkipped(t, code, stderr, "deadline exceeded")
}

func TestHookLivenessKilledTmuxChildAtTheDeadlineExitsZero(t *testing.T) {
	f := newLivenessFixture(t, 50*time.Millisecond)
	defer f.db.Close()
	fakeTmux(t, "exec /bin/sleep 10\n")
	code, stderr := f.run()
	requireSkipped(t, code, stderr, "signal: killed")
}

func TestHookLivenessBusyBoundedBeginAtTheDeadlineExitsZero(t *testing.T) {
	f := newLivenessFixture(t, time.Second)
	defer f.db.Close()
	fakeTmux(t, "exit 0\n") // an empty tmux: the running row is gone, so the pass writes
	holder, err := sql.Open("sqlite", f.settings.Paths.StateDB)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	conn, err := holder.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(context.Background(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	code, stderr := f.run()
	requireSkipped(t, code, stderr, "database is locked")
}
