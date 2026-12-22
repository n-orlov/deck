package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/testexec"
)

// heldStoreLock is what lockStoreOnFirstCapture saw: whether it took the lock,
// and when it let go.
type heldStoreLock struct {
	err        error
	releasedAt time.Time
}

// lockStoreOnFirstCapture makes the wait's first pane capture hand the state
// database's write lock to another client for hold: a tmux on PATH holds that
// capture back until a second store connection has begun an immediate
// transaction, so the probe's write that follows the capture (a probe miss on
// an unmatched screen) meets a held write lock. Every other tmux command is the
// real one. It also writes the probe settings into the profile's config.toml:
// stale_after and capture_min_interval of one second each.
func lockStoreOnFirstCapture(t *testing.T, hold time.Duration) <-chan heldStoreLock {
	t.Helper()
	realTmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("no tmux to launch a pane")
	}
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, "default")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(settings.Paths.ConfigFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings.Paths.ConfigFile, []byte("stale_after = 1\ncapture_min_interval = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	captured, locked := filepath.Join(bin, "captured"), filepath.Join(bin, "locked")
	script := fmt.Sprintf(`#!/bin/sh
real=%q
captured=%q
locked=%q
for arg do
 if [ "$arg" = capture-pane ] && [ ! -f "$captured" ]; then
  touch "$captured"
  i=0
  while [ ! -f "$locked" ] && [ "$i" -lt 200 ]; do sleep 0.05; i=$((i+1)); done
 fi
done
exec "$real" "$@"
`, realTmux, captured, locked)
	if err := testexec.WriteFile(filepath.Join(bin, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	result := make(chan heldStoreLock, 1)
	go func() { result <- holdStoreLock(settings.Paths, captured, locked, hold) }()
	return result
}

// holdStoreLock waits for the first capture, then holds the write lock for hold.
func holdStoreLock(paths config.Paths, captured, locked string, hold time.Duration) heldStoreLock {
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(captured); err == nil {
			break
		}
		if time.Now().After(deadline) {
			return heldStoreLock{err: fmt.Errorf("the wait never captured its pane")}
		}
	}
	other, err := store.Open(paths)
	if err != nil {
		return heldStoreLock{err: err}
	}
	defer func() { _ = other.Close() }()
	lock, err := other.DB().BeginTx(context.Background(), nil) // _txlock=immediate: the write lock
	if err != nil {
		return heldStoreLock{err: err}
	}
	if err := os.WriteFile(locked, nil, 0o600); err != nil {
		_ = lock.Rollback()
		return heldStoreLock{err: err}
	}
	time.Sleep(hold)
	_ = lock.Rollback()
	return heldStoreLock{releasedAt: time.Now()}
}

// runCtlNewFakeClaudeAfter is ctlNewFakeClaude with prepare run once the
// profile's environment is in place and before `-ctl new` runs.
func runCtlNewFakeClaudeAfter(t *testing.T, prepare func(), args ...string) (code int, stdout, stderr string, finished time.Time) {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("no tmux to launch a pane")
	}
	clearDeckProfile(t)
	bin := t.TempDir()
	if err := testexec.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nexec sleep 120\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	socket := "ctlnewlk" + strings.NewReplacer("/", "", "_", "", "-", "").Replace(strings.ToLower(t.Name()))
	if len(socket) > 40 {
		socket = socket[len(socket)-40:]
	}
	env := append(tempDeckEnv(t), "DECK_TMUX_SOCKET="+socket, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		t.Setenv(k, v)
	}
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() })
	prepare()
	var out, errb bytes.Buffer
	argv := append([]string{"deck", "-ctl", "new", "--agent", "claude", "--name", "locked-claude", "--cwd", t.TempDir()}, args...)
	code = run(argv, strings.NewReader(""), &out, &errb)
	return code, out.String(), errb.String(), time.Now()
}

