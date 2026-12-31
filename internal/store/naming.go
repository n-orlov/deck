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

// NameRecord identifies the record of the agent's own store that a chosen name
// was read from: the file, the record's place in it and a checksum of its title.
type NameRecord struct {
	File   string `json:"file"`
	Offset int64  `json:"offset"`
	Sum    uint32 `json:"sum"`
	// End is where a record that a second one of the same rename can follow
	// ends, or 0. The white space after it does not count: it can still grow.
	End int64 `json:"end,omitempty"`
	// After is where the record before this one ended, for one that may be such
	// a second one because that record was out of the read, or 0. It says
	// something about the read, so it is not kept.
	After int64 `json:"-"`
}

// NameObservation is one answer read from an agent. Every name in it is in the
// comparison form the caller gives names (SPEC §8).
type NameObservation struct {
	// Observed reports that the agent's own store or hook answered. Without
	// it the baseline is left as it is.
	Observed bool
	// Chosen is the name a person chose, or "" for none.
	Chosen string
	// Record is the record Chosen was read from. It is zero for an agent that
	// does not tell its records apart.
	Record NameRecord
	// Unrecorded marks a Chosen name of an agent that does keep records, read
	// from somewhere else (a hook's payload). It may repeat a record deck has
	// read before, so it uses up no sent name.
	Unrecorded bool
	// Generated is a name the agent made up, or "" when there is none. It
	// only ever renames a derived or harness row.
	Generated string
	// FirstGenerated marks the Chosen name of an agent that does not say who
	// set a name: the first one of a conversation deck did not name is one it
	// made up.
	FirstGenerated bool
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
	sentState
}

// LeftCommand is a rename command deck typed into a pane of one launch and has
// sent no Enter after (SPEC §8, R538). The zero value is none. Name is the sent
// name it gives the agent. TypedAt is the Unix second just before deck typed it,
// 0 when unknown, and InputRecord what tmux knew then of a person's input to the
// pane (tmux.PaneInput, Untouched).
type LeftCommand struct {
	Command     string `json:"command,omitempty"`
	Name        string `json:"name,omitempty"`
	Pane        string `json:"pane,omitempty"`
	Generation  string `json:"generation,omitempty"`
	TypedAt     int64  `json:"typed_at,omitempty"`
	InputRecord string `json:"input_record,omitempty"`
}

// Untouched reports that no person can have typed into the command's pane since
// deck typed it, given the second of the last input and the input record as read
// now. Clocks count whole seconds, so input in the very second deck typed counts
// as later.
func (c LeftCommand) Untouched(lastInput int64, record string) bool {
	return record == c.InputRecord && record != "" && lastInput < c.TypedAt
}

// sentState is what the sent_names column keeps for the current conversation:
// the sent names not used up yet, the command deck has not submitted and, for
// an agent that tells its records apart, the last record read in each file. No
// file is forgotten while the conversation lasts: its old record would then
// pass for a new one.
type sentState struct {
	Sent []string     `json:"sent"`
	Read []NameRecord `json:"read,omitempty"`
	Left LeftCommand  `json:"left"`
}

// namingChange is what the rules make of one observation of one row.
type namingChange struct {
	person, generated bool
	baseline          string
	baselineRead      bool
	sentState
}

func (c namingChange) renames() bool { return c.person || c.generated }

func (c namingChange) writes(row namingRow) bool {
	return c.baseline != row.guard.Baseline || c.baselineRead != row.guard.BaselineRead ||
		!slices.Equal(c.Sent, row.Sent) || !slices.Equal(c.Read, row.Read) || c.Left != row.Left
}

// leftAfter is the command still unsubmitted after a change to row: none once
// the agent has reported its name for the last time deck gave it, or a person
// renamed inside the agent. Either way the composer was submitted since.
func leftAfter(row namingRow, change namingChange) LeftCommand {
	name := change.Left.Name
	usedUp := slices.Contains(row.Sent, name) && !slices.Contains(change.Sent, name)
	if change.person || usedUp {
		return LeftCommand{}
	}
	return change.Left
}

// decideName applies R536's rules to one observation of one row.
func decideName(row namingRow, obs NameObservation) namingChange {
	change := namingChange{baseline: row.guard.Baseline, baselineRead: row.guard.BaselineRead, sentState: row.sentState}
	// A record read before says nothing new: it uses up no sent name, renames
	// nothing and leaves a baseline that is read.
	reread := obs.Chosen != "" && row.hasRead(obs.Record)
	switch {
	case firstTitle(row, obs):
		made := obs
		made.Generated = obs.Chosen
		change.generated = generatedRename(row, made)
	case obs.Chosen == "":
		change.generated = generatedRename(row, obs)
	case !reread:
		change.person = observeChosen(&change.sentState, row, obs)
	}
	if becomesBaseline(row, obs, reread) {
		change.baseline, change.baselineRead = obs.Chosen, true
	}
	change.Left = leftAfter(row, change)
	return change
}

