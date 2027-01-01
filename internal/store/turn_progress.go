package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// TurnProgress is how far a session's first turn has got. The turn began at
// the first sign of it: the session's first `user_prompt_submitted` hook
// event, its first `probe.running` event (a pane probe that recorded events
// saw the working indicator), or the moment a caller's own event-less probe
// saw the row running (seenBeganAt of FirstTurnProgress), whichever came
// first. It ended once a `stop` or `stop_failure` event followed that sign. A
// stop with no sign of a begun turn before it ended a turn all the same: only
// a turn ends with one, and its prompt hook was missed. An applied hook
// records the event under its plain kind; a hook of a superseded launch or a
// mismatched identity records another kind and counts for nothing here.
type TurnProgress struct {
	// Began is true once the turn showed a sign of having begun; BeganAt is
	// that sign's millisecond timestamp.
	Began   bool
	BeganAt int64
	// Ended is true once a stop or stop_failure event follows the sign.
	Ended bool
	// Prompted is true once the session's own `user_prompt_submitted` event
	// exists: its hooks reach deck, so its stop hook will too.
	Prompted bool
	// RanAt is the millisecond at which a pane probe first saw the agent
	// working after that prompt (after the session's start when there is no
	// prompt event): its first `probe.running` event sampled after the
	// prompt's moment, or the caller's own seen samples when they are after
	// it, whichever came first. A probe is dated by the moment its capture was
	// issued, so one recorded after the prompt hook from a capture begun before
	// it, or begun in the hook's own millisecond, is no sample of the turn.
	// 0 while no probe has seen the turn at work.
	RanAt int64
}

// turnBeganKinds are the event kinds that show a first turn has begun.
const turnBeganKinds = `('user_prompt_submitted', 'probe.running')`

// turnEndedKinds are the event kinds that end a turn.
const turnEndedKinds = `('stop', 'stop_failure')`

// FirstTurnProgress reads sessionID's first-turn progress from its events.
// seenBeganAt is the millisecond at which the caller's own probe, which
// records no event, first saw the row running; seenRunningAt is the latest
// such millisecond; 0 when it has not. Once the session's prompt event
// exists it is the turn's boundary: a sign before it (a startup probe, a stop
// the agent's start-up wrote) belongs to no turn of the delivered message, so
// it neither begins nor ends that turn, and only a working sample dated after
// the prompt's millisecond counts as the turn's.
func (s *Store) FirstTurnProgress(ctx context.Context, sessionID string, seenBeganAt, seenRunningAt int64) (TurnProgress, error) {
	var promptSeq, promptAt int64
	err := s.db.QueryRowContext(ctx, `SELECT seq, at FROM events
		WHERE session_id = ? AND kind = 'user_prompt_submitted' ORDER BY seq ASC LIMIT 1`, sessionID).Scan(&promptSeq, &promptAt)
	prompted := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return TurnProgress{}, fmt.Errorf("read the first turn's prompt event of session %q: %w", sessionID, err)
	}
	var progress TurnProgress
	if prompted {
		progress, err = s.turnEndedAfter(ctx, sessionID, TurnProgress{Began: true, BeganAt: promptAt, Prompted: true}, stopAfterSeq, promptSeq)
	} else {
		progress, err = s.firstTurnBounds(ctx, sessionID, seenBeganAt)
	}
	if err != nil {
		return progress, err
	}
	var ranAt sql.NullInt64
	err = s.db.QueryRowContext(ctx, `SELECT MIN(at) FROM events
		WHERE session_id = ? AND at > ? AND kind = 'probe.running'`, sessionID, promptAt).Scan(&ranAt)
	if err != nil {
		return progress, fmt.Errorf("read the first turn's probe.running event of session %q: %w", sessionID, err)
	}
	progress.RanAt = earliestSign(ranAt.Int64, earliestSign(seenAfter(seenBeganAt, promptAt), seenAfter(seenRunningAt, promptAt)))
	return progress, nil
}

