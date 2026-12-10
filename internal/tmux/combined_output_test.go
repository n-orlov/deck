package tmux

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// A command that finishes within its bound must not fail because its output
// was still being read when the child exited. exec starts its WaitDelay timer
// at the child's exit as well as at the context's end, so on a host that does
// not schedule the copying goroutine within that short grace a call that had
// succeeded came back as exec.ErrWaitDelay. The stand-in exits at once and
// leaves a descendant holding the output pipe for far longer than the grace, a
// copy that is slower than the grace on any host: the call must still return
// the whole output, waiting for the end of the output for as long as the bound
// lives.
func TestCommandWithinItsBoundReturnsItsWholeOutputEvenWhenTheOutputEndsAfterTheChildExits(t *testing.T) {
	client := fakeTmuxClient(t, "sleep 0.4 &\nprintf 'whole output\\n'\nexit 0")
	output, err := client.run(context.Background(), "list-sessions")
	if err != nil {
		t.Fatalf("a command that exited 0 within its bound failed: %v", err)
	}
	if got := strings.TrimSpace(string(output)); got != "whole output" {
		t.Fatalf("output = %q, want the child's whole output", got)
	}
}

// A command whose bound has passed is still not waited for: a descendant that
// holds the output pipe open past the cancellation ends the call with
// exec.ErrWaitDelay a short grace after the deadline, never when the
// descendant lets go.
func TestCancelledCommandIsNotHeldByADescendantHoldingItsOutputPipe(t *testing.T) {
	client := fakeTmuxClient(t, "sleep 30 &\nexit 0")
	client.Timeout = 100 * time.Millisecond
	begun := time.Now()
	_, err := client.run(context.Background(), "list-sessions")
	if !errors.Is(err, exec.ErrWaitDelay) {
		t.Fatalf("err = %v, want one wrapping exec.ErrWaitDelay", err)
	}
	// Only a guard against waiting for the descendant's 30 s.
	if elapsed := time.Since(begun); elapsed > 10*time.Second {
		t.Fatalf("the cancelled command held its caller for %s", elapsed)
	}
}
