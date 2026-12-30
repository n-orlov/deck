package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

// sentNamesKept is how many sent names one conversation keeps (SPEC §8).
const sentNamesKept = 8

// NameGuard is what an observation of an agent's name was read against. The
// values are taken before the agent is read, and the observation is committed
// only while the row still holds all of them (SPEC §8, R536).
type NameGuard struct {
	ConversationID string
	Generation     string
	Revision       int64
	Baseline       string
	BaselineRead   bool
}

// NameGuard returns the guard values of the row as it was read.
func (s Session) NameGuard() NameGuard {
	return NameGuard{
		ConversationID: s.ConversationID, Generation: s.LaunchGeneration, Revision: s.RenameRevision,
		Baseline: s.NameBaseline, BaselineRead: s.NameBaselineRead,
	}
}

// NameObservation is one answer read from an agent. Every name in it is in the
// comparison form the caller gives names (SPEC §8).
type NameObservation struct {
	// Observed reports that the agent's own store or hook answered. Without
	// it the baseline is left as it is.
	Observed bool
	// Chosen is the name a person chose, or "" for none.
	Chosen string
	// Generated is a name the agent made up, or "" when there is none. It
	// only ever renames a derived or harness row.
	Generated string
	// RowName is the row's present name in comparison form.
	RowName string
	// Name is what the row is called if the observation renames it: the
	// chosen or generated name, placed past collisions.
	Name string
	// Source is the renamed event's source, harness:<kind>.
	Source string
}

// NameOutcome is what committing an observation did.
type NameOutcome struct {
	// Dropped means the row moved on since the guard values were taken, so
	// nothing was written and the next pass reads again.
	Dropped bool
	// Renamed means the row's name changed.
	Renamed bool
}

// namingRow is the part of a row the naming rules read.
type namingRow struct {
	name, nameSource, pending string
	guard                     NameGuard
	sent                      []string
}

// namingChange is what the rules make of one observation of one row.
type namingChange struct {
	person, generated bool
	baseline          string
	baselineRead      bool
	sent              []string
}

func (c namingChange) writes(row namingRow) bool {
	return c.baseline != row.guard.Baseline || c.baselineRead != row.guard.BaselineRead || !slices.Equal(c.sent, row.sent)
}

// decideName applies R536's rules. A chosen name that is neither the baseline
// nor a sent name is a person's rename in the agent, except that a user row's
// first observation only sets the baseline. A sent name is used up by its
// first observation; a read that only repeats the baseline is that observation
// only when no name sent before it is still unseen.
func decideName(row namingRow, obs NameObservation) namingChange {
	change := namingChange{baseline: row.guard.Baseline, baselineRead: row.guard.BaselineRead, sent: row.sent}
	if obs.Chosen != "" {
		repeat := row.guard.BaselineRead && obs.Chosen == row.guard.Baseline
		sent := slices.Index(row.sent, obs.Chosen)
		if sent == 0 || (sent > 0 && !repeat) {
			change.sent = slices.Delete(slices.Clone(row.sent), sent, sent+1)
		}
		firstOfUserRow := row.nameSource == "user" && !row.guard.BaselineRead
		change.person = sent < 0 && !repeat && obs.Chosen != obs.RowName && !firstOfUserRow
	}
	// Every observation becomes the baseline, except that none never
	// replaces a name.
	if obs.Observed && (obs.Chosen != "" || !row.guard.BaselineRead) {
		change.baseline, change.baselineRead = obs.Chosen, true
	}
	change.generated = obs.Chosen == "" && obs.Generated != "" && obs.Generated != obs.RowName &&
		row.nameSource != "user" && row.pending == ""
	return change
}

func readNamingRow(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, sessionID string) (namingRow, bool, error) {
	var row namingRow
	var owner, sent string
	var read int
	err := q.QueryRowContext(ctx, `SELECT name, name_source, COALESCE(pending_harness_name, ''), COALESCE(conversation_id, ''),
		COALESCE(launch_lease_owner, ''), rename_revision, name_baseline, name_baseline_read, sent_names
		FROM sessions WHERE id = ? AND deleted_at = 0`, sessionID).
		Scan(&row.name, &row.nameSource, &row.pending, &row.guard.ConversationID, &owner,
			&row.guard.Revision, &row.guard.Baseline, &read, &sent)
	if errors.Is(err, sql.ErrNoRows) {
		return namingRow{}, false, nil
	}
	if err != nil {
		return namingRow{}, false, fmt.Errorf("read naming state: %w", err)
	}
	_, row.guard.Generation = splitOwnerGeneration(owner)
	row.guard.BaselineRead = read != 0
	row.sent = decodeSentNames(sent)
	return row, true, nil
}

