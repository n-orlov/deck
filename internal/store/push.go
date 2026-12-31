package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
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

// PushSend is what one send of a claimed push records before its keys go out,
// and takes back when none of them reached the pane.
type PushSend struct {
	PushClaim
	// Conversation is the one the attempt read on its row, "" when the row held
	// none yet: a first id is no change of conversation (R536).
	Conversation string
	// SentName is the name as an observation of it will read, "" for none.
	SentName string
	// Stands lets a waiting sent entry of SentName stand for this send: an ended
	// attempt typed the command and recorded it.
	Stands bool
	// Left is the command this send types, or finds typed, kept as unsubmitted
	// until its Enter. Prior is what the row held before, put back when no key
	// got to the pane.
	Left  LeftCommand
	Prior LeftCommand
	// LaunchKind and LaunchName mark the startup naming as typed; both are ""
	// for any other attempt.
	LaunchKind string
	LaunchName string
}

// CommandGuard is what a write about a rename command deck types checks in its
// own transaction (SPEC §8): Owner's hold on the row's pane, not run out at At,
// and what else its writer needs.
type CommandGuard struct {
	SessionID string
	Owner     string
	At        int64
	// Claimed asks for Owner's claim too, not run out: a kept push.
	Claimed bool
	// Named asks that the row still has the name revision Revision.
	Named    bool
	Revision int64
	// Launched asks that the row is still in the launch Generation: a launch
	// name, which has no claim.
	Launched   bool
	Generation string
}

// guard is the guard of a kept push's send: its claim, its hold and the name
// revision.
func (send PushSend) guard() CommandGuard {
	return CommandGuard{
		SessionID: send.SessionID, Owner: send.Owner, At: send.At,
		Claimed: true, Named: true, Revision: send.Revision,
	}
}

const commandGuardSQL = `SELECT COALESCE(launch_lease_owner, '') FROM sessions
	WHERE id = ?1 AND pane_lock_owner IS ?2 AND pane_lock_until > ?3
	AND (NOT ?4 OR (push_claim_owner IS ?2 AND push_claim_until > ?3))
	AND (NOT ?5 OR rename_revision = ?6)`

// commandGuardHeldTx reports that g still holds.
func commandGuardHeldTx(ctx context.Context, tx *sql.Tx, g CommandGuard) (bool, error) {
	var lease string
	err := tx.QueryRowContext(ctx, commandGuardSQL, g.SessionID, g.Owner, g.At, g.Claimed, g.Named, g.Revision).Scan(&lease)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, generation := splitOwnerGeneration(lease)
	return !g.Launched || generation == g.Generation, nil
}

// sameConversationSQL holds while the row is in the conversation an attempt
// read, given twice.
const sameConversationSQL = `(? = '' OR COALESCE(conversation_id, '') = ?)`

