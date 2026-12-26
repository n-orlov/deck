package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/tmux"
)

// How long `-ctl answer` waits for the cursor to reach the named option and,
// after Enter, for the dialog to go, and how often it reads the pane (R522).
const (
	trustCursorWait = 2 * time.Second
	trustGoneWait   = 5 * time.Second
	trustPoll       = 50 * time.Millisecond
)

// trustReason is the waiting reason of a folder-trust dialog (R514).
const trustReason = "folder trust"

// ErrNoTrustDialog reports a pane that shows no folder-trust dialog deck can
// answer: no dialog, or one of another kind.
var ErrNoTrustDialog = errors.New("its pane shows no folder-trust dialog that can be answered")

// UnknownOptionError reports an option name that is not the whole label of an
// option on the screen.
type UnknownOptionError struct {
	Option  string
	Options []string
}

func (e *UnknownOptionError) Error() string {
	present := make([]string, len(e.Options))
	for i, option := range e.Options {
		present[i] = fmt.Sprintf("%q", option)
	}
	return fmt.Sprintf("%q is not an option of the dialog, which offers %s", e.Option, strings.Join(present, " and "))
}

// TrustPrompt is one folder-trust dialog on one pane. Every read and key goes
// to the pane identity found when it was opened, never to a pane that replaced
// it (R522).
type TrustPrompt struct {
	Options  []string
	selected int
	frame    string
	adapter  agent.Adapter
	pane     *tmux.Dispatcher
	client   tmux.Client
}

// OpenTrustPrompt reads the folder-trust dialog on the session's pane. It
// reads only. A session with no live pane is ErrNoLivePane and a pane that
// shows no such dialog is ErrNoTrustDialog.
func (s Service) OpenTrustPrompt(ctx context.Context, session store.Session) (*TrustPrompt, error) {
	adapter, ok := s.Agents.Lookup(session.Agent)
	if !ok || !agent.ReadsTrustDialog(adapter) {
		return nil, ErrNoTrustDialog
	}
	live, err := s.TMux.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list tmux sessions: %w", err)
	}
	pane, ok := livePane(live, "deck_"+session.Slug)
	if !ok || pane.Dead {
		return nil, ErrNoLivePane
	}
	dispatcher, err := tmux.NewDispatcher(ctx, s.TMux, pane.ID)
	if err != nil {
		return nil, err
	}
	p := &TrustPrompt{adapter: adapter, pane: dispatcher, client: s.TMux}
	screen, err := p.screen(ctx)
	if err != nil {
		return nil, err
	}
	dialog, ok := agent.ReadTrustDialog(adapter, screen)
	if !ok {
		return nil, ErrNoTrustDialog
	}
	p.Options, p.selected, p.frame = dialog.Options, dialog.Selected, agent.TrustDialogFrame(adapter, screen)
	return p, nil
}

// screen is the visible screen of the pane the prompt was opened on. The
// identity is verified on both sides of the capture, so the text of a pane
// that replaced it is never returned.
func (p *TrustPrompt) screen(ctx context.Context) (string, error) {
	if err := p.pane.Verify(ctx); err != nil {
		return "", fmt.Errorf("read the pane: %w", err)
	}
	body, err := p.client.CapturePane(ctx, p.pane.Target(), tmux.CaptureOptions{StartLine: "0", EndLine: "-"})
	if err != nil {
		return "", err
	}
	if err := p.pane.Verify(ctx); err != nil {
		return "", fmt.Errorf("read the pane: %w", err)
	}
	return paneTail(body, 0), nil
}

// Choose moves the cursor to the option labelled label with arrow keys, reads
// the pane again, and presses Enter only when the cursor is on that option and
// the rest of the dialog reads as it did at first. No Enter is sent on any
// error.
func (p *TrustPrompt) Choose(ctx context.Context, label string) error {
	index := slices.Index(p.Options, label)
	if index < 0 {
		return &UnknownOptionError{Option: label, Options: p.Options}
	}
	key, moves := "Down", index-p.selected
	if moves < 0 {
		key, moves = "Up", -moves
	}
	for range moves {
		if err := p.pane.SendNamedKey(ctx, key); err != nil {
			return err
		}
	}
	if err := p.awaitCursor(ctx, index); err != nil {
		return err
	}
	return p.pane.SendNamedKey(ctx, "Enter")
}

// awaitCursor reads the pane until it shows the cursor on option index. It
// rereads only while the dialog read at first is on the screen: one read that
// shows another dialog or none ends it at once, as does a pane that cannot be
// read, so a dialog that comes back is never answered.
func (p *TrustPrompt) awaitCursor(ctx context.Context, index int) error {
	for deadline := time.Now().Add(trustCursorWait); ; time.Sleep(trustPoll) {
		screen, err := p.screen(ctx)
		if err != nil {
			return err
		}
		dialog, ok := agent.ReadTrustDialog(p.adapter, screen)
		if !ok || agent.TrustDialogFrame(p.adapter, screen) != p.frame {
			return errors.New("the dialog changed: Enter was not pressed")
		}
		if dialog.Selected == index {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the cursor did not reach %q: Enter was not pressed", p.Options[index])
		}
	}
}

// Dismissed waits, after Enter, for the folder-trust dialog to go. A pane that
// ended counts as gone. One deadline of trustGoneWait bounds all of it: every
// read and liveness check still running when it passes is cancelled, and so is
// the sleep between two looks.
func (p *TrustPrompt) Dismissed(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, trustGoneWait)
	defer cancel()
	failure := fmt.Errorf("the dialog was not seen to go within %s of Enter", trustGoneWait)
	for {
		err := p.gone(ctx)
		if err == nil {
			return nil
		}
		// A look the deadline cut short says nothing: the one before it stands.
		if ctx.Err() == nil {
			failure = err
		}
		select {
		case <-ctx.Done():
			return failure
		case <-time.After(trustPoll):
		}
	}
}

// gone looks at the pane once. It is nil when the dialog is no longer there:
// the screen shows none, or it cannot be read and the pane has ended.
func (p *TrustPrompt) gone(ctx context.Context) error {
	screen, err := p.screen(ctx)
	if err != nil {
		if p.ended(ctx) {
			return nil
		}
		return err
	}
	if _, shown := agent.ReadTrustDialog(p.adapter, screen); shown {
		return fmt.Errorf("the dialog is still on the screen %s after Enter", trustGoneWait)
	}
	return nil
}

// ended reports whether the process of the pane the prompt was opened on is
// gone: the pane is absent, dead or holds another process.
func (p *TrustPrompt) ended(ctx context.Context) bool {
	live, err := p.client.List(ctx)
	if err != nil {
		return false
	}
	identity := p.pane.Identity()
	for _, session := range live {
		for _, pane := range session.Panes {
			if pane.ID == identity.PaneID {
				return pane.Dead || pane.PID != identity.PanePID
			}
		}
	}
	return true
}

// ResumeTrustedLaunch turns a row that is still waiting for folder trust into
// a starting one, which the pane probe may sample as after a launch. A status
// written since the dialog was read is kept (R522).
func (s Service) ResumeTrustedLaunch(ctx context.Context, sessionID string) error {
	if err := s.Store.UpdateSessionStatus(ctx, store.StatusUpdateInput{
		SessionID: sessionID, Status: "starting", Source: "tmux", At: s.Clock.Now().UnixMilli(),
		ExpectedStatus: "waiting", ExpectedReason: trustReason, NoEvent: true,
	}); err != nil {
		return fmt.Errorf("record the answered session as starting: %w", err)
	}
	return nil
}
