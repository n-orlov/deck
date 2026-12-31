package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// PushMaxSends is how many times one rename is sent at most (SPEC §8).
const PushMaxSends = 3

// noPushSQL clears everything a rename push keeps, the claim apart.
const noPushSQL = `pending_harness_name = NULL, pending_harness_name_at = NULL,
	push_due_name = NULL, push_due_reason = NULL, push_sends = 0, push_refused_recorded = 0, push_failed_recorded = 0`

// PushClaim is one attempt's hold on a row: who types, for which rename, and
// until when the hold lasts if its owner dies. At and Until are milliseconds.
type PushClaim struct {
	SessionID string
	Owner     string
	Revision  int64
	At        int64
	Until     int64
}

func (s *Store) changed(ctx context.Context, what, query string, args ...any) (bool, error) {
	result, err := s.execWithin(ctx, query, args...)
	if err != nil {
		return false, fmt.Errorf("%s: %w", what, err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("%s: %w", what, err)
	}
	return n > 0, nil
}

// SetPushDue keeps name due for the rename of that revision, with why it has
// not reached the agent when that is known already. A row renamed since is
// left alone.
func (s *Store) SetPushDue(ctx context.Context, sessionID string, revision int64, name, reason string) error {
	if sessionID == "" || name == "" {
		return errors.New("session id and due name are required")
	}
	_, err := s.changed(ctx, "keep rename push",
		`UPDATE sessions SET push_due_name = ?, push_due_reason = NULLIF(?, '') WHERE id = ? AND rename_revision = ?`,
		name, reason, sessionID, revision)
	return err
}

// LaunchPush is a launch name to keep due for the rename of that revision.
// Kind is the event that marks a launch name as typed and Typed the reason it
// then has. Reason is why the name has not reached the agent, "" when unknown.
type LaunchPush struct {
	SessionID string
	Revision  int64
	Name      string
	Kind      string
	Typed     string
	Reason    string
}

// SetLaunchPushDue keeps a launch name due, so that typing it is one of its
// rename's sends. A row with a push already due, or whose last event of Kind
// says Typed (the name was typed before), is left alone.
func (s *Store) SetLaunchPushDue(ctx context.Context, l LaunchPush) error {
	if l.SessionID == "" || l.Name == "" || l.Kind == "" {
		return errors.New("session id, due name and event kind are required")
	}
	_, err := s.changed(ctx, "keep launch name push",
		`UPDATE sessions SET push_due_name = ?, push_due_reason = NULLIF(?, '')
		WHERE id = ? AND rename_revision = ? AND push_due_name IS NULL
		AND (SELECT reason FROM events WHERE session_id = ? AND kind = ? ORDER BY seq DESC LIMIT 1) IS NOT ?`,
		l.Name, l.Reason, l.SessionID, l.Revision, l.SessionID, l.Kind, l.Typed)
	return err
}

// ClaimPush takes the row's due push and its pane in one statement, before any
// key is sent, so two decks send it once. It reports false when nothing is due
// for that revision, a send waits for its echo, or another attempt or delivery
// holds the pane.
func (s *Store) ClaimPush(ctx context.Context, c PushClaim) (bool, error) {
	if c.SessionID == "" || c.Owner == "" {
		return false, errors.New("session id and claim owner are required")
	}
	return s.changed(ctx, "claim rename push", `UPDATE sessions SET push_claim_owner = ?, push_claim_revision = ?,
		push_claim_until = ?, pane_lock_owner = ?, pane_lock_until = ?
		WHERE id = ? AND rename_revision = ? AND push_due_name IS NOT NULL AND push_sends < ?
		AND pending_harness_name IS NULL
		AND (push_claim_owner IS NULL OR push_claim_until <= ? OR push_claim_revision != rename_revision)
		AND (pane_lock_owner IS NULL OR pane_lock_until <= ?)`,
		c.Owner, c.Revision, c.Until, c.Owner, c.Until, c.SessionID, c.Revision, PushMaxSends, c.At, c.At)
}

// LockPane takes the row's pane for a delivery, between processes. It reports
// false while another holds it.
func (s *Store) LockPane(ctx context.Context, sessionID, owner string, at, until int64) (bool, error) {
	if sessionID == "" || owner == "" {
		return false, errors.New("session id and lock owner are required")
	}
	return s.changed(ctx, "lock pane", `UPDATE sessions SET pane_lock_owner = ?, pane_lock_until = ?
		WHERE id = ? AND (pane_lock_owner IS NULL OR pane_lock_until <= ?)`, owner, until, sessionID, at)
}

// UnlockPane gives back what owner holds of the row: the pane and, for a push
// attempt, the claim. What another has taken since stays theirs.
func (s *Store) UnlockPane(ctx context.Context, sessionID, owner string) error {
	if sessionID == "" || owner == "" {
		return errors.New("session id and lock owner are required")
	}
	_, err := s.changed(ctx, "unlock pane", `UPDATE sessions SET
		push_claim_revision = CASE WHEN push_claim_owner IS ?1 THEN 0 ELSE push_claim_revision END,
		push_claim_until = CASE WHEN push_claim_owner IS ?1 THEN 0 ELSE push_claim_until END,
		push_claim_owner = NULLIF(push_claim_owner, ?1),
		pane_lock_until = CASE WHEN pane_lock_owner IS ?1 THEN 0 ELSE pane_lock_until END,
		pane_lock_owner = NULLIF(pane_lock_owner, ?1)
		WHERE id = ?2 AND (push_claim_owner IS ?1 OR pane_lock_owner IS ?1)`, owner, sessionID)
	return err
}

// BeginPushSend counts a send of the claimed push and holds its name pending,
// before the keys go out. It reports false, writing nothing, when the claim or
// its revision is no longer the row's.
func (s *Store) BeginPushSend(ctx context.Context, c PushClaim) (bool, error) {
	return s.changed(ctx, "begin rename send", `UPDATE sessions SET push_sends = push_sends + 1,
		pending_harness_name = push_due_name, pending_harness_name_at = ?
		WHERE id = ? AND rename_revision = ? AND push_claim_owner IS ? AND push_due_name IS NOT NULL`,
		c.At, c.SessionID, c.Revision, c.Owner)
}

// CancelPushSend takes back a send of which nothing reached the pane.
func (s *Store) CancelPushSend(ctx context.Context, c PushClaim) error {
	_, err := s.changed(ctx, "cancel rename send", `UPDATE sessions SET push_sends = MAX(push_sends - 1, 0),
		pending_harness_name = NULL, pending_harness_name_at = NULL
		WHERE id = ? AND rename_revision = ? AND push_claim_owner IS ?`, c.SessionID, c.Revision, c.Owner)
	return err
}

// PushOutcome is why a due name has not reached the agent, with the event a
// rename records about it at most once.
type PushOutcome struct {
	SessionID string
	Revision  int64
	Reason    string
	Kind      string
	At        int64
}

// HoldPush keeps a push that nothing was sent for, and records its refusal
// event unless this rename has one.
func (s *Store) HoldPush(ctx context.Context, o PushOutcome) error {
	return s.pushTx(ctx, "hold rename push", o, pushStatement{
		`UPDATE sessions SET push_due_reason = ? WHERE id = ? AND rename_revision = ? AND push_due_name IS NOT NULL
			AND push_due_reason IS NOT ?`, []any{o.Reason, o.SessionID, o.Revision, o.Reason},
	}, pushStatement{
		`UPDATE sessions SET push_refused_recorded = 1 WHERE id = ? AND rename_revision = ?
			AND push_due_name IS NOT NULL AND push_refused_recorded = 0`, []any{o.SessionID, o.Revision},
	})
}

// EndUnconfirmedPush ends a send the agent did not confirm: the name stays
// due, and after the last send the failure event is recorded, once.
func (s *Store) EndUnconfirmedPush(ctx context.Context, o PushOutcome) error {
	return s.pushTx(ctx, "end rename send", o, pushStatement{
		`UPDATE sessions SET push_due_reason = ?, pending_harness_name = NULL, pending_harness_name_at = NULL
			WHERE id = ? AND rename_revision = ? AND push_due_name IS NOT NULL`, []any{o.Reason, o.SessionID, o.Revision},
	}, pushStatement{
		`UPDATE sessions SET push_failed_recorded = 1 WHERE id = ? AND rename_revision = ?
			AND push_due_name IS NOT NULL AND push_failed_recorded = 0 AND push_sends >= ?`,
		[]any{o.SessionID, o.Revision, PushMaxSends},
	})
}

// pushTx runs update and then first in one transaction, and records the
// outcome's event when first changed the row.
func (s *Store) pushTx(ctx context.Context, what string, o PushOutcome, update pushStatement, first pushStatement) error {
	if o.SessionID == "" || o.Kind == "" || o.At == 0 {
		return errors.New("session id, event kind and timestamp are required")
	}
	tx, done, err := s.beginWithin(ctx)
	if err != nil {
		return fmt.Errorf("begin %s: %w", what, err)
	}
	defer done()
	defer rollbackTx(tx)
	if err := writePushOutcomeTx(ctx, tx, o, update, first); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit %s: %w", what, err)
	}
	return nil
}

// pushStatement is one statement of a push outcome and its arguments.
type pushStatement struct {
	query string
	args  []any
}

func writePushOutcomeTx(ctx context.Context, tx *sql.Tx, o PushOutcome, update, first pushStatement) error {
	if _, err := tx.ExecContext(ctx, update.query, update.args...); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, first.query, first.args...)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO events (session_id, at, kind, reason, payload) VALUES (?, ?, ?, ?, '')`,
		o.SessionID, o.At, o.Kind, o.Reason)
	return err
}

// EndPush forgets the due push of a row, the agent or a launch having got the
// name: only while name is still the one due.
func (s *Store) EndPush(ctx context.Context, sessionID, name string) error {
	_, err := s.changed(ctx, "end rename push",
		`UPDATE sessions SET `+noPushSQL+` WHERE id = ? AND push_due_name = ?`, sessionID, name)
	return err
}

// DropPush forgets the due push of a row whatever its name: its adoption
// setting is off.
func (s *Store) DropPush(ctx context.Context, sessionID string) error {
	_, err := s.changed(ctx, "drop rename push",
		`UPDATE sessions SET `+noPushSQL+` WHERE id = ? AND push_due_name IS NOT NULL`, sessionID)
	return err
}