// CommitNameObservation compares one observation with the row, renames the row
// when the rules say so and moves the baseline, all in one transaction. It
// commits only while the row still holds the before values.
func (s *Store) CommitNameObservation(ctx context.Context, sessionID string, before NameGuard, obs NameObservation, at int64) (NameOutcome, error) {
	if sessionID == "" || at == 0 {
		return NameOutcome{}, errors.New("session id and timestamp are required")
	}
	// Most passes change nothing; do not take the write lock for those.
	row, found, err := readNamingRow(ctx, s.db, sessionID)
	if err != nil {
		return NameOutcome{}, err
	}
	if !found || row.guard != before {
		return NameOutcome{Dropped: true}, nil
	}
	if change := decideName(row, obs); !change.person && !change.generated && !change.writes(row) {
		return NameOutcome{}, nil
	}
	tx, done, err := s.beginWithin(ctx)
	if err != nil {
		return NameOutcome{}, fmt.Errorf("begin name observation: %w", err)
	}
	defer done()
	defer rollbackTx(tx)
	outcome, err := commitObservationTx(ctx, tx, sessionID, before, obs, at)
	if err != nil {
		return NameOutcome{}, err
	}
	if err := tx.Commit(); err != nil {
		return NameOutcome{}, fmt.Errorf("commit name observation: %w", err)
	}
	return outcome, nil
}

// SetConversationIDNamed is SetConversationID for a hook that changes the
// conversation and carries its name: the two commit together, the name as the
// first observation of the new conversation. The name is dropped, and the id
// still changes, when the row moved on since before was taken.
func (s *Store) SetConversationIDNamed(ctx context.Context, sessionID, conversationID, source string, before NameGuard, obs NameObservation, at int64) (NameOutcome, error) {
	if sessionID == "" || conversationID == "" || at == 0 {
		return NameOutcome{}, errors.New("session id, conversation id and timestamp are required")
	}
	tx, done, err := s.beginWithin(ctx)
	if err != nil {
		return NameOutcome{}, fmt.Errorf("begin set conversation_id: %w", err)
	}
	defer done()
	defer rollbackTx(tx)
	if err := updateOneSessionTx(ctx, tx, sessionID, "conversation_id", setConversationSQL,
		[]any{conversationID, conversationID, conversationID, conversationID}); err != nil {
		return NameOutcome{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO events (session_id, at, kind, reason, payload)
		VALUES (?, ?, 'set_conversation_id', ?, ?)`, sessionID, at, source, conversationID); err != nil {
		return NameOutcome{}, fmt.Errorf("record set conversation_id event: %w", err)
	}
	after := before
	if before.ConversationID != "" && before.ConversationID != conversationID {
		after.Baseline, after.BaselineRead = "", false
	}
	after.ConversationID = conversationID
	outcome, err := commitObservationTx(ctx, tx, sessionID, after, obs, at)
	if err != nil {
		return NameOutcome{}, err
	}
	if err := tx.Commit(); err != nil {
		return NameOutcome{}, fmt.Errorf("commit set conversation_id: %w", err)
	}
	return outcome, nil
}

func commitObservationTx(ctx context.Context, tx *sql.Tx, sessionID string, before NameGuard, obs NameObservation, at int64) (NameOutcome, error) {
	row, found, err := readNamingRow(ctx, tx, sessionID)
	if err != nil {
		return NameOutcome{}, err
	}
	if !found || row.guard != before {
		return NameOutcome{Dropped: true}, nil
	}
	change := decideName(row, obs)
	var outcome NameOutcome
	switch {
	case change.person:
		outcome.Renamed, err = adoptChosenTx(ctx, tx, sessionID, row, obs, at)
	case change.generated && obs.Name != row.name:
		outcome.Renamed = true
		err = adoptNameTx(ctx, tx, sessionID, obs.Name, obs.Source, "harness", at)
	}
	if err != nil {
		return NameOutcome{}, err
	}
	if !change.writes(row) {
		return outcome, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET name_baseline = ?, name_baseline_read = ?, sent_names = ? WHERE id = ?`,
		change.baseline, change.baselineRead, encodeSentNames(change.sent), sessionID); err != nil {
		return NameOutcome{}, fmt.Errorf("write name baseline: %w", err)
	}
	return outcome, nil
}

// adoptChosenTx gives the row the name a person chose in the agent, whatever
// its name_source was, and drops a push that is due or unconfirmed. A name
// that collision suffixing resolves back to the present one renames nothing
// and still makes the row the user's.
func adoptChosenTx(ctx context.Context, tx *sql.Tx, sessionID string, row namingRow, obs NameObservation, at int64) (bool, error) {
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET pending_harness_name = NULL, pending_harness_name_at = NULL,
		push_due_name = NULL, push_due_reason = NULL, push_sends = 0, push_refused_recorded = 0, push_failed_recorded = 0,
		push_claim_owner = NULL, push_claim_revision = 0, push_claim_until = 0 WHERE id = ?`, sessionID); err != nil {
		return false, fmt.Errorf("drop rename push: %w", err)
	}
	if obs.Name != row.name {
		return true, adoptNameTx(ctx, tx, sessionID, obs.Name, obs.Source, "user", at)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET name_source = 'user', name_adopted = 1 WHERE id = ? AND name_source != 'user'`, sessionID); err != nil {
		return false, fmt.Errorf("freeze session name: %w", err)
	}
	return false, nil
}

