package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/charmbracelet/x/ansi"

	"github.com/n-orlov/deck/internal/agent"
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
}

// checkPane judges one capture of the held pane, straight before the message is
// typed into it.
func (s Service) checkPane(ctx context.Context, adapter agent.Adapter, slug string, checks SendChecks) error {
	capture, err := s.TMux.CapturePreview(ctx, slug)
	switch {
	case err != nil:
		return fmt.Errorf("read the pane before typing: %w", err)
	case capture.Live:
		return judgePane(adapter, string(capture.Bytes), capture.Width, checks)
	case checks.AfterTypedText:
		return ErrPaneEnded
	}
	return nil // the typing reports the ended pane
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

// sendExpired marks err, met before the message was typed, as ErrSendExpired
// when ctx has ended.
func sendExpired(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("%w: %w", ErrSendExpired, err)
	}
	return err
}
