package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// TurnSince is what a session's events say of the turn of a message typed at
// one moment (R558).
type TurnSince struct {
	// Outcome is the newest stop ("idle"), stop_failure ("error") or question
	// ("waiting") of the turn, and At the millisecond it is dated with; ""
	// when none gives one.
	Outcome string
	At      int64
	// Ended is true once a stop or stop_failure event is among them.
	Ended bool
	// Stopped is true once a hook said that the session ended. One that only
	// ended a conversation inside a pane that lives on (/clear, /resume) is not
	// one.
	Stopped bool
	// Prompted is true once a prompt hook reached deck.
	Prompted bool
	// RanAt is the millisecond of the latest probe.running event, 0 for none.
	RanAt int64
}

// TurnMark reads, as of one moment, the number of the newest event of
// sessionID (0 when it has none) and the number of the status its row holds
// (Session.StatusSeq).
func (s *Store) TurnMark(ctx context.Context, sessionID string) (eventSeq, statusSeq int64, err error) {
	if err := s.db.QueryRowContext(ctx, `SELECT
		(SELECT COALESCE(MAX(seq), 0) FROM events WHERE session_id = sessions.id), status_seq
		FROM sessions WHERE id = ?`, sessionID).Scan(&eventSeq, &statusSeq); err != nil {
		return 0, 0, fmt.Errorf("read the turn mark of session %q: %w", sessionID, err)
	}
	return eventSeq, statusSeq, nil
}

// sinceMoment selects the events of a session recorded after the event numbered
// by the second parameter and dated no earlier than the third: one committed
// before, or dated before, belongs to what went before.
const sinceMoment = `session_id = ? AND seq > ? AND at >= ?`

const turnSinceQuery = `SELECT
	EXISTS(SELECT 1 FROM events WHERE ` + sinceMoment + ` AND kind IN ` + turnEndedKinds + `),
	EXISTS(SELECT 1 FROM events WHERE ` + sinceMoment + ` AND kind = 'user_prompt_submitted'),
	COALESCE((SELECT MAX(at) FROM events WHERE ` + sinceMoment + ` AND kind = 'probe.running'), 0),
	EXISTS(SELECT 1 FROM events WHERE ` + sinceMoment + ` AND kind = 'session_end'
		AND COALESCE(reason, '') NOT IN ('clear', 'resume'))`

// TurnSince reads what sessionID's events say of the turn that began after the
// event numbered seq, at the millisecond at.
func (s *Store) TurnSince(ctx context.Context, sessionID string, seq, at int64) (TurnSince, error) {
	var turn TurnSince
	var args []any
	for range 4 { // one moment for each part of the query
		args = append(args, sessionID, seq, at)
	}
	if err := s.db.QueryRowContext(ctx, turnSinceQuery, args...).Scan(&turn.Ended, &turn.Prompted, &turn.RanAt, &turn.Stopped); err != nil {
		return TurnSince{}, fmt.Errorf("read the turn's events of session %q: %w", sessionID, err)
	}
	var kind string
	err := s.db.QueryRowContext(ctx, `SELECT kind, at FROM events WHERE `+sinceMoment+turnVerdictEvents, sessionID, seq, at).Scan(&kind, &turn.At)
	if errors.Is(err, sql.ErrNoRows) {
		return turn, nil
	}
	if err != nil {
		return TurnSince{}, fmt.Errorf("read the turn's outcome event of session %q: %w", sessionID, err)
	}
	turn.Outcome = verdictOutcome(kind)
	return turn, nil
}
