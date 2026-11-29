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
}

// turnBeganKinds are the event kinds that show a first turn has begun.
const turnBeganKinds = `('user_prompt_submitted', 'probe.running')`

// turnEndedKinds are the event kinds that end a turn.
const turnEndedKinds = `('stop', 'stop_failure')`

// FirstTurnProgress reads sessionID's first-turn progress from its events.
// seenBeganAt is the millisecond at which the caller's own probe, which
// records no event, saw the row running; 0 when it has not.
func (s *Store) FirstTurnProgress(ctx context.Context, sessionID string, seenBeganAt int64) (TurnProgress, error) {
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

// The two stop queries: a stop after the start event's seq, and a stop at or
// after the millisecond a caller's probe saw the row running.
const (
	stopAfterSeq = `SELECT EXISTS(SELECT 1 FROM events
		WHERE session_id = ? AND seq > ? AND kind IN ` + turnEndedKinds + `)`
	stopSinceAt = `SELECT EXISTS(SELECT 1 FROM events
		WHERE session_id = ? AND at >= ? AND kind IN ` + turnEndedKinds + `)`
)

// turnEndedAfter sets progress.Ended when query (stopAfterSeq or stopSinceAt)
// finds a stop event past bound.
func (s *Store) turnEndedAfter(ctx context.Context, sessionID string, progress TurnProgress, query string, bound int64) (TurnProgress, error) {
	var ended int
	err := s.db.QueryRowContext(ctx, query, sessionID, bound).Scan(&ended)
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
