package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
)

// The ways the turn of a sent message ends besides wait's own outcomes: the
// session it was typed into is not there any more. Both are reported as
// `stopped`.
const (
	turnGone       = "gone"
	turnRelaunched = "relaunched"
)

// sentTurn judges the turn of the message `send --wait-turn` typed, from what
// followed its boundary only (SPEC §3.4).
type sentTurn struct {
	boundary service.TurnBoundary
	adapter  agent.Adapter
	// workedAt is the millisecond of the latest sign of the agent at work by a
	// probe, 0 for none.
	workedAt int64
	// replied is set once the transcript held a new assistant record.
	replied bool
	// begun is set once anything showed that the new turn has begun.
	begun bool
	// clean is set once a sample did not show the error of the boundary.
	clean bool
	// oldError is the status episode in which a probe, by whatever process,
	// stored the error of the boundary once more: the zero one for none.
	oldError store.StatusEpisode
}

// recorded judges the row and the events: the outcome, "" while they give none.
func (t *sentTurn) recorded(row store.Session, events store.TurnSince) string {
	t.noteSigns(row, events)
	if outcome := t.sessionEnded(row, events); outcome != "" {
		return outcome
	}
	switch {
	case events.Outcome != "" && !t.movedOn(row, events):
		return events.Outcome
	case events.Ended && row.Status == "idle":
		return "idle"
	}
	return t.verdictOfRow(row)
}

// sessionEnded is the outcome of a session the turn cannot go on in. A hook
// that said the session ended counts also when the pane has not gone yet, and
// liveness has taken the row's `stopped` back.
func (t *sentTurn) sessionEnded(row store.Session, events store.TurnSince) string {
	switch {
	case row.LaunchGeneration != t.boundary.LaunchGeneration:
		return turnRelaunched
	case row.Status == "stopped" || events.Stopped:
		return "stopped"
	case row.PaneExitStatus != nil:
		return "error"
	}
	return ""
}

// tookStatus reports that the row took its status after the boundary: it is
// neither the one that stood there, whatever its millisecond, nor one dated
// before.
func (t *sentTurn) tookStatus(row store.Session) bool {
	return row.StatusSeq != t.boundary.StatusSeq && row.StatusAt >= t.boundary.At
}

// movedOn reports that the row took a later status than the event that gives
// the turn an outcome, so that event does not end it: the question was
// answered, say. The status of the boundary is no later one, whatever its
// millisecond: a clock set back since leaves it dated after the event.
func (t *sentTurn) movedOn(row store.Session, events store.TurnSince) bool {
	return row.StatusSeq != t.boundary.StatusSeq && row.StatusAt > events.At
}

// verdictOfRow is a `waiting` or `error` the row took after the boundary,
// with or without an event, from whatever process: another one (a TUI, a
// `wait`) may have sampled what the pane no longer shows to this one.
func (t *sentTurn) verdictOfRow(row store.Session) string {
	if !t.tookStatus(row) {
		return ""
	}
	switch {
	case row.Status == "waiting":
		return "waiting"
	case row.Status == "error" && row.StatusSource == "probe":
		return t.probedError(row)
	case row.Status == "error":
		return "error"
	}
	return ""
}

// probedError is an error a probe stored on the row after the boundary. It is
// judged as a sample is, and one that was the error of the boundary when it was
// stored stays that, whatever sign of the turn follows it.
func (t *sentTurn) probedError(row store.Session) string {
	if t.oldError == row.Episode() {
		return ""
	}
	outcome := t.sampledError(row.StatusReason)
	if outcome == "" {
		t.oldError = row.Episode()
	}
	return outcome
}

// noteSigns remembers what the row and the events say of the turn having begun.
func (t *sentTurn) noteSigns(row store.Session, events store.TurnSince) {
	t.workedAt = max(t.workedAt, events.RanAt)
	running := row.Status == "running" && t.tookStatus(row)
	if running && row.StatusSource == "probe" {
		t.workedAt = max(t.workedAt, row.StatusAt)
	}
	t.begun = t.begun || running || events.Prompted || events.Ended || events.RanAt > 0
}

// sampled judges one sample of the pane taken after the boundary.
func (t *sentTurn) sampled(sample service.PaneSample) string {
	if sample.Status == "waiting" || agent.DialogFocused(t.adapter, sample.Screen) {
		return "waiting"
	}
	if sample.Status == "error" {
		return t.sampledError(sample.Reason)
	}
	t.clean = true
	if t.oldError.At > sample.At { // stored after this sample did not show it
		t.oldError = store.StatusEpisode{}
	}
	switch sample.Status {
	case "running":
		t.workedAt, t.begun = max(t.workedAt, sample.At), true
	case "idle":
		return t.sampledIdle(sample.At)
	}
	return ""
}

// sampledError is an error on the pane. The one the pane showed at the boundary
// counts only after a sign of the new turn, or after a sample without it.
func (t *sentTurn) sampledError(reason string) string {
	if reason == t.boundary.PaneError && !t.begun && !t.clean {
		return ""
	}
	return "error"
}

