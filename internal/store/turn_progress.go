package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// TurnProgress is how far a session's first turn has got, read from the
// session's own hook events: the first `user_prompt_submitted` it recorded (the
// turn began) and whether a `stop` or `stop_failure` followed it (the turn
// ended). An applied hook records the event under its plain kind; a hook of a
// superseded launch or a mismatched identity records another kind and counts
// for nothing here.
type TurnProgress struct {
	// Began is true once the session recorded a user_prompt_submitted event;
	// BeganAt is that event's millisecond timestamp.
	Began   bool
	BeganAt int64
	// Ended is true once a stop or stop_failure event follows the first
	// user_prompt_submitted.
	Ended bool
}

// FirstTurnProgress reads sessionID's first-turn progress from its events.
func (s *Store) FirstTurnProgress(ctx context.Context, sessionID string) (TurnProgress, error) {
	var progress TurnProgress
	var seq int64
	err := s.db.QueryRowContext(ctx, `SELECT seq, at FROM events
		WHERE session_id = ? AND kind = 'user_prompt_submitted' ORDER BY seq ASC LIMIT 1`, sessionID).Scan(&seq, &progress.BeganAt)
	if errors.Is(err, sql.ErrNoRows) {
		return progress, nil
	}
	if err != nil {
		return progress, fmt.Errorf("read the first prompt event of session %q: %w", sessionID, err)
	}
	progress.Began = true
	var ended int
	err = s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM events
		WHERE session_id = ? AND seq > ? AND kind IN ('stop', 'stop_failure'))`, sessionID, seq).Scan(&ended)
	if err != nil {
		return progress, fmt.Errorf("read the first turn's stop event of session %q: %w", sessionID, err)
	}
	progress.Ended = ended != 0
	return progress, nil
}
