package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/store"
)

// EventHarnessNameSent records that deck typed a user row's name into a
// harness that takes it only through the keyboard (LaunchName=
// sendkeys_after_ready). Its reason is the name, so a launch whose name changed
// while the row was stopped sends the new one and a relaunch with the same
// name does not type it again.
const EventHarnessNameSent = "harness_name_sent"

// applyLaunchName types a user row's name into a fresh harness once its prompt
// is ready (SPEC §8.2). It runs on the reconcile tick, so readiness is the
// probe's reading of the screen on this tick and never a startup delay: a
// screen that is not ready (a modal, a banner, a working turn) just waits for
// the next tick. Only a starting row is considered, so a harness that is
// already past its first prompt is never typed into by this path. The attempt
// is recorded once, before it is made, and never repeated. A running deck makes
// it outside the pass (Service.Typing).
func (s Service) applyLaunchName(ctx context.Context, session store.Session) {
	if _, _, ok := s.launchSendTarget(session); !ok {
		return
	}
	s.Typing.start(ctx, session.ID, func(ctx context.Context) { _ = s.tryLaunchName(ctx, session) })
}

// launchAttempt is one try at typing a launch name: done means nothing is left
// to try for this row (sent, already sent, not applicable or failed), and note
// says why a try was refused or failed.
type launchAttempt struct {
	done bool
	sent bool
	note string
}

// tryLaunchName is applyLaunchName reporting what happened. The marker is
// claimed in one statement, so a TUI tick and a detached applier racing for
// the same row type the name once between them.
func (s Service) tryLaunchName(ctx context.Context, session store.Session) launchAttempt {
	adapter, name, ok := s.launchSendTarget(session)
	if !ok {
		return launchAttempt{done: true}
	}
	if s.adoptionOn(session) {
		return s.keptLaunchName(ctx, adapter, session, name)
	}
	return s.typeLaunchName(ctx, adapter, session, name)
}

// typeLaunchName types a launch name once, keeping nothing: the startup naming
// with adoption off. It reads the pane as a kept push does (SPEC §8, R538): the
// gates before its first key, and exactly its command in the composer of the
// same pane before Enter.
func (s Service) typeLaunchName(ctx context.Context, adapter agent.Adapter, session store.Session, name string) launchAttempt {
	if sent, found, err := s.Store.LastSessionEventReason(ctx, session.ID, EventHarnessNameSent); err != nil || (found && sent == name) {
		return launchAttempt{done: true}
	}
	pushed, ok := agent.SanitisePushName(session.Agent, name)
	if !ok {
		return launchAttempt{done: true}
	}
	ctx, cancel := context.WithTimeout(ctx, pushAttemptBound)
	defer cancel()
	owner, now := newHoldOwner(), s.Clock.Now()
	locked, err := s.Store.LockPane(ctx, session.ID, owner, now.UnixMilli(), now.Add(paneHoldTTL).UnixMilli())
	if err != nil || !locked {
		return launchAttempt{note: "another push or message is being typed into the pane"}
	}
	defer func() { _ = s.Store.UnlockPane(context.WithoutCancel(ctx), session.ID, owner) }()
	// The name is due only for this one try, never on the row.
	session.PushDueName = pushed
	attempt := &pushAttempt{s: s, adapter: adapter, session: session, launch: name, writes: store.CommandGuard{
		SessionID: session.ID, Owner: owner, Named: true, Revision: session.RenameRevision,
		Launched: true, Generation: session.LaunchGeneration,
	}}
	return attempt.runOnce(ctx)
}

// runOnce is run for a launch name that is not kept: a try that ends after its
// first key is a harness_rename_failed event, and is not made again.
func (a *pushAttempt) runOnce(ctx context.Context) launchAttempt {
	typed, reason := a.gates(ctx)
	if reason != "" {
		return launchAttempt{note: reason}
	}
	if _, same := a.sameRow(ctx); !same {
		return launchAttempt{note: "the session changed before the name was typed"}
	}
	// The attempt is recorded before the keystrokes go out: a tick that fires
	// between the text and its Enter must find the marker.
	claimed, err := a.s.Store.ClaimSessionEvent(ctx, a.session.ID, EventHarnessNameSent, a.launch, a.s.Clock.Now().UnixMilli())
	if err != nil || !claimed {
		return launchAttempt{done: err == nil}
	}
	// A pushed name is a sent one before any key goes out, so a fast echo is
	// never taken for a rename typed in the agent.
	a.s.noteSentName(ctx, a.adapter, a.session.ID, a.session.PushDueName)
	if reason := a.submitOnce(ctx, typed); reason != "" {
		return launchAttempt{done: true, note: a.s.failPush(context.WithoutCancel(ctx), a.session, reason).Note}
	}
	a.s.markPending(ctx, a.adapter, a.session, a.session.PushDueName)
	return launchAttempt{done: true, sent: true, note: "rename sent to " + a.session.Agent}
}

// submitOnce types the command unless the composer holds it, and sends Enter.
// It returns why the final key did not go out.
func (a *pushAttempt) submitOnce(ctx context.Context, typed bool) string {
	a.noteCommand(ctx, typed)
	if !typed {
		if err := a.keep(ctx, a.left); err != nil {
			a.s.forgetSentName(context.WithoutCancel(ctx), a.adapter, a.session.ID, a.session.PushDueName)
			return fmt.Sprintf("the keystrokes could not be recorded: %v", err)
		}
		reached, reason := a.typeText(ctx)
		if !reached {
			a.s.forgetSentName(context.WithoutCancel(ctx), a.adapter, a.session.ID, a.session.PushDueName)
			_ = a.keep(context.WithoutCancel(ctx), a.prior)
		}
		if reason != "" {
			return reason
		}
	}
	if _, same := a.sameRow(ctx); !same {
		return "the session changed before Enter"
	}
	if err := a.sendSubmit(ctx); err != nil {
		return fmt.Sprintf("Enter could not be sent: %v", err)
	}
	return ""
}