// sampledIdle ends the turn on an idle pane that follows the agent at work or a
// new reply. An idle pane alone is one whose turn has not begun.
func (t *sentTurn) sampledIdle(at int64) string {
	if t.replied || (t.workedAt > 0 && at > t.workedAt) {
		return "idle"
	}
	return ""
}

// ctlTurnLooked runs after each look of `send --wait-turn` that did not end the
// wait, with the sample the look took (nil: none); tests substitute it to
// change what the next look meets.
var ctlTurnLooked = func(*service.PaneSample) {}

// untilSentTurnEnds watches the session until the turn of the message just
// typed into it ends: idle, waiting, stopped or error, gone or relaunched, or
// timeout once the waiter's deadline has passed.
func (w *ctlWaiter) untilSentTurnEnds(row store.Session, turn *sentTurn) (store.Session, string, error) {
	ctx, cancel := w.context()
	defer cancel()
	sample, err := w.watchTurn(ctx, row.ID)
	if w.expired(ctx) {
		return row, "timeout", nil
	}
	if err != nil {
		return row, "", err
	}
	for {
		*sample = nil
		next, outcome, err := w.lookAtTurn(ctx, row, turn, sample)
		if w.expired(ctx) {
			return row, "timeout", nil
		}
		if err != nil || outcome != "" {
			return next, outcome, err
		}
		row = next
		ctlTurnLooked(*sample)
		pause, expired := w.pause()
		if expired {
			return row, "timeout", nil
		}
		time.Sleep(min(pause, w.watch.UntilCapture()))
	}
}

// watchTurn opens a scoped pass of its own that samples the pane at once and
// then every capture_min_interval, and returns where each sample is left.
func (w *ctlWaiter) watchTurn(ctx context.Context, sessionID string) (**service.PaneSample, error) {
	w.close()
	watch, err := newCtlSessionWatch(ctx, w.settings, sessionID)
	if err != nil {
		return nil, err
	}
	sample := new(*service.PaneSample)
	watch.ProbeIdle = true
	watch.OnSample = func(taken service.PaneSample) { *sample = &taken }
	w.watch = watch
	return sample, nil
}

// lookAtTurn is one look: a scoped pass, what is recorded, the pane's sample,
// and then the transcript, so that a reply found now ends the wait only on a
// later sample.
func (w *ctlWaiter) lookAtTurn(ctx context.Context, before store.Session, turn *sentTurn, sample **service.PaneSample) (store.Session, string, error) {
	row, err := w.pass(ctx, before.ID)
	if errors.Is(err, store.ErrSessionNotFound) {
		return before, turnGone, nil
	}
	if err != nil {
		return before, "", err
	}
	events, err := w.watch.Service.Store.TurnSince(ctx, row.ID, turn.boundary.EventSeq, turn.boundary.At)
	if err != nil {
		return row, "", err
	}
	outcome := turn.recorded(row, events)
	if outcome == "" && *sample != nil {
		outcome = turn.sampled(**sample)
	}
	if outcome == "" && !turn.replied && w.watch.Service.RepliedSince(ctx, row, &turn.boundary) {
		turn.replied, turn.begun = true, true
	}
	return row, outcome, nil
}

// awaitTurn waits for the turn of the message just typed and ends the send with
// wait's codes. row is the row as the message was typed.
func (s ctlSender) awaitTurn(row store.Session, boundary service.TurnBoundary) int {
	adapter, _ := newAgentRegistry().Lookup(row.Agent)
	last, outcome, err := s.waiter.untilSentTurnEnds(row, &sentTurn{boundary: boundary, adapter: adapter})
	if err != nil {
		return ctlFail(s.inv, ctlExitFailure, "the message was sent to %q, but the wait for its turn failed: %v", row.Name, err)
	}
	reported := outcome
	if outcome == turnGone || outcome == turnRelaunched {
		reported = "stopped"
	}
	if s.args.asJSON {
		view := ctlSendView{Session: row.Name, ID: row.ID, Status: row.Status, Bytes: len(s.message), Outcome: reported}
		if err := writeCtlJSON(s.inv.stdout, view); err != nil {
			return ctlFail(s.inv, ctlExitFailure, "%v", err)
		}
	}
	if outcome == "idle" {
		return 0
	}
	return ctlFail(s.inv, ctlWaitExitCode(reported), "%s: the message was sent", ctlTurnCause(last, outcome))
}

// ctlTurnCause says why the wait for a sent message's turn did not end idle.
func ctlTurnCause(row store.Session, outcome string) string {
	switch outcome {
	case "timeout":
		return fmt.Sprintf("timed out waiting for the turn of session %q (status %s)", row.Name, row.Status)
	case "waiting":
		return fmt.Sprintf("session %q is waiting for an answer", row.Name)
	case "error":
		return fmt.Sprintf("session %q errored", row.Name)
	case turnGone:
		return fmt.Sprintf("session %q is gone", row.Name)
	case turnRelaunched:
		return fmt.Sprintf("session %q was launched again", row.Name)
	}
	return fmt.Sprintf("session %q stopped", row.Name)
}
