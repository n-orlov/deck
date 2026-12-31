package service

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/store"
)

// ErrUnsentRename refuses a message while the agent's input may hold a rename
// command that was typed and never submitted, and deck cannot take it out: the
// message would be glued onto it (SPEC §8 "Pushing a rename").
var ErrUnsentRename = errors.New("the agent's input may still hold an unsent rename command that deck cannot safely clear, so the message was not typed")

// holdPaneForMessage takes the pane for a message, with no rename command of
// deck's left in the composer by an attempt that ended before its Enter.
func (s Service) holdPaneForMessage(ctx context.Context, sessionID string) (func(), error) {
	release, err := s.holdPane(ctx, sessionID)
	if err != nil {
		return release, err
	}
	if err := s.clearLeftover(ctx, sessionID); err != nil {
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
	// own are the commands deck typed and has not heard back; verb is the word
	// every rename command of this agent begins with.
	own      []string
	verb     string
	clearKey []string
	// ended reports a push whose last attempt was not confirmed.
	ended    bool
	clearing bool
}

// clearLeftover empties the composer of deck's own unsent rename command. A
// draft is not touched, and one that holds a rename command refuses the
// message once the time of one send is over.
func (s Service) clearLeftover(ctx context.Context, sessionID string) error {
	l, ok := s.newLeftover(ctx, sessionID)
	if !ok {
		return nil
	}
	screen, err := l.pin(ctx)
	bound := s.TMux.SendBound()
	deadline := time.Now().Add(bound)
	for polls := bound / paneWaitPoll; ; polls-- {
		if err != nil {
			return err
		}
		done, actErr := l.act(ctx, l.judge(screen))
		if done || actErr != nil {
			return actErr
		}
		if polls <= 0 || time.Now().After(deadline) {
			return ErrUnsentRename
		}
		if err := s.pause(ctx, paneWaitPoll); err != nil {
			return err
		}
		screen, err = l.port.Screen(ctx, l.session.Slug)
	}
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

// newLeftover reads the row afresh, the pane being held. ok is false for a row
// whose agent takes no kept push, or that deck typed no rename for.
func (s Service) newLeftover(ctx context.Context, sessionID string) (*leftover, bool) {
	if s.Store == nil {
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
	l := &leftover{
		pushAttempt: pushAttempt{s: s, adapter: adapter, session: session},
		ended:       session.PushSends > 0 && session.PendingHarnessName == "",
	}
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
	for _, name := range l.session.SentNames {
		if _, _, command, ok := l.plan(name); ok {
			l.own = append(l.own, command)
		}
	}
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
		// A dialog or another screen hides the composer: only a row with an
		// ended attempt may have a command under it.
		if l.ended || l.clearing {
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
	if l.clearing || (len(l.own) == 0 && !l.ended) {
		return leftoverNone
	}
	return leftoverFlush
}

// holding compares the composer with every command deck typed: the whole of
// one, else the beginning of one, else other text.
func (l *leftover) holding(lines []string) agent.ComposerHolding {
	found := agent.ComposerHolds(lines, "")
	for _, command := range l.own {
		holds := agent.ComposerHolds(lines, command)
		if holds == agent.ComposerCommand {
			return holds
		}
		if holds == agent.ComposerPart {
			found = holds
		}
	}
	return found
}