// firstTurnBounds is the Began, BeganAt and Ended of a session with no prompt
// event: its first `probe.running` event or the caller's seen start, and the
// stop after it.
func (s *Store) firstTurnBounds(ctx context.Context, sessionID string, seenBeganAt int64) (TurnProgress, error) {
	var seq, at int64
	err := s.db.QueryRowContext(ctx, `SELECT seq, at FROM events
		WHERE session_id = ? AND kind IN `+turnBeganKinds+` ORDER BY seq ASC LIMIT 1`, sessionID).Scan(&seq, &at)
	found := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return TurnProgress{}, fmt.Errorf("read the first turn's start event of session %q: %w", sessionID, err)
	}
	switch {
	case found && (seenBeganAt == 0 || at <= seenBeganAt):
		return s.turnEndedAfter(ctx, sessionID, TurnProgress{Began: true, BeganAt: at}, stopAfterSeq, seq)
	case seenBeganAt > 0:
		return s.turnEndedAfter(ctx, sessionID, TurnProgress{Began: true, BeganAt: seenBeganAt}, stopSinceAt, seenBeganAt)
	}
	return s.turnEndedUnseen(ctx, sessionID)
}

// The two stop queries: a stop after the start event in moment order (dated
// after it, or in its own millisecond and inserted after it: a stop dated
// before the start belongs to an earlier moment however late it committed,
// and one dated after it ended the turn however early it committed), and a
// stop at or after the millisecond a caller's probe saw the row running.
const (
	stopAfterSeq = `SELECT EXISTS(SELECT 1 FROM events
		WHERE session_id = ? AND ` + afterInMomentOrder + ` AND kind IN ` + turnEndedKinds + `)`
	stopSinceAt = `SELECT EXISTS(SELECT 1 FROM events
		WHERE session_id = ? AND at >= ? AND kind IN ` + turnEndedKinds + `)`
)

// afterInMomentOrder selects an event after the event whose seq is the bound
// parameter, ordered by the moment each was dated with insertion order only
// breaking a tie: a hook applies when its write commits (§7), so commit order
// alone cannot say which moment came first.
// Its three parameters are that seq, three times.
const afterInMomentOrder = `(at > (SELECT at FROM events WHERE seq = ?)
		OR (at = (SELECT at FROM events WHERE seq = ?) AND seq > ?))`

// turnEndedAfter sets progress.Ended when query (stopAfterSeq or stopSinceAt)
// finds a stop event past bound.
func (s *Store) turnEndedAfter(ctx context.Context, sessionID string, progress TurnProgress, query string, bound int64) (TurnProgress, error) {
	var ended int
	args := []any{sessionID, bound}
	if query == stopAfterSeq {
		args = append(args, bound, bound)
	}
	err := s.db.QueryRowContext(ctx, query, args...).Scan(&ended)
	if err != nil {
		return progress, fmt.Errorf("read the first turn's stop event of session %q: %w", sessionID, err)
	}
	progress.Ended = ended != 0
	return progress, nil
}

