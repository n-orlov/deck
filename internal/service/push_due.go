package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/store"
)

const (
	// paneHoldTTL is how long a claim or pane lock outlives a dead owner.
	paneHoldTTL = 30 * time.Second
	// pushAttemptBound ends an attempt well inside its own hold.
	pushAttemptBound = 20 * time.Second
	// paneWaitPoll is the pause between two looks at a composer or a lock.
	paneWaitPoll = 50 * time.Millisecond
)

// keepsDue reports whether a push into this adapter is kept until it lands
// (SPEC §8, R538): deck can read what its composer holds, and can hear the
// name back.
func keepsDue(adapter agent.Adapter) bool {
	_, reads := adapter.(agent.ComposerReader)
	return reads && adapter.Capabilities().Name.ClaimsRead()
}

// pushUnsettled reports a row with a push still to hear about.
func pushUnsettled(session store.Session) bool {
	return session.PendingHarnessName != "" || session.PushDueName != ""
}

// pushKept makes the row's new name due and tries to send it at once.
func (s Service) pushKept(ctx context.Context, adapter agent.Adapter, session store.Session, pushed string) PushResult {
	reason := ""
	if session.Status == "stopped" {
		reason = "the session is stopped"
	}
	if err := s.Store.SetPushDue(ctx, session.ID, session.RenameRevision, pushed, reason); err != nil {
		return PushResult{Note: fmt.Sprintf("rename not pushed to %s: %v", session.Agent, err)}
	}
	if reason != "" {
		return heldResult(session, reason)
	}
	return s.attemptPush(ctx, session.ID, pushAttempt{adapter: adapter})
}

// retryPush is a running deck's next try at a due name: only while the row is
// idle and nothing waits for its echo. A running deck makes the try outside the
// pass (Service.Typing).
func (s Service) retryPush(ctx context.Context, session store.Session) {
	// A starting row is the startup naming's: a retry records nothing about it.
	if s.Agents == nil || session.PushDueName == "" || session.Status == "starting" {
		return
	}
	adapter, ok := s.pushAdapter(session)
	if !ok || !keepsDue(adapter) {
		return
	}
	s.Typing.start(ctx, session.ID, func(ctx context.Context) {
		s.attemptPush(ctx, session.ID, pushAttempt{adapter: adapter, retry: true})
	})
}

// dropPushSwitchedOffBy drops the due name when a session's own setting is
// turned off: nothing is sent for it.
func (s Service) dropPushSwitchedOffBy(ctx context.Context, sessionID string, adopt *bool) error {
	if adopt == nil || *adopt {
		return nil
	}
	return s.Store.DropPush(ctx, sessionID)
}

// dropSwitchedOffPush drops the due name of a row whose adoption setting is
// off, running or not.
func (s Service) dropSwitchedOffPush(ctx context.Context, session store.Session) {
	if session.PushDueName != "" && s.Store != nil && !s.adoptionOn(session) {
		_ = s.Store.DropPush(ctx, session.ID)
	}
}

// statusAllows is why the row's status does not let the attempt type now, or
// "". The rename's own try also takes a running row; a retry does not. Only the
// startup naming takes a starting row.
func (a *pushAttempt) statusAllows() string {
	if a.retry && a.session.Status != "idle" {
		return fmt.Sprintf("status is %s, not idle", a.session.Status)
	}
	return pushStatusRefusal(a.session.Status, a.launch != "")
}

// pushAttempt is one try at typing one rename revision into one pane of one
// launch generation.
type pushAttempt struct {
	s       Service
	adapter agent.Adapter
	session store.Session
	claim   store.PushClaim
	retry   bool
	// launch is the launch name of the startup naming, "" for any other try:
	// it takes a starting row, waiting for it records no refusal, and the name
	// is recorded as typed before its first key.
	launch string
	port   PanePort
	// text and submit are the plan up to its final key, and that key.
	text, submit []string
	command      string
	// prior is the row's unsubmitted command when the pane was read.
	prior store.LeftCommand
	// mayHold is that prior was typed into this pane and launch and its name not
	// heard since, whoever has typed there after deck.
	mayHold bool
	// left is the record of the command this attempt types, or found typed.
	left store.LeftCommand
	// writes is what the attempt's writes about its command check, but for the
	// time of each write.
	writes store.CommandGuard
}

