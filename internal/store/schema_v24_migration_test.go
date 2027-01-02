package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// buildSchemaV23Fixture writes a schema 23 database: the rows of
// buildSchemaV22Fixture, a sensitive row holding both texts, an unfinished one,
// an event and a record of a move.
func buildSchemaV23Fixture(t *testing.T, path string) {
	t.Helper()
	buildSchemaV22Fixture(t, path)
	fixture, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer fixture.Close()
	statements := append(slices.Clone(schemaV23),
		`UPDATE meta SET version = 23 WHERE key = 'schema_version'`,
		`UPDATE sessions SET sensitive = 1, last_message = 'said', crash_tail = 'tail' WHERE id = 'idle'`,
		`UPDATE sessions SET unfinished_from = 'work' WHERE id = 'expired'`,
		`INSERT INTO events (session_id, at, kind, reason, payload) VALUES ('idle', 5, 'stop', 'hook', 'said')`,
		`INSERT INTO moved_sessions (session_id, to_profile, name, moved_at) VALUES ('deleted', 'work', 'deleted', 7)`,
	)
	for _, statement := range statements {
		if _, err := fixture.Exec(statement); err != nil {
			t.Fatalf("build schema 23 fixture: %v", err)
		}
	}
}

// dumpRows is every row query returns, each value with its type.
func dumpRows(t *testing.T, db *sql.DB, query string) [][]any {
	t.Helper()
	rows, err := db.Query(query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var got [][]any
	for rows.Next() {
		values := make([]any, len(columns))
		into := make([]any, len(columns))
		for i := range values {
			into[i] = &values[i]
		}
		if err := rows.Scan(into...); err != nil {
			t.Fatal(err)
		}
		got = append(got, values)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return got
}

// TestSchemaV24MigratesAV23Database: a schema 23 database keeps every value of
// every row, and its sessions read as unwrapped, not being erased and without a
// channel.
func TestSchemaV24MigratesAV23Database(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "state.db")
	buildSchemaV23Fixture(t, path)
	pre, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	var columns []string
	for column := range v22TableColumns(t, pre) {
		columns = append(columns, column)
	}
	slices.Sort(columns)
	queries := []string{
		`SELECT ` + strings.Join(columns, ", ") + ` FROM sessions ORDER BY id`,
		`SELECT * FROM events ORDER BY seq`,
		`SELECT * FROM moved_sessions ORDER BY session_id`,
	}
	var want [][][]any
	for _, query := range queries {
		want = append(want, dumpRows(t, pre, query))
	}
	_ = pre.Close()
	if len(want[0]) != 3 || len(want[1]) != 1 || len(want[2]) != 1 {
		t.Fatalf("fixture rows = %d sessions, %d events, %d moves", len(want[0]), len(want[1]), len(want[2]))
	}

	st, err := OpenPath(home, path)
	if err != nil {
		t.Fatalf("open v23 fixture for migration: %v", err)
	}
	defer st.Close()
	var version int
	if err := st.DB().QueryRow(`SELECT version FROM meta WHERE key = 'schema_version'`).Scan(&version); err != nil || version != 24 {
		t.Fatalf("migrated version = %d, %v; want 24", version, err)
	}
	for i, query := range queries {
		if got := dumpRows(t, st.DB(), query); !reflect.DeepEqual(got, want[i]) {
			t.Errorf("%s after migration = %v, want %v", query, got, want[i])
		}
	}
	defaults := dumpRows(t, st.DB(), `SELECT DISTINCT wrapper, wrapper_writes, erase_mark, channel_dir,
		channel_launched_at, channel_recorded, channel_dropped_at FROM sessions`)
	if want := [][]any{{"[]", int64(0), nil, nil, int64(0), "[]", int64(0)}}; !reflect.DeepEqual(defaults, want) {
		t.Errorf("new columns of the migrated rows = %v, want %v", defaults, want)
	}
}

// TestSchemaV24FreshAndMigratedDatabasesMatch: a new database and a migrated
// schema 23 one hold the same tables, columns, indexes and triggers.
func TestSchemaV24FreshAndMigratedDatabasesMatch(t *testing.T) {
	open := func(home, path string) ([][]any, map[string]v22Column) {
		st, err := OpenPath(home, path)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		return dumpRows(t, st.DB(), `SELECT type, name, tbl_name, sql FROM sqlite_master ORDER BY type, name`), v22TableColumns(t, st.DB())
	}
	freshHome, oldHome := t.TempDir(), t.TempDir()
	oldPath := filepath.Join(oldHome, "state.db")
	buildSchemaV23Fixture(t, oldPath)
	fresh, freshColumns := open(freshHome, filepath.Join(freshHome, "state.db"))
	migrated, migratedColumns := open(oldHome, oldPath)
	if !reflect.DeepEqual(fresh, migrated) || !reflect.DeepEqual(freshColumns, migratedColumns) {
		t.Fatalf("fresh = %v %+v\nmigrated = %v %+v", fresh, freshColumns, migrated, migratedColumns)
	}
	var names []string
	for _, object := range fresh {
		names = append(names, object[1].(string))
	}
	for _, name := range []string{"sessions_refuse_unwrapped_launch", "sessions_refuse_unwrapped_tombstone", "sessions_refuse_erased_launch", "sessions_refuse_erased_tombstone"} {
		if !slices.Contains(names, name) {
			t.Errorf("fresh database has no trigger %s, only %v", name, names)
		}
	}
}

// The launch lease UPDATE of casAcquireLeaseTx and the tombstone UPDATE of
// sourceMove.tombstone exactly as cfd09c6228a issues them, kept here as text so
// that a change to this release's statements does not change what is tested.
const (
	cfdLeaseSQL = `UPDATE sessions
		 SET status = 'starting', killed_by_user = 0,
		     pane_exit_status = NULL, crash_tail = NULL,
		     launch_lease_owner = ?, launch_lease_until = ?
		 WHERE id = ? AND status = ?
		   AND launch_lease_owner IS ?
		   AND launch_lease_until = ?`
	cfdTombstoneSQL = `UPDATE sessions SET deleted_at = ? WHERE id = ?`
)

// cfdRefusal runs statement as the earlier release would, on a connection that
// opened the database before the migration, and returns the trigger's message,
// "" when the statement was accepted and wrote its row.
func cfdRefusal(t *testing.T, old *sql.DB, statement string, args ...any) string {
	t.Helper()
	result, err := old.Exec(statement, args...)
	if err != nil {
		if !strings.Contains(err.Error(), "deck: this session ") {
			t.Fatalf("%s: %v, want a trigger's refusal", statement, err)
		}
		return err.Error()
	}
	if affected, err := result.RowsAffected(); err != nil || affected != 1 {
		t.Fatalf("%s wrote %d rows, %v", statement, affected, err)
	}
	return ""
}

func cfdLease(t *testing.T, old *sql.DB, id string) string {
	t.Helper()
	return cfdRefusal(t, old, cfdLeaseSQL, "2@boot#new", int64(1_000_000_000), id, "stopped", nil, int64(0))
}

const testWrapper = `["/opt/wrap","--rm"]`

// openBesideCFD opens a schema 23 database as a deck of cfd09c6228a does, then
// migrates it under that connection, and seeds four stopped rows: plain,
// wrapped, marked for erase, and both.
func openBesideCFD(t *testing.T) (*sql.DB, *Store) {
	t.Helper()
	home := t.TempDir()
	path := filepath.Join(home, "state.db")
	buildSchemaV23Fixture(t, path)
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	old.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = old.Close() })
	if _, err := old.Exec(`PRAGMA foreign_keys=ON; PRAGMA busy_timeout=5000`); err != nil {
		t.Fatal(err)
	}
	fixtureRows(t, old) // the old connection has read the schema 23
	st, err := OpenPath(home, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	for _, id := range []string{"plain", "wrapped", "marked", "both"} {
		seedStopped(t, st, id, id+"-name")
	}
	mustExec(t, st, `UPDATE sessions SET wrapper = ? WHERE id IN ('wrapped', 'both')`, testWrapper)
	mustExec(t, st, `UPDATE sessions SET erase_mark = '{}' WHERE id IN ('marked', 'both')`)
	return old, st
}