// PushClaimHeld reports that no other attempt has taken the claim over.
func (s *Store) PushClaimHeld(ctx context.Context, c PushClaim) (bool, error) {
	var held bool
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) > 0 FROM sessions WHERE id = ? AND push_claim_owner IS ?`,
		c.SessionID, c.Owner).Scan(&held)
	if err != nil {
		return false, fmt.Errorf("read rename push claim: %w", err)
	}
	return held, nil
}

// BeginPushSend counts a send of the claimed push, holds its name pending and
// records it as sent, before the keys go out, all in one transaction. It
// reports false, writing nothing, when the claim has run out or was taken over,
// the hold on the pane is gone, or the rename or the conversation is no longer
// the row's.
func (s *Store) BeginPushSend(ctx context.Context, send PushSend) (bool, error) {
	began := false
	err := s.sendTx(ctx, "begin rename send", func(tx *sql.Tx) (err error) {
		began, err = beginPushSendTx(ctx, tx, send)
		return err
	})
	return began && err == nil, err
}

func beginPushSendTx(ctx context.Context, tx *sql.Tx, send PushSend) (bool, error) {
	if held, err := commandGuardHeldTx(ctx, tx, send.guard()); err != nil || !held {
		return false, err
	}
	result, err := tx.ExecContext(ctx, `UPDATE sessions SET push_sends = push_sends + 1,
		pending_harness_name = push_due_name, pending_harness_name_at = ?
		WHERE id = ? AND push_due_name IS NOT NULL AND `+sameConversationSQL,
		send.At, send.SessionID, send.Conversation, send.Conversation)
	if err != nil {
		return false, err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	if err := recordSentTx(ctx, tx, send); err != nil {
		return false, err
	}
	return true, markLaunchTypedTx(ctx, tx, send)
}

// recordSentTx adds the send's name to the sent names of its conversation and
// keeps its command as unsubmitted.
func recordSentTx(ctx context.Context, tx *sql.Tx, send PushSend) error {
	return editSentStateTx(ctx, tx, send.SessionID, func(state sentState) sentState {
		state.Left = send.Left
		if send.SentName != "" && (!send.Stands || !slices.Contains(state.Sent, send.SentName)) {
			state.Sent = appendSent(state.Sent, send.SentName)
		}
		return state
	})
}

// markLaunchTypedTx records the startup naming as typed, once per name.
func markLaunchTypedTx(ctx context.Context, tx *sql.Tx, send PushSend) error {
	if send.LaunchKind == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, claimSessionEventSQL,
		send.SessionID, send.At, send.LaunchKind, send.LaunchName, send.SessionID, send.LaunchKind, send.LaunchName)
	return err
}

// CancelPushSend takes back a send of which nothing reached the pane. The send
// count, the pending name and the kept command go back only while the claim has
// not run out and it, the hold on the pane and the revision are the row's. The
// sent name this attempt recorded goes back while its pane is still the
// attempt's, so that no other has recorded one since, and only in the
// conversation it was recorded in: a change has cleared the list already.
func (s *Store) CancelPushSend(ctx context.Context, send PushSend) error {
	return s.sendTx(ctx, "cancel rename send", func(tx *sql.Tx) error {
		return cancelPushSendTx(ctx, tx, send)
	})
}

func cancelPushSendTx(ctx context.Context, tx *sql.Tx, send PushSend) error {
	held, err := commandGuardHeldTx(ctx, tx, send.guard())
	if err != nil {
		return err
	}
	if held {
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET push_sends = MAX(push_sends - 1, 0),
			pending_harness_name = NULL, pending_harness_name_at = NULL WHERE id = ?`, send.SessionID); err != nil {
			return err
		}
	}
	var own bool
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) > 0 FROM sessions WHERE id = ? AND pane_lock_owner IS ? AND `+
		sameConversationSQL, send.SessionID, send.Owner, send.Conversation, send.Conversation).Scan(&own); err != nil {
		return err
	}
	if !own {
		return nil
	}
	return editSentStateTx(ctx, tx, send.SessionID, func(state sentState) sentState {
		state.Sent = removeSent(state.Sent, send.SentName)
		if held {
			state.Left = send.Prior
		}
		return state
	})
}

// sendTx runs write, about one send of a claimed push, in one transaction.
func (s *Store) sendTx(ctx context.Context, what string, write func(*sql.Tx) error) error {
	tx, done, err := s.beginWithin(ctx)
	if err != nil {
		return fmt.Errorf("begin %s: %w", what, err)
	}
	defer done()
	defer rollbackTx(tx)
	if err := write(tx); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit %s: %w", what, err)
	}
	return nil
}

// PushOutcome is why a due name has not reached the agent, with the event a
// rename records about it at most once.
type PushOutcome struct {
	SessionID string
	Revision  int64
	Reason    string
	Kind      string
	At        int64
	// Owner is the claim of the attempt that ends, "" for an end that holds
	// none. A claim another attempt has taken over writes nothing.
	Owner string
}

// claimedSQL holds for an outcome with no claim, or whose claim is still the
// row's; its owner is given twice.
const claimedSQL = `(? = '' OR push_claim_owner IS ?)`

// HoldPush keeps a push that nothing was sent for, and records its refusal
// event unless this rename has one.
func (s *Store) HoldPush(ctx context.Context, o PushOutcome) error {
	return s.pushTx(ctx, "hold rename push", o, pushStatement{
		`UPDATE sessions SET push_due_reason = ? WHERE id = ? AND rename_revision = ? AND push_due_name IS NOT NULL
			AND push_due_reason IS NOT ? AND ` + claimedSQL, []any{o.Reason, o.SessionID, o.Revision, o.Reason, o.Owner, o.Owner},
	}, pushStatement{
		`UPDATE sessions SET push_refused_recorded = 1 WHERE id = ? AND rename_revision = ?
			AND push_due_name IS NOT NULL AND push_refused_recorded = 0 AND ` + claimedSQL,
		[]any{o.SessionID, o.Revision, o.Owner, o.Owner},
	})
}

// EndUnconfirmedPush ends a send the agent did not confirm: the name stays
// due, and after the last send the failure event is recorded, once.
func (s *Store) EndUnconfirmedPush(ctx context.Context, o PushOutcome) error {
	return s.pushTx(ctx, "end rename send", o, pushStatement{
		`UPDATE sessions SET push_due_reason = ?, pending_harness_name = NULL, pending_harness_name_at = NULL
			WHERE id = ? AND rename_revision = ? AND push_due_name IS NOT NULL AND ` + claimedSQL,
		[]any{o.Reason, o.SessionID, o.Revision, o.Owner, o.Owner},
	}, pushStatement{
		`UPDATE sessions SET push_failed_recorded = 1 WHERE id = ? AND rename_revision = ?
			AND push_due_name IS NOT NULL AND push_failed_recorded = 0 AND push_sends >= ? AND ` + claimedSQL,
		[]any{o.SessionID, o.Revision, PushMaxSends, o.Owner, o.Owner},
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
