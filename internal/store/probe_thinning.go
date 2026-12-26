package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// Thinning of old repeated probe events (R517, SPEC §12). Every probe verdict
// is still written as an event; an hourly pass later deletes the redundant old
// ones: a probe.* event older than probeThinMinAge with no event-hook result,
// whose session's events just before and just after it in moment order (at,
// then seq) are probe.* events of its own kind and reason. The first and last
// event of every run therefore stay.
//
// Deleting a redundant event never changes whether another one is redundant
// (its neighbours then see an event of the same kind and reason), so the order
// of deletion does not matter and thinning twice deletes nothing more.
const (
	probeThinMinAge      = 24 * time.Hour
	probeThinMinInterval = time.Hour

	// probeThinLastRunKey is the ui_state key a client claims the hourly pass
	// with. It is not the retention pass's key, so the retention run on store
	// open does not use the hour up.
	probeThinLastRunKey = "probe_thin_last_run_at"
	// probeThinCursorKey is the ui_state key holding the moment of the last
	// event a step examined, where the next step of any client goes on.
	probeThinCursorKey = "probe_thin_cursor"
)

// eventMoment is an event's place in moment order.
type eventMoment struct{ at, seq int64 }

// oldestMoment is the cursor before every event.
var oldestMoment = eventMoment{at: math.MinInt64, seq: math.MinInt64}

// The two halves of one step's window, the events after the cursor in moment
// order and older than the cutoff. Each is a bounded range of events_at: first
// the rest of the cursor's own millisecond, then the later ones.
const (
	probeThinSameMomentQuery = `SELECT at, seq FROM events INDEXED BY events_at
		WHERE at = ? AND seq > ? AND at < ? ORDER BY seq LIMIT ?`
	probeThinLaterQuery = `SELECT at, seq FROM events INDEXED BY events_at
		WHERE at > ? AND at < ? ORDER BY at, seq LIMIT ?`
)

// probeThinClaimQuery takes the hourly pass in one statement, so of two
// clients due together exactly one changes a row.
const probeThinClaimQuery = `INSERT INTO ui_state (key, value) VALUES (?, ?)
	ON CONFLICT(key) DO UPDATE SET value = excluded.value
	WHERE CAST(ui_state.value AS INTEGER) <= ?`

// probeThinDeleteQuery deletes the redundant events among the rows events
// named by seq. The session's neighbour on each side is found by two index
// seeks: the nearest in the event's own millisecond, else the nearest outside
// it.
func probeThinDeleteQuery(rows int) string {
	return `DELETE FROM events AS e WHERE e.seq IN (?` + strings.Repeat(",?", rows-1) + `)
		AND e.kind GLOB 'probe.*' AND e.hook_kind IS NULL
		AND EXISTS (SELECT 1 FROM events p WHERE p.seq = COALESCE(
			(SELECT seq FROM events INDEXED BY events_session_at
				WHERE session_id = e.session_id AND at = e.at AND seq < e.seq ORDER BY seq DESC LIMIT 1),
			(SELECT seq FROM events INDEXED BY events_session_at
				WHERE session_id = e.session_id AND at < e.at ORDER BY at DESC, seq DESC LIMIT 1))
			AND p.kind = e.kind AND p.reason IS e.reason)
		AND EXISTS (SELECT 1 FROM events n WHERE n.seq = COALESCE(
			(SELECT seq FROM events INDEXED BY events_session_at
				WHERE session_id = e.session_id AND at = e.at AND seq > e.seq ORDER BY seq LIMIT 1),
			(SELECT seq FROM events INDEXED BY events_session_at
				WHERE session_id = e.session_id AND at > e.at ORDER BY at, seq LIMIT 1))
			AND n.kind = e.kind AND n.reason IS e.reason)`
}

// ThinProbeEvents runs the hourly thinning pass when this client claims it, and
// reports whether it did. now is UnixMilli, as events.at. A pass runs at most
// eventRetentionMaxBatches steps, each its own transaction over at most
// eventRetentionBatchRows events, and ends early at the newest event old
// enough, after which the next pass starts again from the oldest.
func (s *Store) ThinProbeEvents(ctx context.Context, now int64) (bool, error) {
	if now <= 0 {
		return false, errors.New("probe thinning timestamp is required")
	}
	claimed, err := s.claimProbeThinning(ctx, now)
	if err != nil || !claimed {
		return false, err
	}
	if err := s.runProbeThinSteps(ctx, now-probeThinMinAge.Milliseconds(), eventRetentionMaxBatches); err != nil {
		return true, fmt.Errorf("thin probe events: %w", err)
	}
	return true, nil
}