// errOvertaken is a write the store refused: the attempt's claim or hold on the
// pane is gone, or the session was renamed or launched again since.
var errOvertaken = errors.New("another attempt or rename overtook this one")

// keep writes the command the row keeps as unsubmitted, while the attempt still
// may (SPEC §8).
func (a *pushAttempt) keep(ctx context.Context, left store.LeftCommand) error {
	guard := a.writes
	guard.At = a.s.Clock.Now().UnixMilli()
	kept, err := a.s.Store.SetLeftCommand(ctx, guard, left)
	if err == nil && !kept {
		return errOvertaken
	}
	return err
}

// sendable reports a due name that has a send left and none waiting.
func sendable(session store.Session) bool {
	return session.PushDueName != "" && session.PushSends < store.PushMaxSends && session.PendingHarnessName == ""
}

// attemptPush claims the row's due name and tries to send it, the way attempt
// says (its adapter, retry and launch).
func (s Service) attemptPush(ctx context.Context, sessionID string, attempt pushAttempt) PushResult {
	session, err := s.Store.GetSession(ctx, sessionID)
	if err != nil || !sendable(session) {
		return PushResult{}
	}
	if !s.adoptionOn(session) {
		_ = s.Store.DropPush(ctx, session.ID)
		return PushResult{}
	}
	attempt.s, attempt.session = s, session
	if reason := attempt.statusAllows(); reason != "" {
		return attempt.hold(ctx, reason)
	}
	ctx, cancel := context.WithTimeout(ctx, pushAttemptBound)
	defer cancel()
	now := s.Clock.Now()
	attempt.claim = store.PushClaim{
		SessionID: session.ID, Owner: newHoldOwner(), Revision: session.RenameRevision,
		At: now.UnixMilli(), Until: now.Add(paneHoldTTL).UnixMilli(),
	}
	attempt.writes = store.CommandGuard{
		SessionID: session.ID, Owner: attempt.claim.Owner,
		Claimed: true, Named: true, Revision: session.RenameRevision,
	}
	claimed, err := s.Store.ClaimPush(ctx, attempt.claim)
	if err != nil || !claimed {
		return heldResult(session, "another push or message is being typed into the pane")
	}
	defer func() {
		_ = s.Store.UnlockPane(context.WithoutCancel(ctx), session.ID, attempt.claim.Owner)
	}()
	return attempt.run(ctx)
}

// run reads the gates, types the command unless the composer holds it from an
// ended attempt, and sends the final key.
func (a *pushAttempt) run(ctx context.Context) PushResult {
	typed, reason := a.gates(ctx)
	if reason != "" {
		return a.hold(ctx, reason)
	}
	// The gates and the row are read immediately before the first key.
	if !a.current(ctx) || !a.begin(ctx, typed) {
		return PushResult{}
	}
	if !typed {
		if result, ok := a.typeCommand(ctx); !ok {
			return result
		}
	}
	if !a.current(ctx) {
		return PushResult{}
	}
	if err := a.sendSubmit(ctx); errors.Is(err, errOvertaken) {
		return PushResult{}
	} else if err != nil {
		return a.unconfirmed(ctx, fmt.Sprintf("Enter could not be sent: %v", err))
	}
	return PushResult{Sent: true, Note: "rename sent to " + a.session.Agent}
}

