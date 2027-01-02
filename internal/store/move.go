package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// A move takes a stopped session from this profile's database to another's
// (R572, R573, SPEC §9.3). The two databases share no transaction, so the move
// is four committed steps under this database's write lock:
//
//  1. lock this database, read the row again and repeat the checks;
//  2. write the row to the target, marked as unfinished, and commit;
//  3. tombstone the row here, record the move, and commit: it has moved;
//  4. clear the mark in the target, then delete the record here.
//
// A marked or tombstoned row cannot be launched (schemaV23's trigger), so a
// session is never lost and never startable twice.

// ErrMoveRefused matches every error that says a session cannot be moved as
// things are, as opposed to a move that failed.
var ErrMoveRefused = errors.New("session cannot be moved")

type moveRefusal string

func (e moveRefusal) Error() string { return string(e) }

func (e moveRefusal) Is(target error) bool { return target == ErrMoveRefused }

// RefuseMove is an error matching ErrMoveRefused that says why.
func RefuseMove(format string, args ...any) error { return moveRefusal(fmt.Sprintf(format, args...)) }

// moveCarriedColumns are the sessions columns the row in the target takes from
// the source, moveTextColumns among them only when the move is finished. Every
// other column gets its fresh default there: group_id (set to the target's
// group), the pane lock, the push claim, the launch lease, deleted_at,
// unfinished_from, wrapper_writes, erase_mark and the channel_ columns. A new
// column belongs in this list or in that one.
var moveCarriedColumns = []string{
	"id", "name", "slug", "cwd", "agent", "captured_path", "created_at",
	"status", "status_reason", "status_source", "status_at", "status_seq", "seen_status_at",
	"killed_by_user", "pane_exit_status", "crash_tail", "notify_epoch", "hook_fired", "hook_at",
	"last_message", "last_probe_at", "last_output_at", "last_seen_at", "probe_miss_streak", "last_attached_at",
	"launch_args", "env", "env_dirty", "launch_dirty", "pre_launch", "post_destroy", "login_shell",
	"permission_profile", "permission_profile_reason", "conversation_id", "resume_pin", "resume_state",
	"conversation_used", "resume_pin_used",
	"name_source", "name_adopted", "pending_harness_name", "pending_harness_name_at", "harness_name_adopt",
	"name_baseline", "name_baseline_read", "sent_names", "rename_revision",
	"push_due_name", "push_due_reason", "push_sends", "push_refused_recorded", "push_failed_recorded",
	"event_hook_enabled", "event_hook_events", "hook_executable",
	"sensitive", "important", "pinned_at", "archived_at", "wrapper",
}

// moveTextColumns hold message and screen text. The unfinished row a move
// writes first holds none; step 4 copies them from the source, so a move cut
// short leaves no second copy of them (R587).
var moveTextColumns = []string{"crash_tail", "last_message"}

// MoveEventKind is the kind of the events row a move writes in each of the two
// databases, its payload naming the other profile: to_profile on the tombstoned
// row, from_profile on the row that arrives.
const MoveEventKind = "ctl.move"

// MoveInput names one session to move out of a database.
type MoveInput struct {
	SessionID string
	From, To  string // the profiles of the source and the target database
	At        int64
	// Check makes the caller's own repeated checks (a live pane) on the row as
	// read under the source's write lock. It must not use the source store,
	// whose one connection that lock holds.
	Check func(context.Context, Session) error
	// Group settles the group of the row in the target; nil, or no Group, is
	// the default group. It is called under the same lock.
	Group func(context.Context, Session) (*int64, error)
}

// MoveResult is what MoveSession did. Session is the source row as step 1 read
// it. Committed reports that step 3 was committed: the session has moved, and
// an error beside it means only that step 4 is left for FinishMoves.
type MoveResult struct {
	Session   Session
	Committed bool
}

// CheckMovable reports why a row itself cannot be moved, if it cannot: it is
// an unfinished move or an unfinished erase, or it is not stopped.
func CheckMovable(session Session) error {
	if session.EraseMark != "" {
		return RefuseMove("session %q has an unfinished erase and cannot be moved", session.Name)
	}
	if session.UnfinishedFrom != "" {
		return RefuseMove("session %q is an unfinished move from profile %q and cannot be moved on", session.Name, session.UnfinishedFrom)
	}
	if session.Status != "stopped" {
		return RefuseMove("session %q is %s, not stopped: stop it first", session.Name, session.Status)
	}
	return nil
}

