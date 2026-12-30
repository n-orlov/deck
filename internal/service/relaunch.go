package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/store"
)

// R543, SPEC §9.1: a lost conversation is never replaced by a blank one
// without a yes. Whether a relaunch resumes or starts blank is decided once,
// before a pane is killed or the launch lease is taken, and the launch uses
// that decision. It is made again only when what it was made on has changed.

// ErrConversationLost is wrapped by the refusal of a relaunch that would start
// a blank conversation in place of a lost one and has no yes for it.
var ErrConversationLost = errors.New("the agent no longer has this conversation: a blank one would start in its place")

// RelaunchDecision is one decision about a relaunch of one session.
type RelaunchDecision struct {
	sessionID string
	subject   relaunchSubject
	blank     bool // the adapter's Launch, not its Resume
	lost      bool // blank, in place of a used conversation
}

// relaunchSubject is what a decision is made on: the conversation id the
// relaunch would resume, the row's launch generation and the used state.
type relaunchSubject struct {
	conversationID  string
	generation      string
	freshOnce, used bool
}

func subjectOf(session store.Session) relaunchSubject {
	conversationID, freshOnce := baseResumeConversation(session)
	return relaunchSubject{conversationID: conversationID, generation: session.LaunchGeneration, freshOnce: freshOnce, used: conversationUsed(session)}
}

// holds reports whether session is still the row the decision was made on.
func (d RelaunchDecision) holds(session store.Session) bool {
	return d.sessionID == session.ID && d.subject == subjectOf(session)
}

// ConversationLostError refuses a relaunch of a lost conversation (R543).
// Decision is what was checked: a caller that gets a yes for it hands it back
// in a BlankConsent.
type ConversationLostError struct {
	Session  string // the session's name
	Decision RelaunchDecision
}

func (e *ConversationLostError) Error() string {
	return fmt.Sprintf("session %q: %v", e.Session, ErrConversationLost)
}

func (e *ConversationLostError) Unwrap() error { return ErrConversationLost }

// BlankConsent is a yes (the TUI's `y`, `-ctl`'s --fresh) to starting a lost
// conversation blank. It holds for the checked session and conversation id
// only. Started is set once such a blank start has succeeded.
type BlankConsent struct {
	Checked RelaunchDecision
	Started bool
}

// covers reports whether the yes holds for the decision.
func (c *BlankConsent) covers(d RelaunchDecision) bool {
	return c != nil && c.Checked.sessionID == d.sessionID && c.Checked.subject.conversationID == d.subject.conversationID
}

type blankConsentKey struct{}

// WithBlankConsent carries consent to the Resume or Restart run with the
// returned context.
func WithBlankConsent(ctx context.Context, consent *BlankConsent) context.Context {
	return context.WithValue(ctx, blankConsentKey{}, consent)
}

func blankConsentOf(ctx context.Context) *BlankConsent {
	consent, _ := ctx.Value(blankConsentKey{}).(*BlankConsent)
	return consent
}

// checkedDecision is the decision ctx's consent was given for, or nil.
func checkedDecision(ctx context.Context) *RelaunchDecision {
	if consent := blankConsentOf(ctx); consent != nil {
		return &consent.Checked
	}
	return nil
}

// losesConversation reports whether a relaunch loses a conversation: it starts
// blank, not by a one-shot "start fresh", a used conversation of an agent that
// takes the id deck assigns.
func losesConversation(caps agent.Caps, used, freshOnce, blank bool) bool {
	return caps.AssignsConversationID && used && !freshOnce && blank
}

// decideRelaunch decides how a relaunch of session goes from what is there
// now. A transcript it finds marks the conversation used (R542).
func (s Service) decideRelaunch(ctx context.Context, session store.Session, adapter agent.Adapter) (RelaunchDecision, error) {
	subject := subjectOf(session)
	blank := subject.freshOnce || s.relaunchFresh(session, adapter, subject.conversationID)
	if !blank {
		found, err := s.markTranscriptFound(ctx, session, adapter, subject.conversationID)
		if err != nil {
			return RelaunchDecision{}, err
		}
		subject.used = subject.used || found
	}
	lost := losesConversation(adapter.Capabilities(), subject.used, subject.freshOnce, blank)
	return RelaunchDecision{sessionID: session.ID, subject: subject, blank: blank, lost: lost}, nil
}

// relaunchDecisionTries bounds how often a row that keeps changing under
// settleRelaunch is decided again.
const relaunchDecisionTries = 5

// settleRelaunch reads the row and returns it with the decision that holds for
// it: checked when it still does, else one made again, until the row read next
// is the one it was made on. It is called right before a pane is killed, with
// nothing in between, and before the lease is taken, which itself is refused
// when the row has changed again (leaseRelaunch). A lost conversation with no yes in ctx is
// returned with a ConversationLostError.
func (s Service) settleRelaunch(ctx context.Context, sessionID string, adapter agent.Adapter, checked *RelaunchDecision) (store.Session, RelaunchDecision, error) {
	for try := 0; ; try++ {
		session, err := s.Store.GetSession(ctx, sessionID)
		if err != nil {
			return session, RelaunchDecision{}, fmt.Errorf("get session %q: %w", sessionID, err)
		}
		if checked != nil && checked.holds(session) {
			return session, *checked, refuseUnconsented(ctx, session, *checked)
		}
		if try == relaunchDecisionTries {
			return session, RelaunchDecision{}, errKeepsChanging(session)
		}
		decision, err := s.decideRelaunch(ctx, session, adapter)
		if err != nil {
			return session, RelaunchDecision{}, err
		}
		checked = &decision
	}
}

func errKeepsChanging(session store.Session) error {
	return fmt.Errorf("session %q keeps changing: nothing was launched", session.Name)
}

func refuseUnconsented(ctx context.Context, session store.Session, d RelaunchDecision) error {
	if !d.lost || blankConsentOf(ctx).covers(d) {
		return nil
	}
	return &ConversationLostError{Session: session.Name, Decision: d}
}

// completeBlankStart records the successful blank start of a lost conversation
// (R543) and tells the consent it happened.
func (s Service) completeBlankStart(ctx context.Context, sessionID, conversationID string) error {
	if err := s.Store.CompleteBlankStart(ctx, sessionID, conversationID, s.Clock.Now().UnixMilli()); err != nil {
		return fmt.Errorf("record the blank start: %w", err)
	}
	if consent := blankConsentOf(ctx); consent != nil {
		consent.Started = true
	}
	return nil
}