// plan builds the keystroke plan for name, split before its final key.
func (a *pushAttempt) plan(name string) (text, submit []string, command string, ok bool) {
	keys, ok := agent.PushName(a.adapter, agent.NamePushInput{Name: name})
	if !ok || len(keys) < 2 {
		return nil, nil, "", false
	}
	last := len(keys) - 1
	return keys[:last], keys[last:], keys[last-1], true
}

// gates reads the pane. typed reports that the composer already holds exactly
// this command from an ended attempt, so only the final key is missing. reason
// says why nothing may be sent.
func (a *pushAttempt) gates(ctx context.Context) (typed bool, reason string) {
	var ok bool
	if a.text, a.submit, a.command, ok = a.plan(a.session.PushDueName); !ok {
		return false, "the " + a.session.Agent + " adapter declined to build a rename"
	}
	screen, err := a.pin(ctx)
	if err != nil {
		return false, "the pane could not be read to check for a focused dialog"
	}
	if agent.DialogFocused(a.adapter, screen) {
		return false, "a harness dialog is focused and would swallow the keystrokes"
	}
	return a.composerGate(ctx, screen)
}

// pin holds on to the pane for the whole attempt and reads it.
func (a *pushAttempt) pin(ctx context.Context) (string, error) {
	a.port = a.s.panePort()
	if pinner, ok := a.port.(panePinner); ok {
		port, err := pinner.Pin(ctx, a.session.Slug)
		if err != nil {
			return "", err
		}
		a.port = port
	}
	return a.port.Screen(ctx, a.session.Slug)
}

// composerGate lets an attempt into an empty composer, or one that holds the
// command an ended attempt of deck's typed there and never submitted. Any other
// text is a draft, also one that reads like a command deck sent before, or like
// the one it left when a person has typed there since: it is never touched.
func (a *pushAttempt) composerGate(ctx context.Context, screen string) (typed bool, reason string) {
	notReady := "the " + a.session.Agent + " prompt is not ready for typed text"
	lines, ok := a.composer(screen)
	if !ok {
		return false, notReady
	}
	left := a.leftCommand(ctx)
	a.forgetIfGone(ctx, lines)
	if agent.ComposerHolds(lines, a.command) == agent.ComposerEmpty {
		if ready, gated := agent.PromptReady(a.adapter, screen); gated && !ready {
			return false, notReady
		}
		return false, ""
	}
	if left != "" && agent.ComposerHolds(lines, left) == agent.ComposerCommand {
		if left == a.command {
			return true, ""
		}
		a.text = slices.Concat(agent.ClearComposer(a.adapter), a.text)
		return false, ""
	}
	if agent.ComposerHolds(lines, a.command) == agent.ComposerCommand {
		// It may be deck's own, but a person has typed there since: theirs to send.
		return false, notReady + ": it holds this rename as unsent text; send it or clear it there"
	}
	return false, notReady + ": it holds unsent text"
}

// composer is what the composer of the attempt's pane holds on screen.
func (a *pushAttempt) composer(screen string) ([]string, bool) {
	return agent.ReadComposer(a.adapter.(agent.ComposerReader), screen, paneWidth(a.port))
}

// leftCommand is the command an ended attempt of deck's left unsubmitted in the
// attempt's pane of this launch, "" for none. One whose name the agent reports
// was submitted since, and one in a pane a person may have typed into since may
// have been cleared and typed again: the same text is then theirs. It is read after
// the screen it is compared with. The sent names alone say nothing about the
// composer.
func (a *pushAttempt) leftCommand(ctx context.Context) string {
	fresh, err := a.s.Store.GetSession(ctx, a.session.ID)
	if err != nil {
		return ""
	}
	a.prior = fresh.LeftCommand
	left := a.prior
	a.mayHold = left.Command != "" && left.Pane == paneID(a.port) && left.Generation == fresh.LaunchGeneration &&
		!a.s.observedName(ctx, fresh, NameHint{}, left.Name)
	if !a.mayHold || !a.untouched(ctx, left) {
		return ""
	}
	return left.Command
}