// CheckMoveTarget reports, writing nothing, whether this database would take
// session arriving from the profile from.
func (s *Store) CheckMoveTarget(ctx context.Context, session Session, from string) error {
	_, _, err := moveHolders(ctx, s.db, session, from)
	return err
}

// MoveSession moves one stopped session from this database to target's. A
// failure before step 3 is committed leaves the source row as it was and takes
// the new row out of target again; if that fails too, the row stays unfinished
// and so cannot be launched.
func (s *Store) MoveSession(ctx context.Context, target *Store, in MoveInput) (MoveResult, error) {
	source, err := s.lockMoveSource(ctx, target, in)
	if err != nil {
		return MoveResult{}, err
	}
	defer source.release()
	result := MoveResult{Session: source.row}
	if err := source.writeTarget(ctx, target); err != nil {
		return result, err
	}
	if err := source.commitTombstone(ctx); err != nil {
		// Still under the source's lock, so no other move of this session
		// has written a row of its own there.
		return result, errors.Join(err, target.removeUnfinished(context.WithoutCancel(ctx), in.SessionID, in.From))
	}
	result.Committed = true
	source.release()
	if _, err := s.finishMove(ctx, target, in.SessionID, in.From, in.To); err != nil {
		return result, fmt.Errorf("finish the move of %q: %w", result.Session.Name, err)
	}
	return result, nil
}

// sourceMove is a move holding its source database's write lock (step 1).
type sourceMove struct {
	in       MoveInput
	tx       *sql.Tx
	done     func()
	released bool
	row      Session
	values   []any // of moveCarriedColumns
}

// release gives the source's lock up; a transaction not committed by then is
// rolled back.
func (m *sourceMove) release() {
	if m.released {
		return
	}
	m.released = true
	rollbackTx(m.tx)
	m.done()
}

func checkMoveInput(source, target *Store, in MoveInput) error {
	if in.SessionID == "" || in.From == "" || in.To == "" || in.At == 0 {
		return errors.New("a move needs a session id, two profiles and a timestamp")
	}
	if in.From == in.To || source.path == target.path {
		return errors.New("a session cannot move to the profile it is in")
	}
	return nil
}

// lockMoveSource is step 1: it takes the source's write lock, reads the row
// again and repeats the checks.
func (s *Store) lockMoveSource(ctx context.Context, target *Store, in MoveInput) (*sourceMove, error) {
	if err := checkMoveInput(s, target, in); err != nil {
		return nil, err
	}
	tx, done, err := s.beginWithin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin move: %w", err)
	}
	source := &sourceMove{in: in, tx: tx, done: done}
	if err := source.read(ctx); err != nil {
		source.release()
		return nil, err
	}
	return source, nil
}

// read loads the row under the lock and checks it.
func (m *sourceMove) read(ctx context.Context) error {
	row, err := scanSession(m.tx.QueryRowContext(ctx,
		`SELECT `+sessionColumns+` `+sessionsFromClause+` WHERE sessions.id = ? AND deleted_at = 0`, m.in.SessionID))
	if errors.Is(err, sql.ErrNoRows) {
		return sessionNotFoundError{m.in.SessionID}
	}
	if err != nil {
		return fmt.Errorf("read the session to move: %w", err)
	}
	m.row = row
	if err := CheckMovable(row); err != nil {
		return err
	}
	if m.in.Check != nil {
		if err := m.in.Check(ctx, row); err != nil {
			return err
		}
	}
	m.values, err = carriedValuesTx(ctx, m.tx, m.in.SessionID)
	return err
}

func carriedValuesTx(ctx context.Context, tx *sql.Tx, sessionID string) ([]any, error) {
	values := make([]any, len(moveCarriedColumns))
	into := make([]any, len(values))
	for i := range values {
		into[i] = &values[i]
	}
	query := `SELECT ` + strings.Join(moveCarriedColumns, ", ") + ` FROM sessions WHERE id = ?`
	if err := tx.QueryRowContext(ctx, query, sessionID).Scan(into...); err != nil {
		return nil, fmt.Errorf("read the row to carry: %w", err)
	}
	return values, nil
}

