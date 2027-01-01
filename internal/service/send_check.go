package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/tmux"
)

// What the pane says against a message, with nothing of it typed (SPEC §3.4,
// `send`).
var (
	// ErrDialogOnPane is a dialog that has the keyboard: typed text would
	// answer it.
	ErrDialogOnPane = errors.New("a dialog is on the pane")
	// ErrInputTyped is an input line that holds typed text: the message would
	// be joined to it.
	ErrInputTyped = errors.New("the input line holds typed text")
	// ErrAgentWorking is a pane that shows the agent at work once the typed
	// text a send waited for has gone.
	ErrAgentWorking = errors.New("the agent is working")
	// ErrSendExpired is a context that ended before the message was typed.
	ErrSendExpired = errors.New("the send's time ran out before the message was typed")
)

// SendChecks is what TypeMessage asks of the pane besides a dialog, which
// always ends it.
type SendChecks struct {
	// IgnoreInput types the message whatever the input line holds.
	IgnoreInput bool
	// AfterTypedText says that the send has waited for typed text to go: a
	// pane that shows the agent working is then ErrAgentWorking, its prompt
	// hook arrived or not, and one that has ended is ErrPaneEnded.
	AfterTypedText bool
	// BeforeTyping, when set, runs once the pane has been judged, the pane
	// still held, straight before the message is typed. pane is the end of the
	// capture that was judged, as a probe reads it ("" for a pane that has
	// ended): no other is taken before the message. Its error ends the send
	// with nothing typed.
	BeforeTyping func(ctx context.Context, pane string) error
}

// readyToType judges the pane and then runs checks.BeforeTyping; ctx ending
// in either is ErrSendExpired.
func (s Service) readyToType(ctx context.Context, adapter agent.Adapter, session store.Session, checks SendChecks) error {
	pane, err := s.checkPane(ctx, adapter, session, checks)
	if err := sendExpired(ctx, err); err != nil {
		return err
	}
	if checks.BeforeTyping == nil {
		return nil
	}
	return sendExpired(ctx, checks.BeforeTyping(ctx, pane))
}

// checkPane judges one capture of the held pane, straight before the message is
// typed into it, and returns its end as a probe reads it.
func (s Service) checkPane(ctx context.Context, adapter agent.Adapter, session store.Session, checks SendChecks) (string, error) {
	if adapter.Capabilities().ProbeBeforeSend {
		return s.probeDialog(ctx, adapter, session)
	}
	capture, err := s.TMux.CaptureLive(ctx, session.Slug, sendProbeLines)
	switch {
	case err != nil:
		return "", fmt.Errorf("read the pane before typing: %w", err)
	case capture.Live:
		rows := string(capture.Bytes)
		return paneTail([]byte(ansi.Strip(rows)), sendProbeLines),
			judgePane(adapter, screenRows(rows, capture.Height), capture.Width, checks)
	case checks.AfterTypedText:
		return "", ErrPaneEnded
	}
	return "", nil // the typing reports the ended pane
}

// screenRows is the visible screen, height rows, at the end of a capture that
// reaches above it, with the style left open by the rows cut off set again.
func screenRows(capture string, height int) string {
	rows := strings.SplitAfter(capture, "\n")
	if rows[len(rows)-1] == "" {
		rows = rows[:len(rows)-1]
	}
	first := max(len(rows)-height, 0)
	return openStyle(strings.Join(rows[:first], "")) + strings.Join(rows[first:], "")
}

// judgePane is checkPane's verdict on screen, the visible pane with its SGR
// sequences.
func judgePane(adapter agent.Adapter, screen string, width int, checks SendChecks) error {
	plain := ansi.Strip(screen)
	switch {
	case agent.DialogFocused(adapter, plain):
		return ErrDialogOnPane
	case !checks.IgnoreInput && agent.ReadInput(adapter, screen, width) == agent.InputTyped:
		return ErrInputTyped
	case checks.AfterTypedText && paneWorking(adapter, plain):
		return ErrAgentWorking
	}
	return nil
}

func paneWorking(adapter agent.Adapter, screen string) bool {
	status, _ := adapter.Probe(screen)
	return status == "running"
}

// sendExpired is err, what came of a step before the typing, or ErrSendExpired
// with it when ctx has ended or its deadline has passed: no message is typed
// after that.
func sendExpired(ctx context.Context, err error) error {
	switch {
	case tmux.Ended(ctx) == nil:
		return err
	case err == nil:
		return ErrSendExpired
	}
	return fmt.Errorf("%w: %w", ErrSendExpired, err)
}