// untouched reports that no person can have typed into the attempt's pane since
// deck typed left there. What cannot be read is not proof.
func (a *pushAttempt) untouched(ctx context.Context, left store.LeftCommand) bool {
	input, now := lastInput(ctx, a.port)
	return now != 0 && left.Untouched(input.Last, input.Record)
}

// forgetIfGone drops the record of a command that a composer, empty or with
// other text, no longer holds as deck typed it: whoever types it again, or takes
// the other text out again, is not deck.
func (a *pushAttempt) forgetIfGone(ctx context.Context, lines []string) {
	command := a.prior.Command
	if command == "" || !gone(lines, command) {
		return
	}
	a.prior = store.LeftCommand{}
	_ = a.keep(ctx, a.prior)
}

// gone reports a composer that holds neither command nor its beginning.
func gone(lines []string, command string) bool {
	holding := agent.ComposerHolds(lines, command)
	return holding == agent.ComposerEmpty || holding == agent.ComposerOther
}

// noteCommand makes the record of the attempt's command as unsubmitted, right
// before it is typed. One found typed keeps the record it was left with.
func (a *pushAttempt) noteCommand(ctx context.Context, typed bool) {
	if typed {
		a.left = a.prior
		return
	}
	input, now := lastInput(ctx, a.port)
	a.left = store.LeftCommand{
		Command: a.command, Name: sentForm(a.adapter, a.session.PushDueName),
		Pane: paneID(a.port), Generation: a.session.LaunchGeneration,
		TypedAt: now, InputRecord: input.Record,
	}
}

// sendSubmit sends the final key. The command stops being a leftover before the
// key goes out, so a deck that dies here never sends it a second one; it is one
// again when the key does not go out. That first write is the last check before
// the key: refused, no Enter is sent.
func (a *pushAttempt) sendSubmit(ctx context.Context) error {
	if err := a.keep(ctx, store.LeftCommand{}); err != nil {
		return err
	}
	err := a.port.SendPlan(ctx, a.session.Slug, a.submit)
	if err != nil {
		_ = a.keep(context.WithoutCancel(ctx), a.left)
	}
	return err
}

// current reports that the row is still the one the attempt was claimed for:
// the same rename, the same launch, the claim not taken over, still to be
// pushed and able to take keys.
func (a *pushAttempt) current(ctx context.Context) bool {
	fresh, same := a.sameRow(ctx)
	if !same || fresh.PushDueName == "" {
		return false
	}
	held, err := a.s.Store.PushClaimHeld(ctx, a.claim)
	return err == nil && held && a.s.adoptionOn(fresh)
}

// sameRow reads the row again and reports whether it still has the attempt's
// rename and launch, and a live agent.
func (a *pushAttempt) sameRow(ctx context.Context) (store.Session, bool) {
	fresh, err := a.s.Store.GetSession(ctx, a.session.ID)
	return fresh, err == nil && fresh.RenameRevision == a.session.RenameRevision &&
		fresh.LaunchGeneration == a.session.LaunchGeneration && !rowIsTerminal(fresh)
}

// send is what the attempt records about its send before the first key, and
// takes back when no key got to the pane.
func (a *pushAttempt) send(typed bool) store.PushSend {
	send := store.PushSend{
		PushClaim:    a.claim,
		Conversation: a.session.ConversationID,
		SentName:     sentForm(a.adapter, a.session.PushDueName),
		Stands:       typed,
		Left:         a.left,
		Prior:        a.prior,
	}
	if a.launch != "" {
		send.LaunchKind, send.LaunchName = EventHarnessNameSent, a.launch
	}
	send.At = a.s.Clock.Now().UnixMilli()
	return send
}