// assertEndedWhileLockHeld checks that a wait ended with exit 5, outcome
// timeout, after its deadline and while the other client still held the lock.
func assertEndedWhileLockHeld(t *testing.T, held <-chan heldStoreLock, deadline, finished time.Time, code int, stdout, stderr string) {
	t.Helper()
	lock := <-held
	if lock.err != nil {
		t.Fatalf("the contending client: %v (exit=%d stdout=%q stderr=%q)", lock.err, code, stdout, stderr)
	}
	if code != 5 || ctlDeadlineOutcome(t, stdout) != "timeout" || !strings.Contains(stderr, "timed out waiting for session") {
		t.Fatalf("exit=%d stdout=%q stderr=%q, want exit 5, outcome timeout", code, stdout, stderr)
	}
	if finished.Before(deadline) {
		t.Fatalf("the wait ended %s before its deadline", deadline.Sub(finished))
	}
	if !finished.Before(lock.releasedAt) {
		t.Fatalf("the wait ended %s after the other client released the write lock, %s past its deadline: an expired store operation was waited for",
			finished.Sub(lock.releasedAt), finished.Sub(deadline))
	}
}

// R434, SPEC §3.4: new --wait's --timeout covers the scoped pass's store
// writes. The probe's write after an unmatched capture meets a write lock
// another client holds for 4 s; the 2 s deadline ends the wait with exit 5 and
// outcome timeout while that lock is still held, instead of after it.
func TestCtlNewWaitDeadlineStopsAContendedProbeWrite(t *testing.T) {
	var held <-chan heldStoreLock
	var deadline time.Time
	code, stdout, stderr, finished := runCtlNewFakeClaudeAfter(t, func() {
		held = lockStoreOnFirstCapture(t, 4*time.Second)
		deadline = time.Now().Add(2 * time.Second)
	}, "--wait", "--timeout=2s", "--json")
	assertEndedWhileLockHeld(t, held, deadline, finished, code, stdout, stderr)
}

// SPEC §3.4: the verb `wait` gives its --timeout the same reach over a
// contended store write, in its human output too.
func TestCtlWaitDeadlineStopsAContendedProbeWrite(t *testing.T) {
	for _, asJSON := range []bool{true, false} {
		t.Run(fmt.Sprintf("json=%v", asJSON), func(t *testing.T) {
			env, slug := seedCtlWaitSession(t, "busy", "claude", "running")
			liveCtlPane(t, slug)
			held := lockStoreOnFirstCapture(t, 4*time.Second)
			args := []string{"-ctl", "wait", "busy", "--timeout=2s"}
			if asJSON {
				args = append(args, "--json")
			}
			deadline := time.Now().Add(2 * time.Second)
			code, stdout, stderr := runWithEnv(t, env, args...)
			finished := time.Now()
			if !asJSON {
				if !strings.HasPrefix(stdout, "busy: ") {
					t.Fatalf("stdout %q: want the `<name>: <status>` line", stdout)
				}
				stdout = `{"outcome":"timeout"}` // the outcome the exit code and stderr carry
			}
			assertEndedWhileLockHeld(t, held, deadline, finished, code, stdout, stderr)
		})
	}
}

// SPEC §3.4: a store write that meets a held lock well inside the deadline
// still waits for it and lands: the probe miss is recorded once the other
// client lets go, and the wait then runs on to its own deadline.
func TestCtlWaitContendedProbeWriteInsideTheDeadlineLands(t *testing.T) {
	env, slug := seedCtlWaitSession(t, "busy", "claude", "running")
	liveCtlPane(t, slug)
	held := lockStoreOnFirstCapture(t, 500*time.Millisecond)
	code, stdout, stderr := runWithEnv(t, env, "-ctl", "wait", "busy", "--timeout=4s", "--json")
	if lock := <-held; lock.err != nil {
		t.Fatalf("the contending client: %v", lock.err)
	}
	if code != 5 || ctlDeadlineOutcome(t, stdout) != "timeout" {
		t.Fatalf("exit=%d stdout=%q stderr=%q, want exit 5, outcome timeout", code, stdout, stderr)
	}
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, "default")
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(settings.Paths)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	row, err := db.GetSession(context.Background(), "id-busy")
	if err != nil {
		t.Fatal(err)
	}
	if row.ProbeMissStreak < 1 {
		t.Fatalf("probe_miss_streak = %d after the lock was released inside the deadline, want the contended miss recorded", row.ProbeMissStreak)
	}
}
