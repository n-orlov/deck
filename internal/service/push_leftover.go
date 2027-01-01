package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/store"
)

// ErrUnsentRename refuses a message while the agent's input may hold a rename
// command that was typed and never submitted, and deck cannot take it out: the
// message would be glued onto it (SPEC §8 "Pushing a rename").
var ErrUnsentRename = errors.New("the agent's input may still hold an unsent rename command that deck cannot safely clear, so the message was not typed")

// holdPaneForMessage takes the pane for a message, with no rename command of
// deck's left in the composer by an attempt that ended before its Enter. With
// dialogEnds a dialog on the pane is ErrDialogOnPane at once, also when a kept
// command may be hidden under it.
func (s Service) holdPaneForMessage(ctx context.Context, sessionID string, dialogEnds bool) (func(), error) {
	owner := newHoldOwner()
	release, err := s.holdPaneAs(ctx, sessionID, owner)
	if err != nil {
		return release, err
	}
	if err := s.clearLeftover(ctx, sessionID, owner, dialogEnds); err != nil {
		release()
		return func() {}, err
	}
	return release, nil
}

// leftoverStep is what one look at the composer asks for.
type leftoverStep int

const (
	leftoverNone  leftoverStep = iota // type the message
	leftoverFlush                     // clear once, for a command not drawn yet, then type
	leftoverClear                     // clear deck's own command and look again
	leftoverWait                      // look again: nothing may be cleared or typed now
)

// leftover looks for a rename command an ended attempt left in a composer.
type leftover struct {
	pushAttempt
	// own is the command deck typed into this pane and did not submit, "" for
	// none; verb is the word every rename command of this agent begins with.
	own      string
	verb     string
	clearKey []string
	clearing bool
}

// clearLeftover empties the composer of deck's own unsent rename command. A
// draft is not touched, and one that holds a rename command refuses the
// message once the time of one send, or ctx, is over. owner holds the pane. With
// dialogEnds a dialog ends it at once, the kept command left as it is.
func (s Service) clearLeftover(ctx context.Context, sessionID, owner string, dialogEnds bool) error {
	l, ok := s.newLeftover(ctx, sessionID, owner)
	if !ok {
		return nil
	}
	screen, err := l.pin(ctx)
	l.own = l.leftCommand(ctx)
	bound := s.TMux.SendBound()
	deadline := time.Now().Add(bound)
	for polls := bound / paneWaitPoll; ; polls-- {
		if err != nil {
			return err
		}
		if done, err := l.step(ctx, screen, dialogEnds); done {
			return err
		}
		if polls <= 0 || time.Now().After(deadline) {
			return ErrUnsentRename
		}
		screen, err = l.lookAgain(ctx)
	}
}

// step does what screen asks for. done ends the clearing: the message may go
// in, or err says why not.
func (l *leftover) step(ctx context.Context, screen string, dialogEnds bool) (done bool, err error) {
	if dialogEnds && agent.DialogFocused(l.adapter, ansi.Strip(screen)) {
		return true, ErrDialogOnPane
	}
	done, err = l.act(ctx, l.judge(screen))
	if done || err != nil {
		return true, l.finish(ctx, err)
	}
	return false, nil
}

// lookAgain is look after a pause. The rename is the cause when ctx ends first.
func (l *leftover) lookAgain(ctx context.Context) (string, error) {
	if err := l.s.pause(ctx, paneWaitPoll); err != nil {
		return "", fmt.Errorf("%w: %w", ErrUnsentRename, err)
	}
	screen, err := l.look(ctx)
	if err != nil && ctx.Err() != nil {
		return "", fmt.Errorf("%w: %w", ErrUnsentRename, err)
	}
	return screen, err
}

// look reads the pane again, and whether the kept command is still deck's own: a
// person may have typed there while deck waited.
func (l *leftover) look(ctx context.Context) (string, error) {
	screen, err := l.port.Screen(ctx, l.session.Slug)
	if l.mayHold {
		l.own = l.leftCommand(ctx)
	}
	return screen, err
}

// act does what one look asked for. done lets the message in.
func (l *leftover) act(ctx context.Context, step leftoverStep) (done bool, err error) {
	switch step {
	case leftoverNone:
		return true, nil
	case leftoverWait:
		return false, nil
	}
	l.clearing = true
	return step == leftoverFlush, l.port.SendPlan(ctx, l.session.Slug, l.clearKey)
}

// finish forgets the kept command once the message may go in: it submits the
// composer, so nothing of deck's stays there. err keeps the record, and so does
// a hold on the pane that is gone.
func (l *leftover) finish(ctx context.Context, err error) error {
	if err != nil {
		return err
	}
	if err := l.keep(ctx, store.LeftCommand{}); !errors.Is(err, errOvertaken) {
		return err
	}
	return nil
}

// newLeftover reads the row afresh, the pane being held by owner. ok is false
// for a row whose agent takes no kept push, or that deck typed no rename for.
func (s Service) newLeftover(ctx context.Context, sessionID, owner string) (*leftover, bool) {
	if s.Store == nil || s.Clock == nil {
		return nil, false
	}
	session, err := s.Store.GetSession(ctx, sessionID)
	if err != nil || !mayHoldRename(session) {
		return nil, false
	}
	adapter, ok := s.pushAdapter(session)
	if !ok || !keepsDue(adapter) {
		return nil, false
	}
	l := &leftover{pushAttempt: pushAttempt{
		s: s, adapter: adapter, session: session,
		writes: store.CommandGuard{SessionID: sessionID, Owner: owner},
	}}
	return l, l.readPlans()
}

// readPlans takes from the adapter's rename plans what a leftover looks like
// and how it is cleared.
func (l *leftover) readPlans() bool {
	keys, _, command, ok := l.plan("name")
	if !ok {
		return false
	}
	l.clearKey = slices.Concat(agent.ClearComposer(l.adapter), keys[:len(keys)-1])
	l.verb = strings.Fields(command)[0]
	return true
}

// mayHoldRename reports a row whose composer may hold a rename deck typed: a
// name given to the agent and not heard back, or a push still due. The pane of
// any other row is not read for a message.
func mayHoldRename(session store.Session) bool {
	return len(session.SentNames) > 0 || session.PushDueName != ""
}

// judge says what the composer on screen asks for.
func (l *leftover) judge(screen string) leftoverStep {
	lines, ok := l.composer(screen)
	if !ok {
		// A dialog or another screen hides the composer: only an unsubmitted
		// command may be under it.
		if l.mayHold || l.clearing {
			return leftoverWait
		}
		return leftoverNone
	}
	switch l.holding(lines) {
	case agent.ComposerEmpty:
		return l.judgeEmpty()
	case agent.ComposerCommand:
		return leftoverClear
	case agent.ComposerPart:
		if l.clearing {
			return leftoverClear
		}
		return leftoverWait
	}
	if strings.Contains(strings.Join(lines, ""), l.verb) {
		return leftoverWait
	}
	return leftoverNone
}

// judgeEmpty is judge for an empty composer. An agent that is slow to draw may
// still have a command of an ended attempt to read.
func (l *leftover) judgeEmpty() leftoverStep {
	if l.clearing || l.own == "" {
		return leftoverNone
	}
	return leftoverFlush
}

// holding compares the composer with the command deck left: the whole of it,
// its beginning, or other text. With none left, only an empty composer is not
// other text.
func (l *leftover) holding(lines []string) agent.ComposerHolding {
	if l.own == "" {
		return agent.ComposerHolds(lines, "")
	}
	return agent.ComposerHolds(lines, l.own)
}