// TestSchemaV24RefusesTheEarlierReleaseForAWrappedRow: a deck of cfd09c6228a
// that still has the database open is refused the launch lease and the move's
// tombstone of a wrapped row, which stays as it was, and has both for an
// unwrapped one. Releasing a lease it still may.
func TestSchemaV24RefusesTheEarlierReleaseForAWrappedRow(t *testing.T) {
	old, st := openBesideCFD(t)
	const unaware = "deck: this session runs through a launch wrapper, which this deck does not know"
	if got := cfdLease(t, old, "wrapped"); !strings.Contains(got, unaware) {
		t.Errorf("lease of a wrapped row = %q, want refused", got)
	}
	if got := cfdRefusal(t, old, cfdTombstoneSQL, 3000, "wrapped"); !strings.Contains(got, unaware) {
		t.Errorf("tombstone of a wrapped row = %q, want refused", got)
	}
	session, err := st.GetSession(context.Background(), "wrapped")
	if err != nil || session.Status != "stopped" || session.DeletedAt != 0 || session.LaunchGeneration != "" {
		t.Errorf("wrapped row after the refusals = %+v, %v", session, err)
	}
	cfdRefusal(t, old, `UPDATE sessions SET launch_lease_until = 0 WHERE id = ?`, "wrapped")
	if got := cfdLease(t, old, "plain"); got != "" {
		t.Errorf("lease of an unwrapped row = %q, want accepted", got)
	}
	if got := cfdRefusal(t, old, cfdTombstoneSQL, 3000, "plain"); got != "" {
		t.Errorf("tombstone of an unwrapped row = %q, want accepted", got)
	}
}

