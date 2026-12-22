package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/testexec"
)

// slowScopedList puts a tmux on PATH that delays every `list-panes` (the
// scoped pass's first operation) by delay seconds once the marker file exists
// (the wrapper creates it after a successful `new-session`; a test that makes
// its own pane touches it), and then, in "io-error" mode, fails it. Every
// other tmux command is the real one.
func slowScopedList(t *testing.T, delay, mode string) (marker string) {
	t.Helper()
	realTmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("no tmux to launch a pane")
	}
	bin := t.TempDir()
	marker = filepath.Join(bin, "created")
	script := fmt.Sprintf(`#!/bin/sh
real=%q
marker=%q
delay=%q
mode=%q
for arg do
 if [ "$arg" = new-session ]; then
  "$real" "$@"
  result=$?
  touch "$marker"
  exit "$result"
 fi
 if [ "$arg" = list-panes ] && [ -f "$marker" ]; then
  sleep "$delay"
  if [ "$mode" = io-error ]; then
   echo simulated-delayed-list-error >&2
   exit 1
  fi
 fi
done
exec "$real" "$@"
`, realTmux, marker, delay, mode)
	if err := testexec.WriteFile(filepath.Join(bin, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return marker
}

func ctlDeadlineOutcome(t *testing.T, stdout string) string {
	t.Helper()
	var doc struct {
		Outcome string `json:"outcome"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("stdout %q is not one JSON document: %v", stdout, err)
	}
	return doc.Outcome
}

// R434: new --wait --timeout bounds the whole scoped wait. A scoped pass still
// in flight when the deadline passes ends the wait with exit 5 and outcome
// timeout, whatever it would have reported later: a live pane (idle) or an I/O
// failure.
func TestCtlNewWaitDeadlineCoversAnInFlightScopedPass(t *testing.T) {
	for _, mode := range []string{"late-liveness", "io-error"} {
		for _, asJSON := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/json=%v", mode, asJSON), func(t *testing.T) {
				marker := slowScopedList(t, "0.25", mode)
				args := []string{"--agent", "shell", "--name", "deadline-shell", "--wait", "--timeout=20ms"}
				if asJSON {
					args = append(args, "--json")
				}
				code, stdout, stderr := ctlNewTypedShellNamed(t, "/bin/sh", "", args...)
				if _, err := os.Stat(marker); err != nil {
					t.Fatalf("the fixture never completed new-session: %v; exit=%d stderr=%q", err, code, stderr)
				}
				if code != 5 || !strings.Contains(stderr, "timed out waiting for session") || strings.Contains(stderr, "simulated") {
					t.Fatalf("exit=%d stdout=%q stderr=%q, want exit 5 and `timed out waiting for session`", code, stdout, stderr)
				}
				if asJSON && ctlDeadlineOutcome(t, stdout) != "timeout" {
					t.Fatalf("stdout %q: want outcome timeout", stdout)
				}
				if !asJSON && stdout != "deadline-shell\n" {
					t.Fatalf("stdout %q: want the session name", stdout)
				}
			})
		}
	}
}

// R434: the deadline cancels the expired pass instead of waiting for it: a
// pass that would take 3 s ends the wait shortly after a 100 ms timeout.
func TestCtlNewWaitDeadlineStopsTheExpiredPass(t *testing.T) {
	slowScopedList(t, "3", "late-liveness")
	started := time.Now()
	code, stdout, stderr := ctlNewTypedShellNamed(t, "/bin/sh", "", "--agent", "shell", "--name", "cancelled", "--wait", "--timeout=100ms", "--json")
	if elapsed := time.Since(started); code != 5 || ctlDeadlineOutcome(t, stdout) != "timeout" || elapsed > 2500*time.Millisecond {
		t.Fatalf("exit=%d stdout=%q stderr=%q after %s, want exit 5 timeout well before the 3 s pass ends", code, stdout, stderr, elapsed)
	}
}

// R434: an untimed wait, and a terminal outcome reached inside the timeout,
// keep their behaviour with the same slow pass.
func TestCtlNewWaitSlowPassWithoutExpiryStillCompletes(t *testing.T) {
	for _, args := range [][]string{{"--wait", "--json"}, {"--wait", "--timeout=30s", "--json"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			slowScopedList(t, "0.25", "late-liveness")
			code, stdout, stderr := ctlNewTypedShellNamed(t, "/bin/sh", "", append([]string{"--agent", "shell", "--name", "slow-pass"}, args...)...)
			if code != 0 || ctlDeadlineOutcome(t, stdout) != "idle" || stderr != "" {
				t.Fatalf("exit=%d stdout=%q stderr=%q, want exit 0 and outcome idle", code, stdout, stderr)
			}
		})
	}
}

// §3.4: the verb `wait` gives its --timeout the same reach: a pass in flight
// at the deadline ends it with exit 5, never with a later live-pane promotion
// or a later I/O failure.
func TestCtlWaitDeadlineCoversAnInFlightScopedPass(t *testing.T) {
	for _, mode := range []string{"late-liveness", "io-error"} {
		for _, asJSON := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/json=%v", mode, asJSON), func(t *testing.T) {
				env, slug := seedCtlWaitSession(t, "sh", "shell", "starting")
				liveCtlPane(t, slug)
				marker := slowScopedList(t, "0.25", mode)
				if err := os.WriteFile(marker, nil, 0o600); err != nil {
					t.Fatal(err)
				}
				args := []string{"-ctl", "wait", "sh", "--timeout=20ms"}
				if asJSON {
					args = append(args, "--json")
				}
				code, stdout, stderr := runWithEnv(t, env, args...)
				if code != 5 || !strings.Contains(stderr, "timed out waiting for session") || strings.Contains(stderr, "simulated") {
					t.Fatalf("exit=%d stdout=%q stderr=%q, want exit 5 and `timed out waiting for session`", code, stdout, stderr)
				}
				if asJSON && ctlDeadlineOutcome(t, stdout) != "timeout" {
					t.Fatalf("stdout %q: want outcome timeout", stdout)
				}
				if !asJSON && !strings.HasPrefix(stdout, "sh: ") {
					t.Fatalf("stdout %q: want the `<name>: <status>` line", stdout)
				}
			})
		}
	}
}