// begin counts the send and records the name as sent, before any key goes out,
// if the claim is still good then. A command typed by an ended attempt may have
// its sent name still waiting, which then stands for this send too.
func (a *pushAttempt) begin(ctx context.Context, typed bool) bool {
	a.noteCommand(ctx, typed)
	began, err := a.s.Store.BeginPushSend(ctx, a.send(typed))
	return err == nil && began
}

// typeCommand types the command and waits until the composer holds exactly it.
// ok is false when the attempt ends there.
func (a *pushAttempt) typeCommand(ctx context.Context) (PushResult, bool) {
	reached, reason := a.typeText(ctx)
	if !reached {
		// Nothing was sent: the send and the sent name are taken back.
		keep := context.WithoutCancel(ctx)
		_ = a.s.Store.CancelPushSend(keep, a.send(false))
		return a.hold(keep, reason), false
	}
	if reason != "" {
		return a.unconfirmed(ctx, reason), false
	}
	return PushResult{}, true
}

// typeText types the command, holds the adapter's gap and waits until the
// composer holds exactly the command. reached is false when no key got to the
// pane; reason says why Enter may not follow, "" when it may.
func (a *pushAttempt) typeText(ctx context.Context) (reached bool, reason string) {
	if err := a.port.SendPlan(ctx, a.session.Slug, a.text); err != nil {
		return false, fmt.Sprintf("the keystrokes could not be sent: %v", err)
	}
	if gap := agent.PushGap(a.adapter); gap > 0 {
		if err := a.s.pause(ctx, gap); err != nil {
			return true, "the attempt ran out of time before Enter"
		}
	}
	return true, a.awaitCommand(ctx)
}

// awaitCommand waits, within the time one send has, until the composer holds
// exactly the typed command. It returns why it never did.
func (a *pushAttempt) awaitCommand(ctx context.Context) string {
	bound := a.s.TMux.SendBound()
	ctx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	for polls := bound / paneWaitPoll; ; polls-- {
		screen, err := a.port.Screen(ctx, a.session.Slug)
		if err != nil {
			return "the pane could not be read before Enter"
		}
		if agent.DialogFocused(a.adapter, screen) {
			return "a harness dialog appeared before Enter"
		}
		holding := a.holding(screen)
		if holding == agent.ComposerCommand {
			return ""
		}
		if holding == agent.ComposerOther {
			// A person types there: what stays is no longer deck's command alone.
			_ = a.keep(ctx, store.LeftCommand{})
			return "the input line changed before Enter"
		}
		if polls <= 0 || a.s.pause(ctx, paneWaitPoll) != nil {
			return "the prompt did not show the typed command in time"
		}
	}
}

// holding is how the composer on screen compares with the typed command; one
// that is not drawn yet holds nothing so far.
func (a *pushAttempt) holding(screen string) agent.ComposerHolding {
	lines, ok := a.composer(screen)
	if !ok {
		return agent.ComposerEmpty
	}
	return agent.ComposerHolds(lines, a.command)
}

func (a *pushAttempt) outcome(reason, kind string) store.PushOutcome {
	return store.PushOutcome{
		SessionID: a.session.ID, Revision: a.session.RenameRevision, Owner: a.claim.Owner,
		Reason: reason, Kind: kind, At: a.s.Clock.Now().UnixMilli(),
	}
}

// hold leaves the name due with nothing sent. The startup naming waits for its
// prompt without a refusal event.
func (a *pushAttempt) hold(ctx context.Context, reason string) PushResult {
	if a.launch != "" {
		_ = a.s.Store.SetPushDue(context.WithoutCancel(ctx), a.session.ID, a.session.RenameRevision, a.session.PushDueName, reason)
		return PushResult{Note: reason}
	}
	_ = a.s.Store.HoldPush(context.WithoutCancel(ctx), a.outcome(reason, EventHarnessRenameRefused))
	return heldResult(a.session, reason)
}

