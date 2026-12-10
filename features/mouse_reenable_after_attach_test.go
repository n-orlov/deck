package features

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// Steer 005: bubbletea's tea.ExecProcess (attachSelected, internal/tui/tui.go)
// brackets a real tmux attach with Program.ReleaseTerminal/RestoreTerminal.
// Those restore only altScreenWasActive/bpWasActive/reportFocus (bubbletea
// v1.3.10's tea.go:184-188) -- there is no mouseWasActive field anywhere in
// bubbletea v1 -- so once tmux's own detach sequence turns SGR mouse
// reporting off, nothing re-enables it for the rest of that deck process's
// life unless deck does it itself. These tests drive the real released deck
// binary through a real PTY (never through deck's own code or logs, exactly
// like features/mouse_exit_paths_test.go) and read the raw byte stream
// bubbletea actually wrote, so what is asserted is the real escape-sequence
// traffic, not whether the test harness's own synthetic mouse-click bytes
// happen to be accepted (features/mouse.feature's godog harness injects SGR
// bytes directly into deck's stdin regardless of terminal mouse-mode state,
// so it cannot distinguish a dead mouse from a live one for this bug).
func attachAndDetach(ctx context.Context, driver *ScreenDriver, name string) error {
	if err := driver.Send("n"); err != nil {
		return err
	}
	// Title-independent (F19): ensureCreateModalAgent forces the Agent
	// field to shell rather than a literal wait for the shell-only
	// "Create shell session" title.
	if err := ensureCreateModalAgent(ctx, driver, "shell"); err != nil {
		return err
	}
	if err := driver.Send(name); err != nil {
		return err
	}
	time.Sleep(75 * time.Millisecond)
	if err := driver.Send("\r"); err != nil {
		return err
	}
	// A literal wait for "starting" used to be here instead, but SPEC
	// §7's shell-only fast-forward rule can promote this row straight past
	// the transient "starting" render before this process ever samples it
	// (the same race task 006 fixed in clientCreatesShellSession, task
	// 026); wait on the durable glyph-based settle instead.
	if err := waitForSettledSessionRow(ctx, driver, name); err != nil {
		return err
	}
	if err := driver.Send("a"); err != nil {
		return err
	}
	// Bubble Tea must first hand the terminal to tmux before pane input is
	// meaningful (mirrors features/assertions_test.go's clientAttachesAndDetaches).
	time.Sleep(250 * time.Millisecond)
	if err := driver.Send("echo mouse-reenable-attached\r"); err != nil {
		return err
	}
	waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := driver.WaitForFrame(waitCtx, false, "mouse-reenable-attached"); err != nil {
		return err
	}
	time.Sleep(100 * time.Millisecond)
	if err := driver.Send("\x02d"); err != nil {
		return err
	}
	return driver.WaitForFrame(waitCtx, false, "deck - sessions")
}

// detachMarker is the start of tmux's own detach message.
const detachMarker = "[detached (from session"

// rawAfterDetach returns the raw byte stream from tmux's own detach message
// onward, so what is asserted is only the traffic bubbletea's RestoreTerminal
// / attachFinished path emits AFTER control returns to deck -- not the
// traffic the attached tmux client itself emits for its own mouse tracking
// while it owns the terminal (tmux enables mouse tracking for its own
// pane/status-line clicks per the separate top-level tmux_mouse config key,
// regardless of [ui] mouse/DECK_MOUSE, which only gates deck's own bubbletea
// mouse capability; conflating the two periods would make either assertion
// direction vacuous).
func rawAfterDetach(driver *ScreenDriver) (string, error) {
	raw := driver.Raw()
	idx := strings.LastIndex(raw, detachMarker)
	if idx < 0 {
		return "", fmt.Errorf("tmux's own detach message never appeared in the raw stream: %q", raw)
	}
	return raw[idx:], nil
}

