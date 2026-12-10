package features

import (
	"context"
	"strings"
	"testing"
	"time"
)

// The stream waitForRawAfterDetach reads is the deck client's raw output.
// These drive it with a bare ScreenDriver whose raw buffer the test writes
// itself, so the order of "tmux's detach message", "the repaint" and "the
// mouse re-enable" is scripted instead of left to scheduling.
func newRawOnlyDriver() *ScreenDriver {
	return &ScreenDriver{done: make(chan struct{}), updated: make(chan struct{}, 1)}
}

func (d *ScreenDriver) appendRaw(s string) {
	d.mu.Lock()
	d.raw.WriteString(s)
	d.mu.Unlock()
	select {
	case d.updated <- struct{}{}:
	default:
	}
}

func TestWaitForRawAfterDetachWaitsForTheReenableThatFollowsTheRepaint(t *testing.T) {
	d := newRawOnlyDriver()
	d.appendRaw("\x1b[?1002h\x1b[?1006h") // the startup enable, before the attach
	d.appendRaw("[detached (from session s)]\r\n")
	d.appendRaw("\x1b[?1049h repaint of the sessions view")

	type result struct {
		tail string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		tail, err := waitForRawAfterDetach(context.Background(), d, sgrMouseEnableSequence, sgrExtModeEnableSequence)
		done <- result{tail, err}
	}()

	// The appends above left one update signal pending. The helper reads the
	// stream first and only then takes that signal, so once the signal is
	// gone it has sampled a stream with the detach message and the repaint
	// but no re-enable -- the state a read taken the instant the frame shows
	// can land in. Only then is the re-enable written.
	deadline := time.Now().Add(5 * time.Second)
	for len(d.updated) > 0 {
		if time.Now().After(deadline) {
			t.Fatal("the helper never consumed the pending update")
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case got := <-done:
		t.Fatalf("returned before the re-enable was written: %v", got.err)
	default:
	}
	d.appendRaw(sgrMouseEnableSequence + sgrExtModeEnableSequence)

	got := <-done
	if got.err != nil {
		t.Fatalf("waitForRawAfterDetach: %v", got.err)
	}
	if !strings.Contains(got.tail, sgrMouseEnableSequence) || !strings.Contains(got.tail, sgrExtModeEnableSequence) {
		t.Fatalf("the tail lacks the re-enable it waited for (%d bytes)", len(got.tail))
	}
	if !strings.HasPrefix(got.tail, detachMarker) {
		t.Fatalf("the tail must start at tmux's detach message, got %d bytes", len(got.tail))
	}
}

func TestWaitForRawAfterDetachIgnoresAnEnableThatPrecedesTheDetach(t *testing.T) {
	d := newRawOnlyDriver()
	d.appendRaw("\x1b[?1002h\x1b[?1006h") // the startup enable only
	d.appendRaw("[detached (from session s)]\r\n\x1b[?1049h repaint")

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	tail, err := waitForRawAfterDetach(ctx, d, sgrMouseEnableSequence, sgrExtModeEnableSequence)
	if err == nil {
		t.Fatalf("an enable that came before the detach satisfied the wait: %d bytes", len(tail))
	}
	if !strings.Contains(err.Error(), "never held") {
		t.Fatalf("the failure must name the missing sequences: %v", err)
	}
}

func TestWaitForRawAfterDetachFailsWhenTheDetachNeverAppears(t *testing.T) {
	d := newRawOnlyDriver()
	d.appendRaw(sgrMouseEnableSequence + sgrExtModeEnableSequence)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := waitForRawAfterDetach(ctx, d, sgrMouseEnableSequence); err == nil || !strings.Contains(err.Error(), "detach message never appeared") {
		t.Fatalf("want the missing-detach failure, got %v", err)
	}
}