// unconfirmed ends a send that got no final key.
func (a *pushAttempt) unconfirmed(ctx context.Context, reason string) PushResult {
	ctx = context.WithoutCancel(ctx)
	_ = a.s.Store.EndUnconfirmedPush(ctx, a.outcome(reason, EventHarnessRenameFailed))
	if fresh, err := a.s.Store.GetSession(ctx, a.session.ID); err == nil && fresh.PushSends >= store.PushMaxSends {
		return PushResult{Note: fmt.Sprintf("rename of %s in %s failed: %s; deck gave up", a.session.Name, a.session.Agent, reason)}
	}
	return PushResult{Note: fmt.Sprintf("rename not confirmed by %s: %s; deck will try again", a.session.Agent, reason)}
}

func heldResult(session store.Session, reason string) PushResult {
	return PushResult{Note: fmt.Sprintf("rename not pushed to %s: %s; deck will try again", session.Agent, reason)}
}

// settleDuePush ends a due push the agent has reported, else ends a send that
// waited too long for it or whose row stopped.
func (s Service) settleDuePush(ctx context.Context, session store.Session, hint NameHint) {
	if s.observedName(ctx, session, hint, session.PushDueName) {
		_ = s.Store.EndPush(ctx, session.ID, session.PushDueName)
		return
	}
	if session.PendingHarnessName == "" {
		return
	}
	now := s.Clock.Now().UnixMilli()
	reason := fmt.Sprintf("%s did not report the name %q within %s", session.Agent, session.PushDueName, pushConfirmTimeout)
	if rowIsTerminal(session) {
		reason = fmt.Sprintf("the session stopped before %s reported the name %q", session.Agent, session.PushDueName)
	} else if now-session.PendingHarnessNameAt < pushConfirmTimeout.Milliseconds() {
		return
	}
	_ = s.Store.EndUnconfirmedPush(ctx, store.PushOutcome{
		SessionID: session.ID, Revision: session.RenameRevision, Reason: reason, Kind: EventHarnessRenameFailed, At: now,
	})
}

// newHoldOwner names one claim or lock, so that only its taker gives it back.
func newHoldOwner() string {
	token := make([]byte, 8)
	_, _ = rand.Read(token)
	return fmt.Sprintf("%d-%s", os.Getpid(), hex.EncodeToString(token))
}

// holdPane takes the session's pane for a message delivery, waiting while a
// rename is typed into it, also from another process (SPEC §8, R538). The
// returned func gives it back. A session the store does not hold has no lock.
func (s Service) holdPane(ctx context.Context, sessionID string) (func(), error) {
	return s.holdPaneAs(ctx, sessionID, newHoldOwner())
}

// holdPaneAs is holdPane for a caller that writes under its hold, as owner.
func (s Service) holdPaneAs(ctx context.Context, sessionID, owner string) (func(), error) {
	none := func() {}
	if s.Store == nil || s.Clock == nil {
		return none, nil
	}
	if _, err := s.Store.GetSession(ctx, sessionID); err != nil {
		return none, nil
	}
	if err := s.awaitPane(ctx, sessionID, owner); err != nil {
		return none, err
	}
	return func() { _ = s.Store.UnlockPane(context.WithoutCancel(ctx), sessionID, owner) }, nil
}

// awaitPane takes the pane lock for owner once it is free. Every hold expires
// within its TTL, so a longer wait means a stopped clock or a pane that is
// taken again and again.
func (s Service) awaitPane(ctx context.Context, sessionID, owner string) error {
	deadline := time.Now().Add(paneHoldTTL + pushAttemptBound)
	for {
		now := s.Clock.Now()
		locked, err := s.Store.LockPane(ctx, sessionID, owner, now.UnixMilli(), now.Add(paneHoldTTL).UnixMilli())
		if err != nil || locked {
			return err
		}
		if time.Now().After(deadline) {
			return errors.New("the pane stayed busy with another delivery")
		}
		if err := s.pause(ctx, paneWaitPoll); err != nil {
			return err
		}
	}
}