// firstTitle reports whether obs is the title the agent itself gave a
// conversation: the first name of one deck passed or pushed no name to.
func firstTitle(row namingRow, obs NameObservation) bool {
	return obs.FirstGenerated && obs.Chosen != "" && row.guard.Baseline == "" && len(row.Sent) == 0
}

// observeChosen takes one new observation of a chosen name into state and
// reports whether it is a person's rename.
func observeChosen(state *sentState, row namingRow, obs NameObservation) bool {
	echo := slices.Contains(row.Sent, obs.Chosen)
	if !obs.Unrecorded {
		state.Sent, echo = observeSentName(row.Sent, obs.Chosen)
	}
	state.Read = readRecord(row.Read, obs.Record)
	repeat := row.guard.BaselineRead && obs.Chosen == row.guard.Baseline
	return !echo && !repeat && personRename(row, obs)
}

// becomesBaseline reports whether an observation becomes the baseline: every
// one does, except that none never replaces a name and a record read before
// never replaces a baseline.
func becomesBaseline(row namingRow, obs NameObservation, reread bool) bool {
	if !obs.Observed {
		return false
	}
	return !row.guard.BaselineRead || (obs.Chosen != "" && !reread)
}

// hasRead reports whether record is not after the last one read in its file.
func (s sentState) hasRead(record NameRecord) bool {
	at := slices.IndexFunc(s.Read, func(last NameRecord) bool { return last.File == record.File })
	return at >= 0 && (record.Offset < s.Read[at].Offset || record.sameRename(s.Read[at]))
}

// sameRename reports whether record is last, or the second record of its
// rename seen without the first.
func (record NameRecord) sameRename(last NameRecord) bool {
	return record.Sum == last.Sum &&
		(record.Offset == last.Offset || (record.After != 0 && record.After == last.End))
}

// readRecord is read with record as the last one of its file.
func readRecord(read []NameRecord, record NameRecord) []NameRecord {
	if record.File == "" {
		return read
	}
	out := slices.DeleteFunc(slices.Clone(read), func(r NameRecord) bool { return r.File == record.File })
	return append(out, record)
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

// observeSentName uses up the oldest sent entry of an observed name and reports
// whether there was one. Any new observation of the name does, one that repeats
// the baseline included, and nothing puts a used name back.
func observeSentName(sent []string, name string) (rest []string, echo bool) {
	at := slices.Index(sent, name)
	if at < 0 {
		return sent, false
	}
	return slices.Delete(slices.Clone(sent), at, at+1), true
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
	row.sentState = decodeSentState(sent)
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
	outcome, err := s.namingTx(ctx, "name observation", func(tx *sql.Tx) (NameOutcome, error) {
		return commitObservationTx(ctx, tx, sessionID, before, obs, at)
	})
	s.announceName(ctx, outcome.Renamed, sessionID)
	return outcome, err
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
	outcome, err := s.namingTx(ctx, "set conversation_id", func(tx *sql.Tx) (NameOutcome, error) {
		return setConversationNamedTx(ctx, tx, sessionID, conversationID, source, before, obs, at)
	})
	s.announceName(ctx, outcome.Renamed, sessionID)
	return outcome, s.announce(ctx, err, ContextChange{Field: ContextConversationID, SessionID: sessionID})
}

func setConversationNamedTx(ctx context.Context, tx *sql.Tx, sessionID, conversationID, source string, before NameGuard, obs NameObservation, at int64) (NameOutcome, error) {
	// The new id resets the baseline, so the guard is compared before it.
	row, found, err := readNamingRow(ctx, tx, sessionID)
	if err != nil {
		return NameOutcome{}, err
	}
	current := found && row.guard == before
	if err := updateOneSessionTx(ctx, tx, sessionID, "conversation_id", setConversationSQL,
		setConversationArgs(conversationID)); err != nil {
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
		change.baseline, change.baselineRead, encodeSentState(change.sentState), sessionID); err != nil {
		return NameOutcome{}, fmt.Errorf("write name baseline: %w", err)
	}
	return outcome, nil
}

// adoptChosenTx gives the row the name a person chose in the agent, whatever
// its name_source was, and drops a push that is due or unconfirmed. A name
// that collision suffixing resolves back to the present one renames nothing
// and still makes the row the user's.
func adoptChosenTx(ctx context.Context, tx *sql.Tx, sessionID string, row namingRow, obs NameObservation, at int64) (bool, error) {
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET `+noPushSQL+`,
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
	err := s.renameByUser(ctx, sessionID, newName, forgetBaseline, at)
	return s.announce(ctx, err, ContextChange{Field: ContextName, SessionID: sessionID})
}

// renameByUser is RenameSessionByUser's transaction.
func (s *Store) renameByUser(ctx context.Context, sessionID, newName string, forgetBaseline bool, at int64) error {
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
	if err := replaceNamingStateTx(ctx, tx, sessionID, forgetBaseline); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit rename session: %w", err)
	}
	return nil
}

