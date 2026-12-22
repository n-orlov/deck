package main

import (
	"bytes"
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/audit"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/testexec"
)

// R466 (#136): `deck _hook` treats a liveness pass as having run out of its
// bound only when the pass's deadline has passed AND the error is
// timeout-shaped: context.DeadlineExceeded, the bounded store begin's SQLite
// busy answer, the `signal: killed` of a tmux child the deadline killed, or the
// `WaitDelay expired` of a child whose own wait succeeded but whose output pipe
// a descendant still holds. The child's own wait outcome comes first, so a held
// pipe never turns a killed or failed child into WaitDelay. Any other error
// that lands at the deadline is still a failure: exit 1 and no "skipped" line.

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
	if err := testexec.WriteFile(filepath.Join(dir, "tmux"), []byte("#!/bin/sh\n"+script), 0o700); err != nil {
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

// An otherwise successful tmux child (exit 0, its own output already printed)
// whose descendant keeps the output pipe open past the deadline is the other
// timeout shape: the child is not killed, the call ends with exec.ErrWaitDelay
// a short grace after the deadline, and the hook treats it as the pass
// running out of its bound (SPEC §3.1), never waiting for the descendant.
func TestHookLivenessSuccessfulTmuxChildWhoseDescendantHoldsTheOutputPipeExitsZero(t *testing.T) {
	f := newLivenessFixture(t, 100*time.Millisecond)
	defer f.db.Close()
	fakeTmux(t, "/bin/sleep 30 &\nexit 0\n")
	begun := time.Now()
	code, stderr := f.run()
	requireSkipped(t, code, stderr, "WaitDelay expired")
	if strings.Contains(stderr, "signal: killed") {
		t.Fatalf("stderr %q: the child exited by itself, it was not killed", stderr)
	}
	// Only a guard against waiting for the descendant's 30 s.
	if elapsed := time.Since(begun); elapsed > 10*time.Second {
		t.Fatalf("the hook was held %s by a descendant holding the pipe", elapsed)
	}
}

// Whatever the held-pipe child printed is pane text: the skipped line names the
// call that ran out and never any of that output, for either timeout shape.
func TestHookLivenessSkippedLineNeverCarriesWhatTheTmuxChildPrinted(t *testing.T) {
	const canary = "PANE-TEXT-CANARY"
	for name, script := range map[string]string{
		"held output pipe":        "printf '" + canary + "\\n'\n/bin/sleep 30 &\nexit 0\n",
		"killed child":            "printf '" + canary + "\\n'\nexec /bin/sleep 10\n",
		"killed child, held pipe": "printf '" + canary + "\\n'\n/bin/sleep 30 &\nexec /bin/sleep 10\n",
	} {
		t.Run(name, func(t *testing.T) {
			f := newLivenessFixture(t, 100*time.Millisecond)
			defer f.db.Close()
			fakeTmux(t, script)
			code, stderr := f.run()
			requireSkipped(t, code, stderr, "list-panes")
			if strings.Contains(stderr, canary) {
				t.Fatalf("the skipped line carries the child's output: %q", stderr)
			}
			if lines := strings.Count(strings.TrimRight(stderr, "\n"), "\n") + 1; lines != 1 {
				t.Fatalf("stderr %q has %d lines, want exactly one", stderr, lines)
			}
		})
	}
}

// A descendant that lets go of the pipe within the bound is not running out of
// anything: the pass completes, the hook exits 0 and writes no skipped line.
func TestHookLivenessDescendantReleasingThePipeWithinTheBoundIsNotSkipped(t *testing.T) {
	f := newLivenessFixture(t, 5*time.Second)
	defer f.db.Close()
	fakeTmux(t, "/bin/sleep 0.3 &\nexit 0\n")
	code, stderr := f.run()
	if code != 0 || strings.Contains(stderr, "skipped") {
		t.Fatalf("exit = %d, stderr %q; want 0 and no skipped line", code, stderr)
	}
}

// A tmux that fails outright (not a timeout shape) within its bound still
// fails the hook: exit 1 and no skipped line.
func TestHookLivenessTmuxExitingNonzeroBeforeTheDeadlineStillFailsTheHook(t *testing.T) {
	f := newLivenessFixture(t, 5*time.Second)
	defer f.db.Close()
	fakeTmux(t, "echo boom >&2\nexit 3\n")
	code, stderr := f.run()
	if code != 1 || strings.Contains(stderr, "skipped") {
		t.Fatalf("exit = %d, stderr %q; want 1 and no skipped line", code, stderr)
	}
}

// The tmux child's own wait outcome comes before the held pipe (SPEC §3.1): a
// child the deadline killed reports `signal: killed` even while a descendant
// it left behind also holds the output pipe past the grace, never WaitDelay.
func TestHookLivenessKilledTmuxChildWhoseDescendantHoldsThePipeReportsSignalKilled(t *testing.T) {
	f := newLivenessFixture(t, 250*time.Millisecond)
	defer f.db.Close()
	fakeTmux(t, "/bin/sleep 30 &\nexec /bin/sleep 10\n")
	code, stderr := f.run()
	requireSkipped(t, code, stderr, "signal: killed")
	if strings.Contains(stderr, "WaitDelay") {
		t.Fatalf("stderr %q: a killed child reports its own death, not the held pipe", stderr)
	}
}

// heldPipeFailure runs a tmux child that fails by itself before the deadline
// while a descendant holds the output pipe, so the failure lands only after the
// deadline; it must still fail the hook: exit 1, no skipped line, no WaitDelay.
func heldPipeFailure(t *testing.T, script, want string) {
	t.Helper()
	const budget = 250 * time.Millisecond
	f := newLivenessFixture(t, budget)
	defer f.db.Close()
	fakeTmux(t, "/bin/sleep 30 &\n"+script)
	begun := time.Now()
	code, stderr := f.run()
	if elapsed := time.Since(begun); elapsed < budget {
		t.Fatalf("the pass ended after %s, before its %s deadline: the held pipe did not delay the error", elapsed, budget)
	}
	if code != 1 || strings.Contains(stderr, "skipped") || strings.Contains(stderr, "WaitDelay") {
		t.Fatalf("exit = %d, stderr %q; want 1, no skipped line and no WaitDelay", code, stderr)
	}
	if !strings.Contains(stderr, want) {
		t.Fatalf("stderr %q; want the child's own failure %q", stderr, want)
	}
}

func TestHookLivenessNonzeroTmuxChildWhoseDescendantHoldsThePipeStillFailsTheHook(t *testing.T) {
	heldPipeFailure(t, "exit 47\n", "exit status 47")
}

func TestHookLivenessTmuxChildDyingOfAnotherSignalWhileItsDescendantHoldsThePipeFailsTheHook(t *testing.T) {
	heldPipeFailure(t, "kill -TERM $$\n", "signal: terminated")
}