func adoptNameTx(ctx context.Context, tx *sql.Tx, sessionID, name, source, nameSource string, at int64) error {
	slug, err := renameSlug(sessionID, name, at)
	if err != nil {
		return err
	}
	return writeRenameTx(ctx, tx, sessionID, name, slug, source, nameSource, true, at)
}

// RenameSessionByUser is RenameSession for a rename typed in deck. With
// forgetBaseline, the agent's name could not be read first, so the baseline
// becomes not read yet and the next observation cannot undo the rename.
func (s *Store) RenameSessionByUser(ctx context.Context, sessionID, newName string, forgetBaseline bool, at int64) error {
	slug, err := renameSlug(sessionID, newName, at)
	if err != nil {
		return err
	}
	tx, done, err := s.beginWithin(ctx)
	if err != nil {
		return fmt.Errorf("begin rename session: %w", err)
	}
	defer done()
	defer rollbackTx(tx)
	if err := writeRenameTx(ctx, tx, sessionID, newName, slug, "user", "user", false, at); err != nil {
		return err
	}
	if forgetBaseline {
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET name_baseline = '', name_baseline_read = 0 WHERE id = ?`, sessionID); err != nil {
			return fmt.Errorf("forget name baseline: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit rename session: %w", err)
	}
	return nil
}

// AddSentName records a name deck passed or pushed to the row's conversation,
// keeping the last 8.
func (s *Store) AddSentName(ctx context.Context, sessionID, name string) error {
	return s.editSentNames(ctx, sessionID, name, func(sent []string) []string {
		sent = append(sent, name)
		return sent[max(0, len(sent)-sentNamesKept):]
	})
}

// RemoveSentName takes back the newest entry of a name that was never sent.
func (s *Store) RemoveSentName(ctx context.Context, sessionID, name string) error {
	return s.editSentNames(ctx, sessionID, name, func(sent []string) []string {
		for i := len(sent) - 1; i >= 0; i-- {
			if sent[i] == name {
				return slices.Delete(sent, i, i+1)
			}
		}
		return sent
	})
}

func (s *Store) editSentNames(ctx context.Context, sessionID, name string, edit func([]string) []string) error {
	if sessionID == "" || name == "" {
		return errors.New("session id and sent name are required")
	}
	tx, done, err := s.beginWithin(ctx)
	if err != nil {
		return fmt.Errorf("begin sent name: %w", err)
	}
	defer done()
	defer rollbackTx(tx)
	var sent string
	if err := tx.QueryRowContext(ctx, `SELECT sent_names FROM sessions WHERE id = ?`, sessionID).Scan(&sent); err != nil {
		return fmt.Errorf("read sent names: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET sent_names = ? WHERE id = ?`,
		encodeSentNames(edit(decodeSentNames(sent))), sessionID); err != nil {
		return fmt.Errorf("write sent names: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit sent name: %w", err)
	}
	return nil
}

// decodeSentNames reads the sent_names column; anything it cannot read is no
// sent name.
func decodeSentNames(raw string) []string {
	var sent []string
	if json.Unmarshal([]byte(raw), &sent) != nil || len(sent) == 0 {
		return nil
	}
	return sent
}

func encodeSentNames(sent []string) string {
	if len(sent) == 0 {
		return "[]"
	}
	raw, err := json.Marshal(sent)
	if err != nil {
		return "[]"
	}
	return string(raw)
}