// replaceNamingStateTx is what a deck rename replaces: the due name of the one
// before it (R538), whose push starts with no send and no event while a claim
// on the old revision stays its owner's, and with forgetBaseline the baseline.
func replaceNamingStateTx(ctx context.Context, tx *sql.Tx, sessionID string, forgetBaseline bool) error {
	query := `UPDATE sessions SET ` + noPushSQL
	if forgetBaseline {
		query += `, name_baseline = '', name_baseline_read = 0`
	}
	if _, err := tx.ExecContext(ctx, query+` WHERE id = ?`, sessionID); err != nil {
		return fmt.Errorf("replace naming state: %w", err)
	}
	return nil
}

// AddSentName records a name deck passed or pushed to the row's conversation,
// keeping the last 8 that are not seen yet.
func (s *Store) AddSentName(ctx context.Context, sessionID, name string) error {
	return s.editSentNames(ctx, sessionID, name, func(sent []string) []string {
		return appendSent(sent, name)
	})
}

func appendSent(sent []string, name string) []string {
	sent = append(sent, name)
	return sent[max(0, len(sent)-sentNamesKept):]
}

// RemoveSentName takes back the newest entry of a name that was never sent.
func (s *Store) RemoveSentName(ctx context.Context, sessionID, name string) error {
	return s.editSentNames(ctx, sessionID, name, func(sent []string) []string {
		return removeSent(sent, name)
	})
}

// removeSent is sent without its newest entry of name.
func removeSent(sent []string, name string) []string {
	for i := len(sent) - 1; i >= 0; i-- {
		if sent[i] == name {
			return slices.Delete(sent, i, i+1)
		}
	}
	return sent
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
	if err := editSentNamesTx(ctx, tx, sessionID, edit); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit sent name: %w", err)
	}
	return nil
}

// SetLeftCommand records the command deck is about to type, or has not
// submitted after all; the zero value forgets it. It reports false, writing
// nothing, when g no longer holds: what another attempt kept stays.
func (s *Store) SetLeftCommand(ctx context.Context, g CommandGuard, left LeftCommand) (bool, error) {
	if g.SessionID == "" {
		return false, errors.New("session id is required")
	}
	kept := false
	err := s.sendTx(ctx, "keep typed command", func(tx *sql.Tx) error {
		held, err := commandGuardHeldTx(ctx, tx, g)
		if err != nil || !held {
			return err
		}
		kept = true
		return editSentStateTx(ctx, tx, g.SessionID, func(state sentState) sentState {
			state.Left = left
			return state
		})
	})
	return kept && err == nil, err
}

func editSentNamesTx(ctx context.Context, tx *sql.Tx, sessionID string, edit func([]string) []string) error {
	return editSentStateTx(ctx, tx, sessionID, func(state sentState) sentState {
		state.Sent = edit(state.Sent)
		return state
	})
}

func editSentStateTx(ctx context.Context, tx *sql.Tx, sessionID string, edit func(sentState) sentState) error {
	var sent string
	if err := tx.QueryRowContext(ctx, `SELECT sent_names FROM sessions WHERE id = ?`, sessionID).Scan(&sent); err != nil {
		return fmt.Errorf("read sent names: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET sent_names = ? WHERE id = ?`,
		encodeSentState(edit(decodeSentState(sent))), sessionID); err != nil {
		return fmt.Errorf("write sent names: %w", err)
	}
	return nil
}

// decodeSentState reads the sent_names column: a list of names, or an object
// once a record has been read or a command is unsubmitted. Anything it cannot
// read is nothing.
func decodeSentState(raw string) sentState {
	var state sentState
	if json.Unmarshal([]byte(raw), &state.Sent) == nil {
		return state
	}
	if json.Unmarshal([]byte(raw), &state) != nil {
		return sentState{}
	}
	return state
}

func encodeSentState(state sentState) string {
	var value any = state
	if len(state.Read) == 0 && state.Left == (LeftCommand{}) {
		value = state.Sent
		if len(state.Sent) == 0 {
			return "[]"
		}
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return "[]"
	}
	return string(raw)
}
