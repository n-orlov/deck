package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/audit"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/testexec"
	"github.com/n-orlov/deck/internal/tmux"
)

// A pass that runs out of its own bound has skipped only what the next
// reconcile repairs (the same rule `deck _hook` follows), so the loop does not
// end on it: a host stall that outlasts one pass's budget must not take the
// cadence down with it. The tmux stand-in hangs its first liveness snapshot
// until the pass's deadline kills it, then lists no panes at all, so the
// session row can only be stopped by a pass that runs after the skipped one.
func TestRunReconcilerGoesOnAfterAPassRanOutOfItsBound(t *testing.T) {
	// The hung call is killed at the deadline: `signal: killed`.
	assertLoopGoesOnAfterSkippedPass(t, "exec sleep 60")
}

// The same, for the other shape a call cut off at the deadline takes: the child
// exits at once but leaves a descendant holding its output pipe, so the exec
// package gives up on the pipe once its short grace after the deadline's cancel
// has run out (`WaitDelay expired before I/O complete`) and the call returns
// that, not a kill.
func TestRunReconcilerGoesOnAfterASnapshotHeldItsOutputPipePastTheDeadline(t *testing.T) {
	assertLoopGoesOnAfterSkippedPass(t, "sleep 60 &\n\texit 0")
}

func assertLoopGoesOnAfterSkippedPass(t *testing.T, firstSnapshot string) {
	t.Helper()
	home, cwd := t.TempDir(), t.TempDir()
	clock, err := config.NewClock("2025-01-02T03:04:05Z", "")
	if err != nil {
		t.Fatal(err)
	}
	paths := config.Paths{Home: home, LogDir: filepath.Join(home, "log"), StateDB: filepath.Join(home, "state.db")}
	db, err := store.Open(paths)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	logger, err := audit.New(paths, clock)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	hung := filepath.Join(dir, "hung")
	binary := filepath.Join(dir, "tmux-hangs-once")
	script := strings.NewReplacer("@HUNG@", hung, "@FIRST@", firstSnapshot).Replace(`#!/bin/sh
if [ ! -e '@HUNG@' ]; then
	: > '@HUNG@'
	@FIRST@
fi
exit 0
`)
	if err := testexec.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	session := reconcileSession(t, db, "00000000-0000-4000-8000-000000000041", "delta", cwd, "shell", "running", "user")
	service := Service{Store: db, TMux: tmux.Client{Binary: binary, Socket: "priv-skipped-pass"}, Audit: logger, Clock: clock}

	stop := startReconciler(t, service, 100*time.Millisecond)
	// Only a guard against a stuck loop: the stop is waited on as state, so how
	// long the skipped pass and the next one take decides nothing.
	waitForStatus(t, db, session.ID, "stopped", 30*time.Second)
	if _, err := os.Stat(hung); err != nil {
		t.Fatalf("the first snapshot never hung, so no pass ran out of its bound: %v", err)
	}
	if err := stop(); err != nil {
		t.Fatalf("the loop ended on a skipped pass instead of going on to the next tick: %v", err)
	}
}
