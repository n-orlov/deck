package features

import (
	"context"
	"io"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/creack/pty"
)

// TestAttachStepsWaitForTheTmuxClientNotTheClock pins what the attach steps
// ("deck client ... attaches to and detaches from its session") wait on before
// they send a chord: tmux's own list of attached clients. The steps once slept
// 250ms after the attach key and assumed deck's terminal was the tmux client's
// by then. When deck's attach setup (its baseline sample of tmux) outlasted the
// sleep, the chord reached deck's cooked-mode terminal instead, was echoed
// there and lost, and terminal_repair_field_route.feature:12 hung waiting for
// the detach (build 241). A wait that is satisfied by elapsed time passes with
// no client attached; this one must not.
func TestAttachStepsWaitForTheTmuxClientNotTheClock(t *testing.T) {
	h, err := newScenarioHarness(buildDeckBinary(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(h.Binary) }()
	defer func() {
		if err := h.Close(); err != nil {
			t.Error(err)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if _, err := tmuxOutput(ctx, h, "-f", "/dev/null", "new-session", "-d", "-s", "deck_attachwait", "sleep 120"); err != nil {
		t.Fatal(err)
	}
	before, err := attachedTmuxClientCount(ctx, h)
	if err != nil {
		t.Fatal(err)
	}
	if before != 0 {
		t.Fatalf("a fresh private server lists %d attached clients, want 0", before)
	}

	// No client is attached: the wait must still be waiting when its context
	// ends, however long the clock has run.
	short, stop := context.WithTimeout(ctx, 400*time.Millisecond)
	err = waitForAttachedTmuxClientBeyond(short, h, before)
	stop()
	if err == nil {
		t.Fatal("waitForAttachedTmuxClientBeyond returned nil with no tmux client attached")
	}

	// A real tmux client on a real pty ends the wait.
	attachCtx, attachCancel := context.WithCancel(context.Background())
	defer attachCancel()
	cmd := exec.CommandContext(attachCtx, "tmux", "-L", h.Socket, "attach-session", "-t", "deck_attachwait")
	cmd.Env = append(os.Environ(), "TERM=xterm-256color")
	terminal, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 24, Cols: 80})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		attachCancel()
		_ = terminal.Close()
		_ = cmd.Wait()
	}()
	go func() { _, _ = io.Copy(io.Discard, terminal) }()
	if err := waitForAttachedTmuxClientBeyond(ctx, h, before); err != nil {
		t.Fatalf("a tmux client is attached, but the wait did not see it: %v", err)
	}
}