// group is the group of the row in the target.
func (m *sourceMove) group(ctx context.Context) (*int64, error) {
	if m.in.Group == nil {
		return nil, nil
	}
	return m.in.Group(ctx, m.row)
}

// writeTarget is step 2: the row, marked unfinished, and its event are
// committed in target. An unfinished row an earlier cut-short move of this
// session left there is replaced in the same transaction.
func (m *sourceMove) writeTarget(ctx context.Context, target *Store) error {
	// Asked before Group, so that a refused move creates no group.
	if err := target.CheckMoveTarget(ctx, m.row, m.in.From); err != nil {
		return err
	}
	group, err := m.group(ctx)
	if err != nil {
		return err
	}
	tx, done, err := target.beginWithin(ctx)
	if err != nil {
		return fmt.Errorf("begin writing the moved session: %w", err)
	}
	defer done()
	defer rollbackTx(tx)
	if err := clearMoveHoldersTx(ctx, tx, m.row, m.in.From, m.in.At); err != nil {
		return err
	}
	if err := insertMovedRowTx(ctx, tx, m.values, group, m.in.From); err != nil {
		return err
	}
	// A session that is here again has not moved away.
	if _, err := tx.ExecContext(ctx, `DELETE FROM moved_sessions WHERE session_id = ?`, m.row.ID); err != nil {
		return fmt.Errorf("forget the earlier move: %w", err)
	}
	if err := recordMoveTx(ctx, tx, m.row.ID, "from_profile", m.in.From, m.in.At); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit the moved session: %w", err)
	}
	return nil
}

// rowsQuerier is the pool or a transaction.
type rowsQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// moveHolders finds the rows that stand where session arrives: the tombstones
// to reap, and whether an unfinished row of this same session from the profile
// from is there to be replaced. Any other row holding the id, name or slug
// refuses the move, an archived one included.
func moveHolders(ctx context.Context, q rowsQuerier, session Session, from string) (tombstones []string, unfinished bool, err error) {
	rows, err := q.QueryContext(ctx, `SELECT id, name, deleted_at, COALESCE(unfinished_from, '') FROM sessions
		WHERE id = ? OR name = ? OR slug = ?`, session.ID, session.Name, session.Slug)
	if err != nil {
		return nil, false, fmt.Errorf("check the target profile: %w", err)
	}
	defer closeRows(rows)
	for rows.Next() {
		var id, name, mark string
		var deletedAt int64
		if err := rows.Scan(&id, &name, &deletedAt, &mark); err != nil {
			return nil, false, fmt.Errorf("check the target profile: %w", err)
		}
		switch {
		case deletedAt != 0:
			tombstones = append(tombstones, id)
		case id == session.ID && mark == from:
			unfinished = true
		default:
			return nil, false, RefuseMove("session %q cannot move: the session %q there holds its name, slug or id", session.Name, name)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("check the target profile: %w", err)
	}
	return tombstones, unfinished, nil
}

// clearMoveHoldersTx makes room for the arriving row.
func clearMoveHoldersTx(ctx context.Context, tx *sql.Tx, session Session, from string, at int64) error {
	tombstones, unfinished, err := moveHolders(ctx, tx, session, from)
	if err != nil {
		return err
	}
	for _, id := range tombstones {
		if err := reapSessionTx(ctx, tx, id, at); err != nil {
			return err
		}
	}
	if !unfinished {
		return nil
	}
	return deleteUnfinishedTx(ctx, tx, session.ID, from)
}

// deleteUnfinishedTx takes out the unfinished row sessionID from the profile
// from. It is tombstoned first: schemaV23 refuses to delete a row that is not.
func deleteUnfinishedTx(ctx context.Context, tx *sql.Tx, sessionID, from string) error {
	for _, statement := range []string{
		`UPDATE sessions SET deleted_at = 1, wrapper_writes = wrapper_writes + 1 WHERE id = ? AND unfinished_from = ?`,
		`DELETE FROM sessions WHERE id = ? AND unfinished_from = ?`,
	} {
		if _, err := tx.ExecContext(ctx, statement, sessionID, from); err != nil {
			return fmt.Errorf("take the unfinished row out: %w", err)
		}
	}
	return nil
}

// insertMovedRowTx writes the arriving row: values, which are those of
// moveCarriedColumns, without the moveTextColumns.
func insertMovedRowTx(ctx context.Context, tx *sql.Tx, values []any, group *int64, from string) error {
	var columns []string
	var args []any
	for i, column := range moveCarriedColumns {
		if !slices.Contains(moveTextColumns, column) {
			columns, args = append(columns, column), append(args, values[i])
		}
	}
	columns = append(columns, "group_id", "unfinished_from")
	args = append(args, nullableGroupID(group), from)
	query := `INSERT INTO sessions (` + strings.Join(columns, ", ") + `) VALUES (?` + strings.Repeat(", ?", len(args)-1) + `)` //nolint:gosec // G202: constant column names and placeholders only, every value is bound
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("write the moved session: %w", err)
	}
	return nil
}