// turnEndedUnseen is the progress of a turn nothing saw begin: a stop event
// alone shows it began (at that stop) and ended.
func (s *Store) turnEndedUnseen(ctx context.Context, sessionID string) (TurnProgress, error) {
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT at FROM events
		WHERE session_id = ? AND kind IN `+turnEndedKinds+` ORDER BY seq ASC LIMIT 1`, sessionID).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return TurnProgress{}, nil
	}
	if err != nil {
		return TurnProgress{}, fmt.Errorf("read the first turn's stop event of session %q: %w", sessionID, err)
	}
	return TurnProgress{Began: true, BeganAt: at, Ended: true}, nil
}

// seenAfter is seen, or 0 unless it is after the prompt at promptAt. A sample
// dated in the prompt's own millisecond cannot be ordered after it, so it is a
// start-up observation like any earlier one.
func seenAfter(seen, promptAt int64) int64 {
	if seen <= promptAt {
		return 0
	}
	return seen
}

// earliestSign is the earlier of two millisecond signs, 0 standing for none.
func earliestSign(a, b int64) int64 {
	if a == 0 || (b != 0 && b < a) {
		return b
	}
	return a
}

// firstTurnVerdictQuery finds the newest event after the session's prompt
// event in moment order (afterInMomentOrder) that gives the turn an outcome: a
// stop (idle), a stop_failure (error), or a question asked of the operator (a
// permission_request, a notification of an asking type, a probe that read a
// question on the pane). Newest is by the moment each is dated, insertion
// order breaking a tie.
const firstTurnVerdictQuery = `SELECT kind, at FROM events
	WHERE session_id = ? AND ` + afterInMomentOrder + turnVerdictEvents

// turnVerdictEvents narrows a query of a session's events to the newest one
// that gives a turn an outcome.
const turnVerdictEvents = `
	AND (kind IN ('stop', 'stop_failure', 'permission_request', 'probe.waiting')
		OR (kind = 'notification' AND reason IN ('permission_prompt', 'elicitation_dialog')))
	ORDER BY at DESC, seq DESC LIMIT 1`

// verdictOutcome is the outcome an event of turnVerdictEvents gives.
func verdictOutcome(kind string) string {
	switch kind {
	case "stop":
		return "idle"
	case "stop_failure":
		return "error"
	}
	return "waiting"
}

// TurnVerdict is the outcome sessionID's own events give the delivered
// message's turn, and the moment of the event that gives it.
type TurnVerdict struct {
	// Outcome is "idle" for a stop, "error" for a stop_failure, "waiting" for
	// a question; "" when nothing gives one.
	Outcome string
	// At is the millisecond the deciding event is dated with.
	At int64
}

// FirstTurnVerdict is the outcome sessionID's events give the delivered
// message's turn: the newest stop, stop_failure or question after the
// session's first user_prompt_submitted event in moment order (dated after
// it, or in its own millisecond and inserted after it); no outcome when no
// prompt event exists or nothing after it gives one. Evidence dated before
// the prompt is a start-up observation however late it committed, so it gives
// the turn no outcome; evidence dated after it is the turn's however early it
// committed.
func (s *Store) FirstTurnVerdict(ctx context.Context, sessionID string) (TurnVerdict, error) {
	var promptSeq int64
	err := s.db.QueryRowContext(ctx, `SELECT seq FROM events
		WHERE session_id = ? AND kind = 'user_prompt_submitted' ORDER BY seq ASC LIMIT 1`, sessionID).Scan(&promptSeq)
	if errors.Is(err, sql.ErrNoRows) {
		return TurnVerdict{}, nil
	}
	if err != nil {
		return TurnVerdict{}, fmt.Errorf("read the first turn's prompt event of session %q: %w", sessionID, err)
	}
	var kind string
	var verdict TurnVerdict
	err = s.db.QueryRowContext(ctx, firstTurnVerdictQuery, sessionID, promptSeq, promptSeq, promptSeq).Scan(&kind, &verdict.At)
	if errors.Is(err, sql.ErrNoRows) {
		return TurnVerdict{}, nil
	}
	if err != nil {
		return TurnVerdict{}, fmt.Errorf("read the first turn's outcome event of session %q: %w", sessionID, err)
	}
	verdict.Outcome = verdictOutcome(kind)
	return verdict, nil
}

// firstMessagePendingQuery: the session was created with a first message
// (its `ctl.new` event carries the digest), no `launch.ready` follows that
// event (a resume never sends the message again) and no turn has ended.
const firstMessagePendingQuery = `SELECT EXISTS(SELECT 1 FROM events c
	WHERE c.session_id = ? AND c.kind = 'ctl.new' AND COALESCE(c.payload, '') != ''
	AND NOT EXISTS(SELECT 1 FROM events e WHERE e.session_id = c.session_id
		AND (e.kind IN ` + turnEndedKinds + ` OR (e.kind = 'launch.ready' AND e.seq > c.seq))))`

// FirstMessagePending reports whether the turn of the first message sessionID
// was created with is still to come or under way (R522).
func (s *Store) FirstMessagePending(ctx context.Context, sessionID string) (bool, error) {
	var pending bool
	if err := s.db.QueryRowContext(ctx, firstMessagePendingQuery, sessionID).Scan(&pending); err != nil {
		return false, fmt.Errorf("read whether the first message of session %q is pending: %w", sessionID, err)
	}
	return pending, nil
}