// keptLaunchName is the startup naming of a push that is kept until it lands:
// typing the launch name is the first of its rename's sends (R538). Only that
// first send goes into a starting row; a running deck's retry makes the others
// once the row is idle.
func (s Service) keptLaunchName(ctx context.Context, adapter agent.Adapter, session store.Session, name string) launchAttempt {
	pushed, ok := agent.SanitisePushName(session.Agent, name)
	if !ok || session.PushSends > 0 || session.PendingHarnessName != "" {
		return launchAttempt{done: true}
	}
	if session.PushDueName == "" {
		if err := s.keepLaunchName(ctx, session, pushed, name, ""); err != nil {
			return launchAttempt{note: err.Error()}
		}
	}
	result := s.attemptPush(ctx, session.ID, pushAttempt{adapter: adapter, launch: name})
	fresh, err := s.Store.GetSession(ctx, session.ID)
	done := err == nil && (fresh.PushSends > 0 || fresh.PushDueName == "")
	return launchAttempt{done: done, sent: result.Sent, note: result.Note}
}

// keepLaunchName makes a launch name due, unless a push is due already or the
// name was typed before. pushed is name as its harness takes it.
func (s Service) keepLaunchName(ctx context.Context, session store.Session, pushed, name, reason string) error {
	return s.Store.SetLaunchPushDue(ctx, store.LaunchPush{
		SessionID: session.ID, Revision: session.RenameRevision, Name: pushed,
		Kind: EventHarnessNameSent, Typed: name, Reason: reason,
	})
}

// ApplyLaunchNameWhenReady is the startup naming of a session no running deck
// is ticking (a detached `deck new`): it makes the same readiness-gated
// attempt applyLaunchName makes on a tick, every poll, until the name is typed,
// the row is past starting or gone, or wait runs out. A name that could not be
// typed is reported by RecordLaunchNameFailure; the error returned says why.
func (s Service) ApplyLaunchNameWhenReady(ctx context.Context, sessionID string, wait, poll time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	note := "the prompt never became ready"
	for {
		session, err := s.Store.GetSession(ctx, sessionID)
		if err != nil {
			return err
		}
		attempt := s.tryLaunchName(ctx, session)
		if attempt.done {
			return launchAttemptError(attempt)
		}
		if attempt.note != "" {
			note = attempt.note
		}
		if s.pause(ctx, poll) != nil {
			break
		}
	}
	_ = s.RecordLaunchNameFailure(context.WithoutCancel(ctx), sessionID, note)
	return fmt.Errorf("launch name not sent: %s", note)
}

// RecordLaunchNameFailure puts a launch name of which nothing could be sent to
// its harness on the row (SPEC §8.2). A name that is kept stays due with the
// reason and records no event: only its third unconfirmed send fails (R538).
// Any other is a harness_rename_failed event. A row with no name to type has
// nothing to report. Deck's name is left alone.
func (s Service) RecordLaunchNameFailure(ctx context.Context, sessionID, reason string) error {
	session, err := s.Store.GetSession(ctx, sessionID)
	if err != nil {
		return err
	}
	_, name, ok := s.typedLaunchName(session)
	if !ok {
		return nil
	}
	if pushed, ok := agent.SanitisePushName(session.Agent, name); ok && s.adoptionOn(session) {
		return s.keepLaunchName(ctx, session, pushed, name, reason)
	}
	return s.Store.RecordSessionEvent(ctx, sessionID, EventHarnessRenameFailed, "launch name not sent: "+reason, s.Clock.Now().UnixMilli())
}

func launchAttemptError(a launchAttempt) error {
	if a.sent || a.note == "" {
		return nil
	}
	return errors.New(a.note)
}

// NeedsLaunchNameApply reports whether a freshly created row's name has to be
// typed into its harness once ready, so a caller with no tick can start the
// detached applier.
func (s Service) NeedsLaunchNameApply(session store.Session) bool {
	_, _, ok := s.launchSendTarget(session)
	return ok
}

// launchSendTarget is the adapter and name a launch-time keystroke rename
// applies to now, or ok=false for any row it does not.
func (s Service) launchSendTarget(session store.Session) (agent.Adapter, string, bool) {
	if !s.launchSendEligible(session) {
		return nil, "", false
	}
	return s.typedLaunchName(session)
}

// typedLaunchName is the adapter and name of a row whose harness takes its
// launch name only through the keyboard, whatever the row's status.
func (s Service) typedLaunchName(session store.Session) (agent.Adapter, string, bool) {
	name := launchName(session)
	adapter, ok := s.Agents.Lookup(session.Agent)
	if name == "" || !ok {
		return nil, "", false
	}
	caps := adapter.Capabilities().Name
	// A composer deck cannot read could not be checked before Enter.
	if caps.LaunchName != agent.NameLaunchSendKeysAfterReady || !caps.ClaimsPush() || !keepsDue(adapter) {
		return nil, "", false
	}
	return adapter, name, true
}

// launchSendEligible is the row-level part: an agent row still starting, with
// the service wired to look at it.
func (s Service) launchSendEligible(session store.Session) bool {
	if s.Store == nil || s.Clock == nil || s.Agents == nil {
		return false
	}
	return session.Agent != "shell" && session.Status == "starting" && !rowIsTerminal(session)
}