// recordMoveTx writes a move's event: field names the other profile.
func recordMoveTx(ctx context.Context, tx *sql.Tx, sessionID, field, profile string, at int64) error {
	payload, err := json.Marshal(map[string]string{field: profile})
	if err != nil {
		return fmt.Errorf("encode %s payload: %w", MoveEventKind, err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO events (session_id, at, kind, reason, payload)
		VALUES (?, ?, ?, 'user', ?)`, sessionID, at, MoveEventKind, string(payload)); err != nil {
		return fmt.Errorf("record %s event: %w", MoveEventKind, err)
	}
	return nil
}

// tombstone marks the source row deleted and leaves its bookmarks behind with
// it (R572). schemaV14's trigger clears those of any tombstoned row, which is
// right for a deletion, so they are read first and written back.
func (m *sourceMove) tombstone(ctx context.Context) error {
	var slots string
	if err := m.tx.QueryRowContext(ctx, `SELECT json_group_array(slot) FROM bookmarks WHERE session_id = ?`, m.row.ID).Scan(&slots); err != nil {
		return fmt.Errorf("read the moved session's bookmarks: %w", err)
	}
	if _, err := m.tx.ExecContext(ctx, `UPDATE sessions SET deleted_at = ?, wrapper_writes = wrapper_writes + 1 WHERE id = ?`, m.in.At, m.row.ID); err != nil {
		return fmt.Errorf("tombstone the moved session: %w", err)
	}
	if _, err := m.tx.ExecContext(ctx, `INSERT INTO bookmarks (slot, session_id) SELECT value, ? FROM json_each(?)`, m.row.ID, slots); err != nil {
		return fmt.Errorf("keep the moved session's bookmarks: %w", err)
	}
	return nil
}

// commitTombstone is step 3: the source row is tombstoned and the move
// recorded, in the transaction that has held the lock since step 1.
func (m *sourceMove) commitTombstone(ctx context.Context) error {
	if err := m.tombstone(ctx); err != nil {
		return err
	}
	if _, err := m.tx.ExecContext(ctx, `INSERT OR REPLACE INTO moved_sessions (session_id, to_profile, name, moved_at)
		VALUES (?, ?, ?, ?)`, m.row.ID, m.in.To, m.row.Name, m.in.At); err != nil {
		return fmt.Errorf("record the move: %w", err)
	}
	if err := recordMoveTx(ctx, m.tx, m.row.ID, "to_profile", m.in.To, m.in.At); err != nil {
		return err
	}
	if err := m.tx.Commit(); err != nil {
		return fmt.Errorf("commit the move: %w", err)
	}
	return nil
}

// removeUnfinished takes the row a failed move wrote out of the target again.
func (s *Store) removeUnfinished(ctx context.Context, sessionID, from string) error {
	tx, done, err := s.beginWithin(ctx)
	if err != nil {
		return fmt.Errorf("begin taking the new row out again: %w", err)
	}
	defer done()
	defer rollbackTx(tx)
	if err := deleteUnfinishedTx(ctx, tx, sessionID, from); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit taking the new row out again: %w", err)
	}
	return nil
}

// finishMove is step 4, and the only thing that clears a mark: with this
// database locked and holding a record that sessionID moved to the profile to,
// it clears the mark in target, copies the moveTextColumns there and deletes
// the record. It reports false when there is no such record.
func (s *Store) finishMove(ctx context.Context, target *Store, sessionID, from, to string) (bool, error) {
	tx, done, err := s.beginWithin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin finishing a move: %w", err)
	}
	defer done()
	defer rollbackTx(tx)
	result, err := tx.ExecContext(ctx, `DELETE FROM moved_sessions WHERE session_id = ? AND to_profile = ?`, sessionID, to)
	if err != nil {
		return false, fmt.Errorf("delete the move record: %w", err)
	}
	if records, err := result.RowsAffected(); err != nil || records == 0 {
		return false, err
	}
	crashTail, lastMessage, err := movedTextTx(ctx, tx, sessionID)
	if err != nil {
		return false, err
	}
	// The mark is cleared before the deletion above is committed.
	if _, err := target.execWithin(ctx, `UPDATE sessions SET unfinished_from = NULL, crash_tail = ?, last_message = ?
		WHERE id = ? AND unfinished_from = ?`, crashTail, lastMessage, sessionID, from); err != nil {
		return false, fmt.Errorf("clear the unfinished mark: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit the finished move: %w", err)
	}
	return true, nil
}

// movedTextTx reads the moveTextColumns of the tombstone a move left. A row
// that is gone by now, reaped early by a create that took its name, has none.
func movedTextTx(ctx context.Context, tx *sql.Tx, sessionID string) (crashTail, lastMessage sql.NullString, err error) {
	err = tx.QueryRowContext(ctx, `SELECT crash_tail, last_message FROM sessions WHERE id = ?`, sessionID).
		Scan(&crashTail, &lastMessage)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return crashTail, lastMessage, fmt.Errorf("read the moved session's text: %w", err)
	}
	return crashTail, lastMessage, nil
}

// FinishedMove is a cut-short move FinishMoves has finished.
type FinishedMove struct{ ID, Name string }

// FinishMoves does step 4 for every record of this database, the profile from,
// that names the profile to. On an error it returns those finished before it.
func (s *Store) FinishMoves(ctx context.Context, target *Store, from, to string) ([]FinishedMove, error) {
	records, err := s.movesTo(ctx, to)
	if err != nil {
		return nil, err
	}
	var finished []FinishedMove
	for _, move := range records {
		done, err := s.finishMove(ctx, target, move.ID, from, to)
		if err != nil {
			return finished, fmt.Errorf("finish the move of %q: %w", move.Name, err)
		}
		if done {
			finished = append(finished, move)
		}
	}
	return finished, nil
}

// movesTo lists the records naming the profile to, oldest first.
func (s *Store) movesTo(ctx context.Context, to string) ([]FinishedMove, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT session_id, name FROM moved_sessions
		WHERE to_profile = ? ORDER BY moved_at, session_id`, to)
	if err != nil {
		return nil, fmt.Errorf("list unfinished moves: %w", err)
	}
	defer closeRows(rows)
	var moves []FinishedMove
	for rows.Next() {
		var move FinishedMove
		if err := rows.Scan(&move.ID, &move.Name); err != nil {
			return nil, fmt.Errorf("list unfinished moves: %w", err)
		}
		moves = append(moves, move)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list unfinished moves: %w", err)
	}
	return moves, nil
}

// movedTo is the profile the tombstone of sessionID was moved to, "" when the
// row's newest move brought it here or it never moved.
func (s *Store) movedTo(ctx context.Context, sessionID string) (string, error) {
	var profile string
	err := s.db.QueryRowContext(ctx, `SELECT `+movedToSQL+` FROM sessions WHERE id = ?`, sessionID).Scan(&profile)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return profile, err
}

// movedToSQL reads the newest ctl.move event of the sessions row in scope.
// Event retention leaves those of a tombstoned row (deleteRetiredEvents).
const movedToSQL = `COALESCE((SELECT json_extract(events.payload, '$.to_profile') FROM events
	WHERE events.session_id = sessions.id AND events.kind = '` + MoveEventKind + `' ORDER BY events.seq DESC LIMIT 1), '')`
