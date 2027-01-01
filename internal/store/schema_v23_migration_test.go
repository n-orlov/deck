package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// releaseLeaseSQL is the launch lease UPDATE exactly as release 9d20e430c50
// issues it (internal/store/lease.go there), kept here as a literal so that a
// change to this release's own statement does not change what is tested.
const releaseLeaseSQL = `UPDATE sessions
		 SET status = 'starting', killed_by_user = 0,
		     pane_exit_status = NULL, crash_tail = NULL,
		     launch_lease_owner = ?, launch_lease_until = ?
		 WHERE id = ? AND status = ?
		   AND launch_lease_owner IS ?
		   AND launch_lease_until = ?`

// buildSchemaV22Fixture writes a schema 22 database with a stopped row, one
// with an expired lease of an earlier launch, and a tombstoned one.
func buildSchemaV22Fixture(t *testing.T, path string) {
	t.Helper()
	fixture, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer fixture.Close()
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := fixture.Exec(statement, args...); err != nil {
			t.Fatalf("build schema 22 fixture: %v", err)
		}
	}
	for _, rung := range [][]string{schemaV1, schemaV2, schemaV3, schemaV4, schemaV5, schemaV6, schemaV7, schemaV8, schemaV9, schemaV10, schemaV11, schemaV12, schemaV13, schemaV14, schemaV15, schemaV16, schemaV17, schemaV18, schemaV19, schemaV20, schemaV21, schemaV22} {
		for _, statement := range rung {
			exec(statement)
		}
	}
	exec(`INSERT INTO meta (key, version) VALUES ('schema_version', 22)`)
	for _, r := range []struct {
		id      string
		owner   any
		until   int64
		deleted int64
	}{{"idle", nil, 0, 0}, {"expired", "1@boot#g", 10, 0}, {"deleted", nil, 0, 7}} {
		exec(`INSERT INTO sessions (id, name, slug, cwd, agent, captured_path, status, status_source, status_at, created_at, launch_lease_owner, launch_lease_until, deleted_at)
			VALUES (?, ?, ?, '/w', 'claude', '/bin', 'stopped', 'user', 5, 1, ?, ?, ?)`, r.id, r.id, r.id, r.owner, r.until, r.deleted)
	}
}

// fixtureRows reads every row of buildSchemaV22Fixture over the schema 22
// columns.
func fixtureRows(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT id || '|' || name || '|' || status || '|' || COALESCE(launch_lease_owner, '') || '|' || launch_lease_until || '|' || deleted_at
		FROM sessions ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		got = append(got, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return got
}

// refusedByTrigger runs the release's lease UPDATE for a stopped row as it is
// and reports whether schema 23's trigger refused it.
func refusedByTrigger(t *testing.T, db *sql.DB, id string, owner any, until int64) bool {
	t.Helper()
	_, err := db.Exec(releaseLeaseSQL, "2@boot#new", int64(1_000_000_000), id, "stopped", owner, until)
	if err == nil {
		return false
	}
	if !strings.Contains(err.Error(), "deck: this session is deleted, or its move between profiles is unfinished") {
		t.Fatalf("lease of %s failed with %v, want the trigger's refusal", id, err)
	}
	return true
}

// TestSchemaV23MigratesAV22Database: a schema 22 database gains the mark, the
// table of moves and the trigger, and its rows are unchanged.
func TestSchemaV23MigratesAV22Database(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "state.db")
	buildSchemaV22Fixture(t, path)
	pre, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	before := v22TableColumns(t, pre)
	want := fixtureRows(t, pre)
	_ = pre.Close()
	if _, ok := before["unfinished_from"]; ok {
		t.Fatal("the v22 fixture already has sessions.unfinished_from")
	}

	st, err := OpenPath(home, path)
	if err != nil {
		t.Fatalf("open v22 fixture for migration: %v", err)
	}
	defer st.Close()

	var version int
	if err := st.DB().QueryRow(`SELECT version FROM meta WHERE key = 'schema_version'`).Scan(&version); err != nil || version != 23 {
		t.Fatalf("migrated version = %d, %v; want 23", version, err)
	}
	after := v22TableColumns(t, st.DB())
	if got, ok := after["unfinished_from"]; !ok || got != (v22Column{Type: "TEXT"}) {
		t.Errorf("sessions.unfinished_from = %+v (present %v), want a nullable TEXT", got, ok)
	}
	if len(after) != len(before)+1 {
		t.Errorf("sessions has %d columns, want the %d of v22 and the mark", len(after), len(before))
	}
	if got := fixtureRows(t, st.DB()); !reflect.DeepEqual(got, want) {
		t.Fatalf("rows after migration = %v, want %v", got, want)
	}
	var moves int
	if err := st.DB().QueryRow(`SELECT count(*) FROM (SELECT session_id, to_profile, name, moved_at FROM moved_sessions)`).Scan(&moves); err != nil || moves != 0 {
		t.Fatalf("moved_sessions = %d rows, %v; want an empty table", moves, err)
	}
}