// TestSchemaV24ThisReleaseLaunchesDeletesAndMovesAWrappedRow: the statements of
// this release say they know wrappers, so the triggers let them through,
// including those that take an unfinished row of a cut-short move out again.
func TestSchemaV24ThisReleaseLaunchesDeletesAndMovesAWrappedRow(t *testing.T) {
	_, st := openBesideCFD(t)
	ctx := context.Background()
	if lease := leaseOutcome(t, st, "wrapped"); lease.Outcome != LaunchLeaseAcquired {
		t.Fatalf("lease = %+v", lease)
	}
	checked, err := st.GetSession(ctx, "wrapped")
	if err != nil {
		t.Fatal(err)
	}
	lease, err := st.AcquireRelaunchLease(ctx, checked, CurrentLaunchLeaseOwner(), time.Second, 3000, false)
	if err != nil || lease.Outcome != LaunchLeaseAcquired {
		t.Fatalf("relaunch lease = %+v, %v", lease, err)
	}
	mustExec(t, st, `UPDATE sessions SET status = 'stopped', launch_lease_until = 0 WHERE id = 'wrapped'`)
	if err := st.SoftDeleteSession(ctx, "wrapped", 4000); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := st.RestoreSession(ctx, "wrapped", 4001); err != nil {
		t.Fatalf("restore: %v", err)
	}
	target := openMoveStore(t)
	in := moveOf("wrapped", "default", "work")
	cutMove(t, st, target, in, 2)
	mustMove(t, st, target, in) // replaces the unfinished wrapped row
	if got := rawRow(t, target, "wrapped", []string{"wrapper"})["wrapper"]; got != testWrapper {
		t.Errorf("wrapper in the target = %v, want %s", got, testWrapper)
	}
	if got, there := rowState(t, st, "wrapped"), rowState(t, target, "wrapped"); got != "tombstoned" || there != "live" {
		t.Errorf("source %s, target %s", got, there)
	}
	cutMove(t, target, st, moveOf("wrapped", "work", "default"), 2)
	if err := st.removeUnfinished(ctx, "wrapped", "work"); err != nil {
		t.Errorf("take the unfinished wrapped row out: %v", err)
	}
}

// TestSchemaV24RefusesALaunchAndAMoveOfARowBeingErased: wrapped or not, a
// marked row is refused the earlier release's lease and any move. The erase's
// own tombstone, which clears the mark, passes.
func TestSchemaV24RefusesALaunchAndAMoveOfARowBeingErased(t *testing.T) {
	old, st := openBesideCFD(t)
	ctx := context.Background()
	for _, id := range []string{"marked", "both"} {
		if got := cfdLease(t, old, id); got == "" {
			t.Errorf("%s: the earlier release leased a row being erased", id)
		}
		if got := cfdRefusal(t, old, cfdTombstoneSQL, 3000, id); got == "" {
			t.Errorf("%s: the earlier release's move tombstoned a row being erased", id)
		}
		if _, err := st.AcquireLaunchLease(ctx, id, CurrentLaunchLeaseOwner(), time.Second, 3000); err == nil || !strings.Contains(err.Error(), "deck: this session is being erased") {
			t.Errorf("%s: this release's lease = %v, want refused", id, err)
		}
		if err := st.SoftDeleteSession(ctx, id, 3000); err == nil || !strings.Contains(err.Error(), "deck: this session is being erased") {
			t.Errorf("%s: this release's delete = %v, want refused", id, err)
		}
		target := openMoveStore(t)
		result, err := st.MoveSession(ctx, target, moveOf(id, "default", "work"))
		if !errors.Is(err, ErrMoveRefused) || result.Committed {
			t.Errorf("%s: this release's move = %+v, %v; want refused", id, result, err)
		}
		if got, there := rowState(t, st, id), rowState(t, target, id); got != "live" || there != "absent" {
			t.Errorf("%s: source %s, target %s", id, got, there)
		}
		mustExec(t, st, `UPDATE sessions SET deleted_at = 3000, erase_mark = NULL, wrapper_writes = wrapper_writes + 1 WHERE id = ?`, id)
		if got := rowState(t, st, id); got != "tombstoned" {
			t.Errorf("%s: after the erase's tombstone %s", id, got)
		}
	}
}