// waitForRawAfterDetach waits until the raw stream, from tmux's own detach
// message onward, holds every sequence in wants, and returns that tail.
//
// The frame "deck - sessions" is not the moment deck re-enables mouse
// reporting: bubbletea's RestoreTerminal repaints the sessions view first,
// and the EnableMouseCellMotion command attachFinished returns reaches the
// terminal only after that repaint (tui.go's attachFinished handling), as a
// separate write. A test that reads Raw() the instant the frame shows can
// therefore sample the stream between the two writes -- an ordering
// assumption, not a product defect. This waits on the observable stream
// itself, for the same 5s bound the attach/detach frame waits use, and
// still fails when the sequences never arrive. A diagnostic names the
// missing sequences and the tail's length, never the stream's content.
func waitForRawAfterDetach(ctx context.Context, driver *ScreenDriver, wants ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for {
		tail, detached := "", false
		if raw := driver.Raw(); strings.LastIndex(raw, detachMarker) >= 0 {
			tail, detached = raw[strings.LastIndex(raw, detachMarker):], true
		}
		var missing []string
		for _, want := range wants {
			if !strings.Contains(tail, want) {
				missing = append(missing, fmt.Sprintf("%q", want))
			}
		}
		if detached && len(missing) == 0 {
			return tail, nil
		}
		select {
		case <-driver.done:
			return tail, fmt.Errorf("deck exited before the stream after tmux's detach message held %s", strings.Join(missing, ", "))
		case <-driver.updated:
		case <-ctx.Done():
			if !detached {
				return tail, fmt.Errorf("tmux's own detach message never appeared in the raw stream (%d bytes read)", len(driver.Raw()))
			}
			return tail, fmt.Errorf("the stream after tmux's detach message (%d bytes) never held %s: %w", len(tail), strings.Join(missing, ", "), ctx.Err())
		}
	}
}

func TestMouseReportingReenabledAfterAttachDetachCycle(t *testing.T) {
	binary := buildDeckBinary(t)
	home := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	driver, err := StartScreenDriver(ctx, binary, []string{
		"DECK_HOME=" + home,
		"DECK_TMUX_SOCKET=deck_mouse_reenable_test",
		"DECK_ASCII=1", "DECK_ANIM=0", "NO_COLOR=1",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Task 026: see coalesced_keymsg_test.go's own comment on
	// killPrivateTmuxServerOnSocket -- attachAndDetach below creates a real,
	// never-killed shell session on this test's fixed private tmux socket.
	defer func() {
		if err := killPrivateTmuxServerOnSocket("deck_mouse_reenable_test"); err != nil {
			t.Logf("kill private tmux server: %v", err)
		}
	}()
	defer func() {
		if err := driver.Stop(time.Second); err != nil && !strings.Contains(err.Error(), "hung deck client") {
			t.Logf("deck exit: %v", err)
		}
	}()

	if err := driver.WaitForFrame(ctx, false, "No sessions"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(driver.Raw(), sgrMouseEnableSequence) || !strings.Contains(driver.Raw(), sgrExtModeEnableSequence) {
		t.Fatalf("deck never enabled mouse reporting at startup, so re-enable-after-attach proves nothing: %q", driver.Raw())
	}

	if err := attachAndDetach(ctx, driver, "mouse-reenable-alpha"); err != nil {
		t.Fatalf("attach and detach: %v", err)
	}

	if _, err := waitForRawAfterDetach(ctx, driver, sgrMouseEnableSequence, sgrExtModeEnableSequence); err != nil {
		t.Fatalf("deck did not re-enable SGR mouse reporting after a real tmux attach/detach cycle; a click after this point would be a dead no-op: %v", err)
	}
}

func TestMouseReportingStaysOffAfterAttachDetachWithMouseDisabled(t *testing.T) {
	binary := buildDeckBinary(t)
	home := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	driver, err := StartScreenDriver(ctx, binary, []string{
		"DECK_HOME=" + home,
		"DECK_TMUX_SOCKET=deck_mouse_reenable_off_test",
		"DECK_ASCII=1", "DECK_ANIM=0", "NO_COLOR=1",
		"DECK_MOUSE=0",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Task 026: see coalesced_keymsg_test.go's own comment on
	// killPrivateTmuxServerOnSocket -- attachAndDetach below creates a real,
	// never-killed shell session on this test's fixed private tmux socket.
	defer func() {
		if err := killPrivateTmuxServerOnSocket("deck_mouse_reenable_off_test"); err != nil {
			t.Logf("kill private tmux server: %v", err)
		}
	}()
	defer func() {
		if err := driver.Stop(time.Second); err != nil && !strings.Contains(err.Error(), "hung deck client") {
			t.Logf("deck exit: %v", err)
		}
	}()

	if err := driver.WaitForFrame(ctx, false, "No sessions"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(driver.Raw(), sgrMouseEnableSequence) || strings.Contains(driver.Raw(), sgrExtModeEnableSequence) {
		t.Fatalf("DECK_MOUSE=0 must not enable mouse reporting at startup: %q", driver.Raw())
	}

	if err := attachAndDetach(ctx, driver, "mouse-reenable-off-alpha"); err != nil {
		t.Fatalf("attach and detach: %v", err)
	}

	tail, err := rawAfterDetach(driver)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(tail, sgrMouseEnableSequence) || strings.Contains(tail, sgrExtModeEnableSequence) {
		t.Fatalf("DECK_MOUSE=0 (settings.Mouse=false) must keep mouse reporting off after an attach/detach cycle, matching the startup gate: %q", tail)
	}
}