// TestSchemaV23FreshAndMigratedDatabasesMatch: a new database and a migrated
// schema 22 one end with the same columns and triggers.
func TestSchemaV23FreshAndMigratedDatabasesMatch(t *testing.T) {
	open := func(home, path string) (map[string]v22Column, string) {
		st, err := OpenPath(home, path)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		var triggers string
		if err := st.DB().QueryRow(`SELECT group_concat(name, ',') FROM (SELECT name FROM sqlite_master WHERE type = 'trigger' ORDER BY name)`).Scan(&triggers); err != nil {
			t.Fatal(err)
		}
		return v22TableColumns(t, st.DB()), triggers
	}
	freshHome, oldHome := t.TempDir(), t.TempDir()
	oldPath := filepath.Join(oldHome, "state.db")
	buildSchemaV22Fixture(t, oldPath)
	fresh, freshTriggers := open(freshHome, filepath.Join(freshHome, "state.db"))
	migrated, migratedTriggers := open(oldHome, oldPath)
	if !reflect.DeepEqual(fresh, migrated) || freshTriggers != migratedTriggers {
		t.Fatalf("fresh = %+v %q\nmigrated = %+v %q", fresh, freshTriggers, migrated, migratedTriggers)
	}
	if !strings.Contains(fresh["unfinished_from"].Type, "TEXT") || !strings.Contains(freshTriggers, "sessions_refuse_launch_lease") {
		t.Fatalf("fresh database has no mark or trigger: %+v %q", fresh["unfinished_from"], freshTriggers)
	}
}

// TestSchemaV23TriggerRefusesTheReleaseLease: a deck of release 9d20e430c50
// that had the database open before the migration is refused the launch lease
// of a tombstoned row and of an unfinished one, also when that row's earlier
// lease has long expired. Any other row it still leases.
func TestSchemaV23TriggerRefusesTheReleaseLease(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "state.db")
	buildSchemaV22Fixture(t, path)
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	fixtureRows(t, old) // the old connection has read the schema 22

	st, err := OpenPath(home, path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.DB().Exec(`UPDATE sessions SET unfinished_from = 'work' WHERE id = 'expired'`); err != nil {
		t.Fatal(err)
	}
	if !refusedByTrigger(t, old, "expired", "1@boot#g", 10) {
		t.Error("the release leased an unfinished row after its lease TTL")
	}
	if !refusedByTrigger(t, old, "deleted", nil, 0) {
		t.Error("the release leased a tombstoned row")
	}
	if refusedByTrigger(t, old, "idle", nil, 0) {
		t.Error("the trigger refused a row that is neither tombstoned nor unfinished")
	}
	var leased string
	if err := st.DB().QueryRow(`SELECT group_concat(id, ',') FROM sessions WHERE status = 'starting'`).Scan(&leased); err != nil || leased != "idle" {
		t.Fatalf("leased rows = %q, %v; want only idle", leased, err)
	}
}

// TestSchemaV23TriggerLetsOtherWritesThrough: tombstoning a row that names an
// old lease owner and releasing a lease on a tombstoned row are not launches.
func TestSchemaV23TriggerLetsOtherWritesThrough(t *testing.T) {
	st := openMoveStore(t)
	session := seedStopped(t, st, "a", "alpha")
	ctx := context.Background()
	lease, err := st.AcquireLaunchLease(ctx, session.ID, CurrentLaunchLeaseOwner(), 0, 100)
	if err != nil || lease.Outcome != LaunchLeaseAcquired {
		t.Fatalf("lease = %+v, %v", lease, err)
	}
	if err := st.SoftDeleteSession(ctx, session.ID, 200); err != nil {
		t.Fatalf("tombstone a leased row: %v", err)
	}
	released, err := st.ReleaseLaunchLease(ctx, session.ID, lease.HeldBy)
	if err != nil || !released {
		t.Fatalf("release on a tombstoned row = %v, %v", released, err)
	}
}
