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
	sent                      []sentName
}

// sentName is one entry of the sent_names column. Repeat marks a name that is
// used up, but by a read that only repeated the baseline while a name sent
// before it was unseen: that read may have been the agent's old name, with the
// echo still to come. The next other name read decides (settleRepeats).
type sentName struct {
	Name   string `json:"name"`
	Repeat bool   `json:"repeat,omitempty"`
}

// namingChange is what the rules make of one observation of one row.
type namingChange struct {
	person, generated bool
	baseline          string
	baselineRead      bool
	sent              []sentName
}

func (c namingChange) renames() bool { return c.person || c.generated }

func (c namingChange) writes(row namingRow) bool {
	return c.baseline != row.guard.Baseline || c.baselineRead != row.guard.BaselineRead || !slices.Equal(c.sent, row.sent)
}

// decideName applies R536's rules to one observation of one row.
func decideName(row namingRow, obs NameObservation) namingChange {
	change := namingChange{baseline: row.guard.Baseline, baselineRead: row.guard.BaselineRead, sent: row.sent}
	repeat := row.guard.BaselineRead && obs.Chosen == row.guard.Baseline
	if obs.Chosen != "" {
		var echo bool
		change.sent, echo = observeSentName(row.sent, obs.Chosen, repeat)
		change.person = !echo && !repeat && personRename(row, obs)
	}
	change.generated = obs.Chosen == "" && generatedRename(row, obs)
	// Every observation becomes the baseline, except that none never
	// replaces a name.
	if obs.Observed && (obs.Chosen != "" || !row.guard.BaselineRead) {
		change.baseline, change.baselineRead = obs.Chosen, true
	}
	return change
}

// personRename reports whether a chosen name that is neither the baseline nor a
// sent name renames the row. A user row's first observation only sets the
// baseline, and a name that makes no slug cannot name a row.
func personRename(row namingRow, obs NameObservation) bool {
	firstOfUserRow := row.nameSource == "user" && !row.guard.BaselineRead
	return !firstOfUserRow && obs.Chosen != obs.RowName && Slug(obs.Name) != ""
}

// generatedRename reports whether a name the agent made up renames the row: a
// derived or harness one with no pushed name waiting for its echo.
func generatedRename(row namingRow, obs NameObservation) bool {
	return obs.Generated != "" && obs.Generated != obs.RowName && Slug(obs.Name) != "" &&
		row.nameSource != "user" && row.pending == ""
}

// observeSentName uses up the oldest unseen sent entry of an observed name and
// reports whether there was one. repeat reports that the observation only
// repeats the baseline.
func observeSentName(sent []sentName, name string, repeat bool) (rest []sentName, echo bool) {
	rest = settleRepeats(sent, name)
	at := unseenIndex(rest, name)
	if at < 0 {
		return rest, false
	}
	if repeat && slices.ContainsFunc(rest[:at], func(e sentName) bool { return !e.Repeat }) {
		rest[at].Repeat = true
		return rest, true
	}
	return slices.Delete(rest, at, at+1), true
}

// settleRepeats decides the entries marked Repeat once another name is
// observed. If that is the echo of a name sent before the entry, the read that
// marked it was too early to be its echo, so it is unseen again. Otherwise the
// read was its echo and the entry goes.
func settleRepeats(sent []sentName, observed string) []sentName {
	settled := make([]sentName, 0, len(sent))
	for i, entry := range sent {
		if entry.Repeat && entry.Name != observed {
			if unseenIndex(sent[:i], observed) < 0 {
				continue
			}
			entry.Repeat = false
		}
		settled = append(settled, entry)
	}
	return settled
}

func unseenIndex(sent []sentName, name string) int {
	return slices.Index(sent, sentName{Name: name})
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
	if change := decideName(row, obs); !change.renames() && !change.writes(row) {
		return NameOutcome{}, nil
	}
	return s.namingTx(ctx, "name observation", func(tx *sql.Tx) (NameOutcome, error) {
		return commitObservationTx(ctx, tx, sessionID, before, obs, at)
	})
}

// namingTx runs write in one transaction. An error takes back all of it and
// reports no outcome.
func (s *Store) namingTx(ctx context.Context, what string, write func(*sql.Tx) (NameOutcome, error)) (NameOutcome, error) {
	tx, done, err := s.beginWithin(ctx)
	if err != nil {
		return NameOutcome{}, fmt.Errorf("begin %s: %w", what, err)
	}
	defer done()
	defer rollbackTx(tx)
	outcome, err := write(tx)
	if err != nil {
		return NameOutcome{}, err
	}
	if err := tx.Commit(); err != nil {
		return NameOutcome{}, fmt.Errorf("commit %s: %w", what, err)
	}
	return outcome, nil
}