// runProbeThinSteps runs at most steps steps, stopping early when one reaches
// the end.
func (s *Store) runProbeThinSteps(ctx context.Context, cutoff int64, steps int) error {
	for step := 0; step < steps; step++ {
		end, err := s.thinProbeStep(ctx, cutoff)
		if err != nil || end {
			return err
		}
	}
	return nil
}

func (s *Store) claimProbeThinning(ctx context.Context, now int64) (bool, error) {
	result, err := s.execWithin(ctx, probeThinClaimQuery,
		probeThinLastRunKey, strconv.FormatInt(now, 10), now-probeThinMinInterval.Milliseconds())
	if err != nil {
		return false, fmt.Errorf("claim probe thinning: %w", err)
	}
	claimed, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("claim probe thinning: %w", err)
	}
	return claimed > 0, nil
}

// thinProbeStep examines the next window after the stored cursor, deletes its
// redundant events and moves the cursor past it, all in one transaction. end
// reports that the window reached the newest event old enough; the cursor is
// then back before the oldest one, since an event passed over may become
// redundant later.
func (s *Store) thinProbeStep(ctx context.Context, cutoff int64) (end bool, err error) {
	tx, done, err := s.beginWithin(ctx)
	if err != nil {
		return false, err
	}
	defer done()
	defer rollbackTx(tx)

	cursor, err := probeThinCursorTx(ctx, tx)
	if err != nil {
		return false, err
	}
	window, err := probeThinWindowTx(ctx, tx, cursor, cutoff)
	if err != nil {
		return false, err
	}
	if err := deleteRedundantProbesTx(ctx, tx, window); err != nil {
		return false, err
	}
	next := oldestMoment
	end = len(window) < eventRetentionBatchRows
	if !end {
		next = window[len(window)-1]
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO ui_state (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		probeThinCursorKey, fmt.Sprintf("%d:%d", next.at, next.seq)); err != nil {
		return false, fmt.Errorf("write cursor: %w", err)
	}
	return end, tx.Commit()
}

// probeThinCursorTx reads the stored cursor. ui_state is not load-bearing: a
// missing or unreadable value means "from the oldest event".
func probeThinCursorTx(ctx context.Context, tx *sql.Tx) (eventMoment, error) {
	var value string
	err := tx.QueryRowContext(ctx, `SELECT value FROM ui_state WHERE key = ?`, probeThinCursorKey).Scan(&value)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return oldestMoment, fmt.Errorf("read cursor: %w", err)
	}
	return parseEventMoment(value), nil
}

func parseEventMoment(value string) eventMoment {
	at, seq, _ := strings.Cut(value, ":")
	atValue, atErr := strconv.ParseInt(at, 10, 64)
	seqValue, seqErr := strconv.ParseInt(seq, 10, 64)
	if atErr != nil || seqErr != nil {
		return oldestMoment
	}
	return eventMoment{at: atValue, seq: seqValue}
}

// probeThinWindowTx is the next at most eventRetentionBatchRows events after
// cursor, in moment order, older than cutoff.
func probeThinWindowTx(ctx context.Context, tx *sql.Tx, cursor eventMoment, cutoff int64) ([]eventMoment, error) {
	window, err := eventMomentsTx(ctx, tx, probeThinSameMomentQuery,
		cursor.at, cursor.seq, cutoff, eventRetentionBatchRows)
	if err != nil {
		return nil, err
	}
	later, err := eventMomentsTx(ctx, tx, probeThinLaterQuery,
		cursor.at, cutoff, eventRetentionBatchRows-len(window))
	if err != nil {
		return nil, err
	}
	return append(window, later...), nil
}

func eventMomentsTx(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]eventMoment, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("read window: %w", err)
	}
	defer closeRows(rows)
	var moments []eventMoment
	for rows.Next() {
		var moment eventMoment
		if err := rows.Scan(&moment.at, &moment.seq); err != nil {
			return nil, fmt.Errorf("scan window: %w", err)
		}
		moments = append(moments, moment)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate window: %w", err)
	}
	return moments, nil
}

func deleteRedundantProbesTx(ctx context.Context, tx *sql.Tx, window []eventMoment) error {
	if len(window) == 0 {
		return nil
	}
	seqs := make([]any, len(window))
	for i, moment := range window {
		seqs[i] = moment.seq
	}
	if _, err := tx.ExecContext(ctx, probeThinDeleteQuery(len(seqs)), seqs...); err != nil {
		return fmt.Errorf("delete redundant events: %w", err)
	}
	return nil
}
