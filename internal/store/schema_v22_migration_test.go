package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"reflect"
	"testing"
)

// v22Column is one PRAGMA table_info row without its name.
type v22Column struct {
	Type    string
	NotNull bool
	Default sql.NullString
}

// schemaV22Columns is what schema 22 adds to sessions (R535).
func schemaV22Columns() map[string]v22Column {
	text := func(def string) v22Column {
		return v22Column{"TEXT", true, sql.NullString{String: def, Valid: true}}
	}
	nullable := v22Column{Type: "TEXT"}
	integer := v22Column{"INTEGER", true, sql.NullString{String: "0", Valid: true}}
	return map[string]v22Column{
		"name_baseline": text("''"), "name_baseline_read": integer,
		"sent_names": text("'[]'"), "rename_revision": integer,
		"push_due_name": nullable, "push_due_reason": nullable, "push_sends": integer,
		"push_refused_recorded": integer, "push_failed_recorded": integer,
		"push_claim_owner": nullable, "push_claim_revision": integer, "push_claim_until": integer,
		"pane_lock_owner": nullable, "pane_lock_until": integer,
		"conversation_used": integer, "resume_pin_used": integer,
	}
}

func v22TableColumns(t *testing.T, db *sql.DB) map[string]v22Column {
	t.Helper()
	rows, err := db.Query(`PRAGMA table_info(sessions)`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	columns := map[string]v22Column{}
	for rows.Next() {
		var cid, pk int
		var name string
		var c v22Column
		if err := rows.Scan(&cid, &name, &c.Type, &c.NotNull, &c.Default, &pk); err != nil {
			t.Fatal(err)
		}
		columns[name] = c
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return columns
}

type v21Row struct {
	name, nameSource, status  string
	conversation, resumedByID sql.NullString
}

func v21Rows(t *testing.T, db *sql.DB) map[string]v21Row {
	t.Helper()
	rows, err := db.Query(`SELECT id, name, name_source, status, conversation_id, resume_pin FROM sessions`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string]v21Row{}
	for rows.Next() {
		var id string
		var r v21Row
		if err := rows.Scan(&id, &r.name, &r.nameSource, &r.status, &r.conversation, &r.resumedByID); err != nil {
			t.Fatal(err)
		}
		got[id] = r
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return got
}

// buildSchemaV21Fixture writes a schema 21 database holding rows without a
// stored last message or a prompt event: one per name source, one of them
// with a locked conversation.
func buildSchemaV21Fixture(t *testing.T, path string) map[string]v21Row {
	t.Helper()
	fixture, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer fixture.Close()
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := fixture.Exec(statement, args...); err != nil {
			t.Fatalf("build schema 21 fixture: %v", err)
		}
	}
	for _, rung := range [][]string{schemaV1, schemaV2, schemaV3, schemaV4, schemaV5, schemaV6, schemaV7, schemaV8, schemaV9, schemaV10, schemaV11, schemaV12, schemaV13, schemaV14, schemaV15, schemaV16, schemaV17, schemaV18, schemaV19, schemaV20, schemaV21} {
		for _, statement := range rung {
			exec(statement)
		}
	}
	exec(`INSERT INTO meta (key, version) VALUES ('schema_version', 21)`)
	null := sql.NullString{}
	value := func(s string) sql.NullString { return sql.NullString{String: s, Valid: true} }
	rows := map[string]v21Row{
		"typed":   {"Typed name", "user", "idle", value("conv-1"), null},
		"derived": {"deck", "derived", "stopped", null, null},
		"harness": {"From the agent", "harness", "waiting", value("conv-3"), value("conv-locked")},
	}
	for id, r := range rows {
		exec(`INSERT INTO sessions (id, name, slug, cwd, agent, captured_path, status, status_source, status_at, created_at, name_source, conversation_id, resume_pin)
			VALUES (?, ?, ?, '/w', 'claude', '/bin', ?, 'hook', 5, 1, ?, ?, ?)`,
			id, r.name, id, r.status, r.nameSource, r.conversation, r.resumedByID)
		exec(`INSERT INTO events (session_id, at, kind) VALUES (?, 2, 'session_start')`, id)
	}
	return rows
}

// TestSchemaV22MigratesAV21Database: a schema 21 database holding none of the
// R535 columns gains them with the stated types and defaults, its rows read as
// knowing nothing yet, and what they held before is unchanged. The fixture
// stops at schemaV21, so the test fails against the v21 code.
func TestSchemaV22MigratesAV21Database(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "state.db")
	want := buildSchemaV21Fixture(t, path)
	pre, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	before := v22TableColumns(t, pre)
	_ = pre.Close()
	for name := range schemaV22Columns() {
		if _, ok := before[name]; ok {
			t.Fatalf("the v21 fixture already has sessions.%s", name)
		}
	}

	st, err := OpenPath(home, path)
	if err != nil {
		t.Fatalf("open v21 fixture for migration: %v", err)
	}
	defer st.Close()

	var version int
	if err := st.DB().QueryRow(`SELECT version FROM meta WHERE key = 'schema_version'`).Scan(&version); err != nil || version != SchemaVersion {
		t.Fatalf("migrated version = %d, %v; want %d", version, err, SchemaVersion)
	}
	after := v22TableColumns(t, st.DB())
	for name, column := range schemaV22Columns() {
		if got, ok := after[name]; !ok || got != column {
			t.Errorf("sessions.%s = %+v (present %v), want %+v", name, got, ok, column)
		}
	}
	// Later rungs add unfinished_from (v23) and seven columns (v24).
	const addedLater = 1 + 7
	if len(after) != len(before)+len(schemaV22Columns())+addedLater {
		t.Errorf("sessions has %d columns, want the %d of v21, %d of v22 and %d of later rungs", len(after), len(before), len(schemaV22Columns()), addedLater)
	}

	var unread, total int
	if err := st.DB().QueryRow(`SELECT count(*) FILTER (WHERE
			name_baseline_read = 0 AND name_baseline = '' AND sent_names = '[]' AND rename_revision = 0
			AND push_due_name IS NULL AND push_due_reason IS NULL AND push_sends = 0
			AND push_refused_recorded = 0 AND push_failed_recorded = 0
			AND push_claim_owner IS NULL AND push_claim_revision = 0 AND push_claim_until = 0
			AND pane_lock_owner IS NULL AND pane_lock_until = 0
			AND conversation_used = 0 AND resume_pin_used = 0), count(*) FROM sessions`).Scan(&unread, &total); err != nil {
		t.Fatal(err)
	}
	if unread != len(want) || total != len(want) {
		t.Fatalf("%d of %d migrated rows read as knowing nothing yet, want all %d", unread, total, len(want))
	}
	if got := v21Rows(t, st.DB()); !reflect.DeepEqual(got, want) {
		t.Fatalf("rows after migration = %+v, want %+v", got, want)
	}
}

// TestSchemaV22FreshAndMigratedSessionsColumnsMatch: a new database and a
// migrated schema 21 one end with the same sessions columns.
func TestSchemaV22FreshAndMigratedSessionsColumnsMatch(t *testing.T) {
	open := func(home, path string) map[string]v22Column {
		st, err := OpenPath(home, path)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		return v22TableColumns(t, st.DB())
	}
	freshHome, oldHome := t.TempDir(), t.TempDir()
	oldPath := filepath.Join(oldHome, "state.db")
	buildSchemaV21Fixture(t, oldPath)
	fresh := open(freshHome, filepath.Join(freshHome, "state.db"))
	migrated := open(oldHome, oldPath)
	if !reflect.DeepEqual(fresh, migrated) {
		t.Fatalf("fresh sessions columns = %+v\nmigrated = %+v", fresh, migrated)
	}
	for name := range schemaV22Columns() {
		if _, ok := fresh[name]; !ok {
			t.Errorf("fresh database has no sessions.%s", name)
		}
	}
}

// TestSchemaV22MarksConversationsThatHadAMessage: at the upgrade a row with a
// stored last message or a user_prompt_submitted event has its current id, and
// a locked one, marked as used (R542). Rows with neither stay unmarked.
func TestSchemaV22MarksConversationsThatHadAMessage(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "state.db")
	buildSchemaV21Fixture(t, path)
	fixture, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []struct {
		id, lastMessage, event   string
		conversation, lockedInto any
	}{
		{id: "said", lastMessage: "done", conversation: "conv-s"},
		{id: "said-locked", lastMessage: "done", conversation: "conv-sl", lockedInto: "conv-pin-1"},
		{id: "prompted", event: "user_prompt_submitted", conversation: "conv-p"},
		{id: "prompted-locked", event: "user_prompt_submitted", conversation: "conv-pl", lockedInto: "conv-pin-2"},
		{id: "said-without-id", lastMessage: "done"},
		{id: "superseded-only", event: "user_prompt_submitted.superseded", conversation: "conv-x", lockedInto: "conv-pin-3"},
		{id: "empty-message", conversation: "conv-e"},
	} {
		if _, err := fixture.Exec(`INSERT INTO sessions (id, name, slug, cwd, agent, captured_path, status, status_source, status_at, created_at, conversation_id, resume_pin, last_message)
			VALUES (?, ?, ?, '/w', 'claude', '/bin', 'idle', 'hook', 5, 1, ?, ?, ?)`,
			r.id, r.id, r.id, r.conversation, r.lockedInto, r.lastMessage); err != nil {
			t.Fatal(err)
		}
		if r.event != "" {
			if _, err := fixture.Exec(`INSERT INTO events (session_id, at, kind) VALUES (?, 3, ?)`, r.id, r.event); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := fixture.Close(); err != nil {
		t.Fatal(err)
	}

	st, err := OpenPath(home, path)
	if err != nil {
		t.Fatalf("open v21 fixture for migration: %v", err)
	}
	defer st.Close()

	want := map[string][2]bool{
		"said": {true, false}, "said-locked": {true, true},
		"prompted": {true, false}, "prompted-locked": {true, true},
		"said-without-id": {false, false}, "superseded-only": {false, false}, "empty-message": {false, false},
		"typed": {false, false}, "derived": {false, false}, "harness": {false, false},
	}
	for id, marks := range want {
		session, err := st.GetSession(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if got := [2]bool{session.ConversationUsed, session.ResumePinUsed}; got != marks {
			t.Errorf("%s: used (current, locked) = %v, want %v", id, got, marks)
		}
	}
}