// SetConversationIDNamed is SetConversationID for a hook that changes the
// conversation and carries its name: the two commit together, the name as the
// first observation of the new conversation, and an error commits neither. When
// the row moved on since before was taken, the name is dropped and only the id
// changes.
func (s *Store) SetConversationIDNamed(ctx context.Context, sessionID, conversationID, source string, before NameGuard, obs NameObservation, at int64) (NameOutcome, error) {
	if sessionID == "" || conversationID == "" || at == 0 {
		return NameOutcome{}, errors.New("session id, conversation id and timestamp are required")
	}
	return s.namingTx(ctx, "set conversation_id", func(tx *sql.Tx) (NameOutcome, error) {
		return setConversationNamedTx(ctx, tx, sessionID, conversationID, source, before, obs, at)
	})
}

func setConversationNamedTx(ctx context.Context, tx *sql.Tx, sessionID, conversationID, source string, before NameGuard, obs NameObservation, at int64) (NameOutcome, error) {
	// The new id resets the baseline, so the guard is compared before it.
	row, found, err := readNamingRow(ctx, tx, sessionID)
	if err != nil {
		return NameOutcome{}, err
	}
	current := found && row.guard == before
	if err := updateOneSessionTx(ctx, tx, sessionID, "conversation_id", setConversationSQL,
		[]any{conversationID, conversationID, conversationID, conversationID}); err != nil {
		return NameOutcome{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO events (session_id, at, kind, reason, payload)
		VALUES (?, ?, 'set_conversation_id', ?, ?)`, sessionID, at, source, conversationID); err != nil {
		return NameOutcome{}, fmt.Errorf("record set conversation_id event: %w", err)
	}
	if !current {
		return NameOutcome{Dropped: true}, nil
	}
	row, _, err = readNamingRow(ctx, tx, sessionID)
	if err != nil {
		return NameOutcome{}, err
	}
	return applyObservationTx(ctx, tx, sessionID, row, obs, at)
}

func commitObservationTx(ctx context.Context, tx *sql.Tx, sessionID string, before NameGuard, obs NameObservation, at int64) (NameOutcome, error) {
	row, found, err := readNamingRow(ctx, tx, sessionID)
	if err != nil {
		return NameOutcome{}, err
	}
	if !found || row.guard != before {
		return NameOutcome{Dropped: true}, nil
	}
	return applyObservationTx(ctx, tx, sessionID, row, obs, at)
}

// applyObservationTx writes what the rules make of obs for row, the row as this
// transaction reads it.
func applyObservationTx(ctx context.Context, tx *sql.Tx, sessionID string, row namingRow, obs NameObservation, at int64) (NameOutcome, error) {
	change := decideName(row, obs)
	var outcome NameOutcome
	var err error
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
// keeping the last 8 that are not seen yet.
func (s *Store) AddSentName(ctx context.Context, sessionID, name string) error {
	return s.editSentNames(ctx, sessionID, name, func(sent []sentName) []sentName {
		sent = append(sent, sentName{Name: name})
		for unseen, i := 0, len(sent)-1; i >= 0; i-- {
			if !sent[i].Repeat {
				unseen++
			}
			if unseen == sentNamesKept {
				return sent[i:]
			}
		}
		return sent
	})
}

// RemoveSentName takes back the newest entry of a name that was never sent.
func (s *Store) RemoveSentName(ctx context.Context, sessionID, name string) error {
	return s.editSentNames(ctx, sessionID, name, func(sent []sentName) []sentName {
		for i := len(sent) - 1; i >= 0; i-- {
			if sent[i].Name == name {
				return slices.Delete(sent, i, i+1)
			}
		}
		return sent
	})
}

func (s *Store) editSentNames(ctx context.Context, sessionID, name string, edit func([]sentName) []sentName) error {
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
func decodeSentNames(raw string) []sentName {
	var sent []sentName
	if json.Unmarshal([]byte(raw), &sent) != nil {
		return nil
	}
	return sent
}

// unseenSentNames is the names in the sent_names column that no observation
// has used up.
func unseenSentNames(raw string) []string {
	var names []string
	for _, entry := range decodeSentNames(raw) {
		if !entry.Repeat {
			names = append(names, entry.Name)
		}
	}
	return names
}

func encodeSentNames(sent []sentName) string {
	if len(sent) == 0 {
		return "[]"
	}
	raw, err := json.Marshal(sent)
	if err != nil {
		return "[]"
	}
	return string(raw)
}
