package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func openMoveStore(t *testing.T) *Store {
	t.Helper()
	home := t.TempDir()
	st, err := OpenPath(home, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func seedStopped(t *testing.T, st *Store, id, name string) Session {
	t.Helper()
	session, err := st.CreateSession(context.Background(), CreateSessionInput{
		ID: id, Name: name, CWD: "/w", Agent: "claude", CapturedPath: "/bin",
		Status: "stopped", StatusAt: 5, CreatedAt: 1, ConversationID: "conv-" + id,
	})
	if err != nil {
		t.Fatal(err)
	}
	return session
}

func moveOf(id, from, to string) MoveInput {
	return MoveInput{SessionID: id, From: from, To: to, At: 1000}
}

func mustExec(t *testing.T, st *Store, statement string, args ...any) {
	t.Helper()
	if _, err := st.DB().Exec(statement, args...); err != nil {
		t.Fatal(err)
	}
}

func mustMove(t *testing.T, source, target *Store, in MoveInput) {
	t.Helper()
	result, err := source.MoveSession(context.Background(), target, in)
	if err != nil || !result.Committed || result.Session.ID != in.SessionID {
		t.Fatalf("move %s %s->%s = %+v, %v", in.SessionID, in.From, in.To, result, err)
	}
}

// rowState describes the row of id: absent, live, tombstoned or unfinished.
func rowState(t *testing.T, st *Store, id string) string {
	t.Helper()
	session, err := st.GetSession(context.Background(), id)
	switch {
	case errors.Is(err, ErrSessionNotFound):
		return "absent"
	case err != nil:
		t.Fatal(err)
	case session.DeletedAt != 0:
		return "tombstoned"
	case session.UnfinishedFrom != "":
		return "unfinished from " + session.UnfinishedFrom
	}
	return "live"
}

// leaseOutcome asks for the launch lease and gives it straight back.
func leaseOutcome(t *testing.T, st *Store, id string) LaunchLeaseResult {
	t.Helper()
	lease, err := st.AcquireLaunchLease(context.Background(), id, CurrentLaunchLeaseOwner(), time.Second, 2000)
	if err != nil {
		t.Fatal(err)
	}
	if lease.Outcome == LaunchLeaseAcquired {
		mustExec(t, st, `UPDATE sessions SET status = 'stopped', launch_lease_until = 0 WHERE id = ?`, id)
	}
	return lease
}

func startable(t *testing.T, st *Store, id string) bool {
	t.Helper()
	if rowState(t, st, id) == "absent" {
		return false
	}
	return leaseOutcome(t, st, id).Outcome == LaunchLeaseAcquired
}

func records(t *testing.T, st *Store) []string {
	t.Helper()
	rows, err := st.DB().Query(`SELECT session_id || '>' || to_profile FROM moved_sessions ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var r string
		if err := rows.Scan(&r); err != nil {
			t.Fatal(err)
		}
		got = append(got, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return got
}

func moveEvents(t *testing.T, st *Store, id string) string {
	t.Helper()
	var got sql.NullString
	if err := st.DB().QueryRow(`SELECT group_concat(payload, ' ') FROM (SELECT payload FROM events WHERE session_id = ? AND kind = 'ctl.move' ORDER BY seq)`, id).Scan(&got); err != nil {
		t.Fatal(err)
	}
	return got.String
}

// cutMove runs a move's steps up to and including step last (2 or 3), then
// gives the source lock up as a killed process would.
func cutMove(t *testing.T, source, target *Store, in MoveInput, last int) {
	t.Helper()
	ctx := context.Background()
	held, err := source.lockMoveSource(ctx, target, in)
	if err != nil {
		t.Fatal(err)
	}
	defer held.release()
	if err := held.writeTarget(ctx, target); err != nil {
		t.Fatal(err)
	}
	if last == 3 {
		if err := held.commitTombstone(ctx); err != nil {
			t.Fatal(err)
		}
	}
}

// rawRow reads one row's columns by name.
func rawRow(t *testing.T, st *Store, id string, columns []string) map[string]any {
	t.Helper()
	values := make([]any, len(columns))
	into := make([]any, len(columns))
	for i := range values {
		into[i] = &values[i]
	}
	if err := st.DB().QueryRow(`SELECT `+strings.Join(columns, ", ")+` FROM sessions WHERE id = ?`, id).Scan(into...); err != nil {
		t.Fatal(err)
	}
	row := map[string]any{}
	for i, column := range columns {
		row[column] = values[i]
	}
	return row
}

// TestMoveCarriesEveryColumn reads the columns of sessions from the database:
// each is either carried with its value or one of R572's fresh defaults. A new
// column fails here until it is in one of the two lists.
func TestMoveCarriesEveryColumn(t *testing.T) {
	source, target := openMoveStore(t), openMoveStore(t)
	seedStopped(t, source, "a", "alpha")
	// group_id and unfinished_from are the two the arriving row may set.
	fresh := map[string]any{
		"group_id": nil, "unfinished_from": nil, "deleted_at": int64(0),
		"pane_lock_owner": nil, "pane_lock_until": int64(0),
		"push_claim_owner": nil, "push_claim_revision": int64(0), "push_claim_until": int64(0),
		"launch_lease_owner": nil, "launch_lease_until": int64(0),
		"wrapper_writes": int64(0), "erase_mark": nil, "channel_dir": nil,
		"channel_launched_at": int64(0), "channel_recorded": "[]", "channel_dropped_at": int64(0),
	}
	var columns []string
	for column := range v22TableColumns(t, source.DB()) {
		columns = append(columns, column)
		_, isFresh := fresh[column]
		if carried := slices.Contains(moveCarriedColumns, column); carried == isFresh {
			t.Fatalf("sessions.%s is carried %v and in the fresh list %v, want exactly one", column, carried, isFresh)
		}
	}
	if len(columns) != len(moveCarriedColumns)+len(fresh) {
		t.Fatalf("sessions has %d columns, the lists name %d", len(columns), len(moveCarriedColumns)+len(fresh))
	}

	// Every column gets a value that is not its default.
	values := map[string]any{
		"status_reason": "reason", "status_source": "hook", "status_at": 11, "status_seq": 12, "seen_status_at": 13,
		"killed_by_user": 1, "pane_exit_status": 3, "crash_tail": "tail", "notify_epoch": 4, "hook_fired": "[]", "hook_at": 14,
		"last_message": "message", "last_probe_at": 15, "last_output_at": 16, "last_seen_at": 17, "probe_miss_streak": 2, "last_attached_at": 18,
		"launch_args": `["--x"]`, "env": `{"K":"v"}`, "env_dirty": 1, "launch_dirty": 1, "pre_launch": "pre", "post_destroy": "post", "login_shell": 1,
		"permission_profile": "yolo", "permission_profile_reason": "why", "conversation_id": "conv", "resume_pin": "pin", "resume_state": "pinned",
		"conversation_used": 1, "resume_pin_used": 2,
		"name_source": "harness", "name_adopted": 1, "pending_harness_name": "pending", "pending_harness_name_at": 19, "harness_name_adopt": 0,
		"name_baseline": "base", "name_baseline_read": 1, "sent_names": `["n"]`, "rename_revision": 5,
		"push_due_name": "due", "push_due_reason": "busy", "push_sends": 2, "push_refused_recorded": 1, "push_failed_recorded": 1,
		"event_hook_enabled": 1, "event_hook_events": `["waiting"]`, "hook_executable": "/deck",
		"sensitive": 1, "important": 1, "pinned_at": 20, "archived_at": 21,
		"captured_path": "/p", "created_at": 22, "cwd": "/elsewhere", "agent": "codex",
		"group_id": 9, "pane_lock_owner": "o", "pane_lock_until": 23, "push_claim_owner": "o", "push_claim_revision": 6,
		"push_claim_until": 24, "launch_lease_owner": "1@boot#g", "launch_lease_until": 25,
		"wrapper_writes": 26, "channel_dir": "/channel", "channel_launched_at": 27,
		"channel_recorded": "[28]", "channel_dropped_at": 29,
	}
	for _, column := range columns {
		switch column {
		case "id", "name", "slug", "status", "deleted_at", "unfinished_from", "erase_mark", "wrapper":
			// A row is found by these, and a movable one is stopped, live,
			// finished and not being erased. The wrapper is set last: with it,
			// the lease written here would be refused (R580).
			continue
		}
		value, ok := values[column]
		if !ok {
			t.Fatalf("this test has no value for sessions.%s", column)
		}
		mustExec(t, source, `UPDATE sessions SET `+column+` = ? WHERE id = 'a'`, value)
	}
	mustExec(t, source, `UPDATE sessions SET wrapper = ? WHERE id = 'a'`, `["/opt/wrap","a b"]`)
	want := rawRow(t, source, "a", moveCarriedColumns)

	mustMove(t, source, target, moveOf("a", "default", "work"))

	if got := rawRow(t, target, "a", moveCarriedColumns); !reflect.DeepEqual(got, want) {
		for column := range want {
			if !reflect.DeepEqual(got[column], want[column]) {
				t.Errorf("sessions.%s arrived as %v, want %v", column, got[column], want[column])
			}
		}
	}
	var freshColumns []string
	for column := range fresh {
		freshColumns = append(freshColumns, column)
	}
	if got := rawRow(t, target, "a", freshColumns); !reflect.DeepEqual(got, fresh) {
		t.Errorf("fresh columns arrived as %v, want %v", got, fresh)
	}
}

// TestMoveWritesItsEventsWithTheRows: each database's ctl.move event names the
// other profile, and is written in the transaction that writes, or tombstones,
// the row: when the event cannot be written, neither is the row.
func TestMoveWritesItsEventsWithTheRows(t *testing.T) {
	const refuse = `CREATE TRIGGER no_move_event BEFORE INSERT ON events WHEN NEW.kind = 'ctl.move' BEGIN SELECT RAISE(ABORT, 'no event'); END`
	for _, end := range []string{"source", "target"} {
		source, target := openMoveStore(t), openMoveStore(t)
		seedStopped(t, source, "a", "alpha")
		failing := map[string]*Store{"source": source, "target": target}[end]
		mustExec(t, failing, refuse)
		result, err := source.MoveSession(context.Background(), target, moveOf("a", "default", "work"))
		if err == nil || result.Committed {
			t.Fatalf("%s: move = %+v, %v; want a failure", end, result, err)
		}
		if got, there := rowState(t, source, "a"), rowState(t, target, "a"); got != "live" || there != "absent" {
			t.Fatalf("%s: source %s, target %s", end, got, there)
		}
		mustExec(t, failing, `DROP TRIGGER no_move_event`)
		mustMove(t, source, target, moveOf("a", "default", "work"))
		if got := moveEvents(t, source, "a"); got != `{"to_profile":"work"}` {
			t.Errorf("source events = %s", got)
		}
		if got := moveEvents(t, target, "a"); got != `{"from_profile":"default"}` {
			t.Errorf("target events = %s", got)
		}
	}
}

// TestMoveRunsItsStepsInOrderUnderTheSourceLock: no other writer gets into the
// source from the repeated checks until the tombstone and record are
// committed, and each step leaves what R573 says it does.
func TestMoveRunsItsStepsInOrderUnderTheSourceLock(t *testing.T) {
	source, target := openMoveStore(t), openMoveStore(t)
	seedStopped(t, source, "a", "alpha")
	other, err := OpenPath(filepath.Dir(source.path), source.path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	var seen []string
	locked := func(step string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		if _, err := other.AcquireLaunchLease(ctx, "a", CurrentLaunchLeaseOwner(), time.Second, 2000); err == nil {
			t.Fatalf("%s: the source was writable", step)
		}
		seen = append(seen, step+": source "+rowState(t, other, "a")+", target "+rowState(t, target, "a"))
	}
	in := moveOf("a", "default", "work")
	in.Check = func(context.Context, Session) error { locked("check"); return nil }
	in.Group = func(context.Context, Session) (*int64, error) { locked("group"); return nil, nil }
	ctx := context.Background()

	held, err := source.lockMoveSource(ctx, target, in)
	if err != nil {
		t.Fatal(err)
	}
	defer held.release()
	if err := held.writeTarget(ctx, target); err != nil {
		t.Fatal(err)
	}
	locked("step 2")
	if got := leaseOutcome(t, target, "a"); got.Outcome != LaunchLeaseUnfinished || got.UnfinishedFrom != "default" {
		t.Fatalf("lease of the unfinished row = %+v", got)
	}
	if err := held.commitTombstone(ctx); err != nil {
		t.Fatal(err)
	}
	held.release()
	want := []string{
		"check: source live, target absent",
		"group: source live, target absent",
		"step 2: source live, target unfinished from default",
	}
	if !slices.Equal(seen, want) {
		t.Fatalf("seen = %q, want %q", seen, want)
	}
	if got := rowState(t, source, "a"); got != "tombstoned" || !slices.Equal(records(t, source), []string{"a>work"}) {
		t.Fatalf("after step 3: source %s, records %v", got, records(t, source))
	}
	if got := leaseOutcome(t, source, "a"); got.Outcome != LaunchLeaseTombstoned {
		t.Fatalf("lease of the tombstoned row = %+v", got)
	}
	if done, err := source.finishMove(ctx, target, "a", "default", "work"); err != nil || !done {
		t.Fatalf("step 4 = %v, %v", done, err)
	}
	if !startable(t, target, "a") || records(t, source) != nil {
		t.Fatalf("after step 4: target %s, records %v", rowState(t, target, "a"), records(t, source))
	}
}

// TestFailedMoveLeavesOneStartableRowInTheSource: a write the target refuses
// and a tombstone the source refuses each leave the session where it was.
func TestFailedMoveLeavesOneStartableRowInTheSource(t *testing.T) {
	for _, tc := range []struct{ name, end, trigger string }{
		{"target row", "target", `BEFORE INSERT ON sessions`},
		{"source tombstone", "source", `BEFORE UPDATE OF deleted_at ON sessions`},
		{"source record", "source", `BEFORE INSERT ON moved_sessions`},
	} {
		source, target := openMoveStore(t), openMoveStore(t)
		before := seedStopped(t, source, "a", "alpha")
		failing := map[string]*Store{"source": source, "target": target}[tc.end]
		mustExec(t, failing, `CREATE TRIGGER broken `+tc.trigger+` BEGIN SELECT RAISE(ABORT, 'broken disk'); END`)
		result, err := source.MoveSession(context.Background(), target, moveOf("a", "default", "work"))
		if err == nil || !strings.Contains(err.Error(), "broken disk") || errors.Is(err, ErrMoveRefused) || result.Committed {
			t.Fatalf("%s: move = %+v, %v", tc.name, result, err)
		}
		if result.Session.Name != before.Name {
			t.Errorf("%s: result names %q", tc.name, result.Session.Name)
		}
		if !startable(t, source, "a") || rowState(t, target, "a") != "absent" || records(t, source) != nil || moveEvents(t, source, "a") != "" {
			t.Fatalf("%s: source %s, target %s, records %v", tc.name, rowState(t, source, "a"), rowState(t, target, "a"), records(t, source))
		}
	}
}

// TestFailedMoveThatCannotCleanUpLeavesAnUnlaunchableRow: when the new row
// cannot be taken out again either, it stays unfinished.
func TestFailedMoveThatCannotCleanUpLeavesAnUnlaunchableRow(t *testing.T) {
	source, target := openMoveStore(t), openMoveStore(t)
	seedStopped(t, source, "a", "alpha")
	mustExec(t, source, `CREATE TRIGGER broken BEFORE INSERT ON moved_sessions BEGIN SELECT RAISE(ABORT, 'broken source'); END`)
	mustExec(t, target, `CREATE TRIGGER stuck BEFORE DELETE ON sessions BEGIN SELECT RAISE(ABORT, 'stuck target'); END`)
	_, err := source.MoveSession(context.Background(), target, moveOf("a", "default", "work"))
	if err == nil || !strings.Contains(err.Error(), "broken source") || !strings.Contains(err.Error(), "stuck target") {
		t.Fatalf("move = %v; want both failures", err)
	}
	if !startable(t, source, "a") || rowState(t, target, "a") != "unfinished from default" || startable(t, target, "a") {
		t.Fatalf("source %s, target %s", rowState(t, source, "a"), rowState(t, target, "a"))
	}
}

// TestMoveRefusals: what the repeated checks refuse changes neither database,
// an unrelated row with the same id, name or slug among them.
func TestMoveRefusals(t *testing.T) {
	refusedByCaller := errors.New("it has a live pane")
	for _, tc := range []struct {
		name    string
		prepare func(t *testing.T, source, target *Store, in *MoveInput)
		want    error
		says    string
	}{
		{"same id", func(t *testing.T, _, target *Store, _ *MoveInput) { seedStopped(t, target, "a", "other") }, ErrMoveRefused, `"other"`},
		{"same name", func(t *testing.T, _, target *Store, _ *MoveInput) { seedStopped(t, target, "b", "alpha one") }, ErrMoveRefused, "name, slug or id"},
		{"same slug", func(t *testing.T, _, target *Store, _ *MoveInput) { seedStopped(t, target, "b", "Alpha-One") }, ErrMoveRefused, "name, slug or id"},
		{"archived holder", func(t *testing.T, _, target *Store, _ *MoveInput) {
			seedStopped(t, target, "b", "alpha one")
			mustExec(t, target, `UPDATE sessions SET archived_at = 3`)
		}, ErrMoveRefused, "name, slug or id"},
		{"unfinished row from a third profile", func(t *testing.T, _, target *Store, _ *MoveInput) {
			third := openMoveStore(t)
			seedStopped(t, third, "a", "alpha one")
			cutMove(t, third, target, moveOf("a", "third", "work"), 2)
		}, ErrMoveRefused, "name, slug or id"},
		{"running", func(t *testing.T, source, _ *Store, _ *MoveInput) {
			mustExec(t, source, `UPDATE sessions SET status = 'idle'`)
		}, ErrMoveRefused, `is idle, not stopped`},
		{"unfinished itself", func(t *testing.T, source, _ *Store, _ *MoveInput) {
			mustExec(t, source, `UPDATE sessions SET unfinished_from = 'third'`)
		}, ErrMoveRefused, `unfinished move from profile "third"`},
		{"tombstoned", func(t *testing.T, source, _ *Store, _ *MoveInput) {
			mustExec(t, source, `UPDATE sessions SET deleted_at = 3`)
		}, ErrSessionNotFound, "not found"},
		{"gone", func(_ *testing.T, _, _ *Store, in *MoveInput) { in.SessionID = "z" }, ErrSessionNotFound, "not found"},
		{"caller's check", func(_ *testing.T, _, _ *Store, in *MoveInput) {
			in.Check = func(context.Context, Session) error { return refusedByCaller }
		}, refusedByCaller, "live pane"},
		{"group", func(_ *testing.T, _, _ *Store, in *MoveInput) {
			in.Group = func(context.Context, Session) (*int64, error) { return nil, refusedByCaller }
		}, refusedByCaller, "live pane"},
	} {
		source, target := openMoveStore(t), openMoveStore(t)
		seedStopped(t, source, "a", "alpha one")
		in := moveOf("a", "default", "work")
		tc.prepare(t, source, target, &in)
		dump := func(st *Store) string {
			var got sql.NullString
			if err := st.DB().QueryRow(`SELECT group_concat(id || name || status || deleted_at || archived_at || COALESCE(unfinished_from, ''), ';') FROM sessions`).Scan(&got); err != nil {
				t.Fatal(err)
			}
			return got.String
		}
		wantSource, wantTarget := dump(source), dump(target)
		result, err := source.MoveSession(context.Background(), target, in)
		if !errors.Is(err, tc.want) || !strings.Contains(fmt.Sprint(err), tc.says) || result.Committed {
			t.Errorf("%s: move = %+v, %v; want %v saying %q", tc.name, result, err, tc.want, tc.says)
		}
		if got, there := dump(source), dump(target); got != wantSource || there != wantTarget {
			t.Errorf("%s: source %q -> %q, target %q -> %q", tc.name, wantSource, got, wantTarget, there)
		}
	}
}

// TestMoveGroupRefusedCallAsksForNoGroup: a target that will not take the row
// is found out before Group, which may create one.
func TestMoveGroupRefusedCallAsksForNoGroup(t *testing.T) {
	source, target := openMoveStore(t), openMoveStore(t)
	seedStopped(t, source, "a", "alpha")
	seedStopped(t, target, "b", "alpha")
	in := moveOf("a", "default", "work")
	in.Group = func(context.Context, Session) (*int64, error) {
		t.Error("Group was asked")
		return nil, nil
	}
	if _, err := source.MoveSession(context.Background(), target, in); !errors.Is(err, ErrMoveRefused) {
		t.Fatalf("move = %v", err)
	}
	if err := target.CheckMoveTarget(context.Background(), Session{ID: "c", Name: "free", Slug: "free"}, "default"); err != nil {
		t.Fatalf("a free name = %v", err)
	}
}

// TestMoveArrivesInTheGivenGroup: the row takes the group Group names, and a
// tombstoned holder of the name gives way.
func TestMoveArrivesInTheGivenGroup(t *testing.T) {
	source, target := openMoveStore(t), openMoveStore(t)
	seedStopped(t, source, "a", "alpha")
	seedStopped(t, target, "old", "alpha")
	if err := target.SoftDeleteSession(context.Background(), "old", 50); err != nil {
		t.Fatal(err)
	}
	group, err := target.CreateGroup(context.Background(), "tools")
	if err != nil {
		t.Fatal(err)
	}
	in := moveOf("a", "default", "work")
	in.Group = func(context.Context, Session) (*int64, error) { return &group.ID, nil }
	mustMove(t, source, target, in)
	arrived, err := target.GetSession(context.Background(), "a")
	if err != nil || arrived.GroupName != "tools" {
		t.Fatalf("arrived = %q, %v; want group tools", arrived.GroupName, err)
	}
	if rowState(t, target, "old") != "absent" {
		t.Fatal("the tombstoned holder of the name is still there")
	}
}

func TestMoveInputIsChecked(t *testing.T) {
	source, target := openMoveStore(t), openMoveStore(t)
	seedStopped(t, source, "a", "alpha")
	for _, in := range []MoveInput{
		{From: "default", To: "work", At: 1}, {SessionID: "a", To: "work", At: 1},
		{SessionID: "a", From: "default", At: 1}, {SessionID: "a", From: "default", To: "work"},
		moveOf("a", "work", "work"),
	} {
		if _, err := source.MoveSession(context.Background(), target, in); err == nil {
			t.Errorf("move %+v was accepted", in)
		}
	}
	if _, err := source.MoveSession(context.Background(), source, moveOf("a", "default", "work")); err == nil {
		t.Error("a move into the same database was accepted")
	}
	if !startable(t, source, "a") {
		t.Fatalf("source %s", rowState(t, source, "a"))
	}
}

// TestRepeatedMoveAfterACutBeforeStep3StartsOver: the unfinished row is
// replaced and the move completes.
func TestRepeatedMoveAfterACutBeforeStep3StartsOver(t *testing.T) {
	source, target := openMoveStore(t), openMoveStore(t)
	seedStopped(t, source, "a", "alpha")
	cutMove(t, source, target, moveOf("a", "default", "work"), 2)
	if !startable(t, source, "a") || startable(t, target, "a") {
		t.Fatalf("after the cut: source %s, target %s", rowState(t, source, "a"), rowState(t, target, "a"))
	}
	// Only a record clears a mark, and a cut before step 3 left none.
	finished, err := source.FinishMoves(context.Background(), target, "default", "work")
	if err != nil || finished != nil || rowState(t, target, "a") != "unfinished from default" {
		t.Fatalf("finish = %v, %v; target %s", finished, err, rowState(t, target, "a"))
	}
	mustExec(t, source, `UPDATE sessions SET name = 'renamed' WHERE id = 'a'`)
	mustMove(t, source, target, moveOf("a", "default", "work"))
	arrived, err := target.GetSession(context.Background(), "a")
	if err != nil || arrived.Name != "renamed" || arrived.UnfinishedFrom != "" {
		t.Fatalf("arrived = %+v, %v", arrived, err)
	}
	if !startable(t, target, "a") || startable(t, source, "a") || records(t, source) != nil {
		t.Fatalf("source %s, target %s, records %v", rowState(t, source, "a"), rowState(t, target, "a"), records(t, source))
	}
}

// TestFinishMovesAfterACutBeforeStep4: the recorded move's mark is cleared and
// its record deleted, once, also after the sweep and event retention ran; a
// record naming another profile is left alone.
func TestFinishMovesAfterACutBeforeStep4(t *testing.T) {
	source, target := openMoveStore(t), openMoveStore(t)
	seedStopped(t, source, "a", "alpha")
	cutMove(t, source, target, moveOf("a", "default", "work"), 3)
	ctx := context.Background()
	if startable(t, source, "a") || startable(t, target, "a") {
		t.Fatalf("after the cut: source %s, target %s", rowState(t, source, "a"), rowState(t, target, "a"))
	}
	later := int64(100 * 24 * time.Hour / time.Millisecond)
	if _, err := source.SweepTombstones(ctx, time.Minute, later); err != nil {
		t.Fatal(err)
	}
	if err := source.EnforceEventRetention(ctx, 1, later); err != nil {
		t.Fatal(err)
	}
	if rowState(t, source, "a") != "absent" || !slices.Equal(records(t, source), []string{"a>work"}) {
		t.Fatalf("after the sweep: source %s, records %v", rowState(t, source, "a"), records(t, source))
	}
	if finished, err := source.FinishMoves(ctx, target, "default", "elsewhere"); err != nil || finished != nil {
		t.Fatalf("finish for another profile = %v, %v", finished, err)
	}
	finished, err := source.FinishMoves(ctx, target, "default", "work")
	if err != nil || !slices.Equal(finished, []FinishedMove{{ID: "a", Name: "alpha"}}) {
		t.Fatalf("finish = %v, %v", finished, err)
	}
	if !startable(t, target, "a") || records(t, source) != nil {
		t.Fatalf("target %s, records %v", rowState(t, target, "a"), records(t, source))
	}
	if finished, err := source.FinishMoves(ctx, target, "default", "work"); err != nil || finished != nil {
		t.Fatalf("second finish = %v, %v", finished, err)
	}
}

// TestMoveWhoseStep4FailsStands: the move is committed, and FinishMoves
// finishes it once the target can be written.
func TestMoveWhoseStep4FailsStands(t *testing.T) {
	source, target := openMoveStore(t), openMoveStore(t)
	seedStopped(t, source, "a", "alpha")
	mustExec(t, target, `CREATE TRIGGER broken BEFORE UPDATE OF unfinished_from ON sessions BEGIN SELECT RAISE(ABORT, 'broken disk'); END`)
	ctx := context.Background()
	result, err := source.MoveSession(ctx, target, moveOf("a", "default", "work"))
	if err == nil || !result.Committed || !strings.Contains(err.Error(), `finish the move of "alpha"`) {
		t.Fatalf("move = %+v, %v", result, err)
	}
	if rowState(t, source, "a") != "tombstoned" || rowState(t, target, "a") != "unfinished from default" {
		t.Fatalf("source %s, target %s", rowState(t, source, "a"), rowState(t, target, "a"))
	}
	if finished, err := source.FinishMoves(ctx, target, "default", "work"); err == nil || finished != nil {
		t.Fatalf("finish = %v, %v; want the failure", finished, err)
	}
	if !slices.Equal(records(t, source), []string{"a>work"}) {
		t.Fatalf("records = %v; a failed step 4 keeps its record", records(t, source))
	}
	mustExec(t, target, `DROP TRIGGER broken`)
	if finished, err := source.FinishMoves(ctx, target, "default", "work"); err != nil || len(finished) != 1 {
		t.Fatalf("finish = %v, %v", finished, err)
	}
	if !startable(t, target, "a") {
		t.Fatalf("target %s", rowState(t, target, "a"))
	}
}

// TestSessionCutShortAndMovedElsewhereStartsOnlyThere: the row left in the
// first profile never becomes launchable, not by a later move or finish from
// the source to it either.
func TestSessionCutShortAndMovedElsewhereStartsOnlyThere(t *testing.T) {
	source, first, other := openMoveStore(t), openMoveStore(t), openMoveStore(t)
	seedStopped(t, source, "a", "alpha")
	seedStopped(t, source, "b", "beta")
	cutMove(t, source, first, moveOf("a", "default", "first"), 2)
	mustMove(t, source, other, moveOf("a", "default", "other"))
	ctx := context.Background()
	check := func(when string) {
		t.Helper()
		if startable(t, source, "a") || startable(t, first, "a") || !startable(t, other, "a") {
			t.Fatalf("%s: source %s, first %s, other %s", when, rowState(t, source, "a"), rowState(t, first, "a"), rowState(t, other, "a"))
		}
	}
	check("after the second move")
	mustMove(t, source, first, moveOf("b", "default", "first"))
	if !startable(t, first, "b") || moveEvents(t, first, "b") != `{"from_profile":"default"}` {
		t.Fatalf("the other session arrived %s", rowState(t, first, "b"))
	}
	if finished, err := source.FinishMoves(ctx, first, "default", "first"); err != nil || finished != nil {
		t.Fatalf("finish = %v, %v", finished, err)
	}
	check("after a later move to the first")
	if _, err := source.MoveSession(ctx, first, moveOf("a", "default", "first")); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("moving it again = %v", err)
	}
	if _, err := other.MoveSession(ctx, first, moveOf("a", "other", "first")); !errors.Is(err, ErrMoveRefused) {
		t.Fatalf("moving it onto the row left in the first = %v", err)
	}
	check("after the refused moves")
}

// TestMoveBackReplacesTheTombstoneAndForgetsTheRecord: a session comes back
// while its tombstone is there, and a leftover record of it is dropped.
func TestMoveBackReplacesTheTombstoneAndForgetsTheRecord(t *testing.T) {
	source, target := openMoveStore(t), openMoveStore(t)
	seedStopped(t, source, "a", "alpha")
	mustMove(t, source, target, moveOf("a", "default", "work"))
	mustExec(t, source, `INSERT INTO moved_sessions VALUES ('a', 'work', 'alpha', 1)`)
	mustMove(t, target, source, moveOf("a", "work", "default"))
	if !startable(t, source, "a") || startable(t, target, "a") || records(t, source) != nil || records(t, target) != nil {
		t.Fatalf("source %s %v, target %s %v", rowState(t, source, "a"), records(t, source), rowState(t, target, "a"), records(t, target))
	}
	if got := moveEvents(t, source, "a"); got != `{"from_profile":"work"}` {
		t.Fatalf("source events = %s", got)
	}
}

// TestSweepLeavesARowThatIsNoLongerAnExpiredTombstone: a tombstone the sweep
// listed before a move back is the live row by the time it deletes.
func TestSweepLeavesARowThatIsNoLongerAnExpiredTombstone(t *testing.T) {
	source, target := openMoveStore(t), openMoveStore(t)
	seedStopped(t, source, "a", "alpha")
	seedStopped(t, source, "again", "beta")
	seedStopped(t, source, "expired", "gamma")
	ctx := context.Background()
	mustMove(t, source, target, moveOf("a", "default", "work"))
	for _, id := range []string{"again", "expired"} {
		if err := source.SoftDeleteSession(ctx, id, 1000); err != nil {
			t.Fatal(err)
		}
	}
	const cutoff = 5000
	ids, err := source.tombstonesOlderThan(ctx, cutoff, 10)
	if err != nil || len(ids) != 3 {
		t.Fatalf("listed %v, %v", ids, err)
	}
	mustMove(t, target, source, moveOf("a", "work", "default"))
	mustExec(t, source, `UPDATE sessions SET deleted_at = 6000 WHERE id = 'again'`)
	if err := source.reapTombstoneBatch(ctx, ids, cutoff, 7000); err != nil {
		t.Fatal(err)
	}
	if got := rowState(t, source, "a"); got != "live" {
		t.Errorf("the session moved back is %s", got)
	}
	if got := rowState(t, source, "again"); got != "tombstoned" {
		t.Errorf("the tombstone that is not expired any more is %s", got)
	}
	if got := rowState(t, source, "expired"); got != "absent" {
		t.Errorf("the expired tombstone is %s", got)
	}
	var reaped int
	// The move back reaped a's tombstone; the sweep adds no reap of a kept row.
	if err := source.DB().QueryRow(`SELECT count(*) FROM events WHERE kind = 'reaped' AND (payload = 'again' OR (payload = 'a' AND at = 7000))`).Scan(&reaped); err != nil || reaped != 0 {
		t.Errorf("reap events of kept rows = %d, %v", reaped, err)
	}
}

// TestRestoreRefusesTheTombstoneAMoveLeft: `u` restores an ordinary delete and
// not a moved session, also when its tombstone was deleted again.
func TestRestoreRefusesTheTombstoneAMoveLeft(t *testing.T) {
	source, target := openMoveStore(t), openMoveStore(t)
	seedStopped(t, source, "a", "alpha")
	ctx := context.Background()
	mustMove(t, source, target, moveOf("a", "default", "work"))
	refused := func(when string) {
		t.Helper()
		err := source.RestoreSession(ctx, "a", 2000)
		if err == nil || !strings.Contains(err.Error(), `was moved to profile "work"`) {
			t.Fatalf("%s: restore = %v", when, err)
		}
		if got := rowState(t, source, "a"); got != "tombstoned" {
			t.Fatalf("%s: source %s", when, got)
		}
	}
	refused("after the move")
	// A TUI still showing the row deletes it and undoes that.
	if err := source.SoftDeleteSession(ctx, "a", 1500); err != nil {
		t.Fatal(err)
	}
	refused("after dd of the stale row")

	// Moved back and deleted there, the delete is an ordinary one.
	mustMove(t, target, source, moveOf("a", "work", "default"))
	if err := source.SoftDeleteSession(ctx, "a", 3000); err != nil {
		t.Fatal(err)
	}
	if err := source.RestoreSession(ctx, "a", 3001); err != nil || rowState(t, source, "a") != "live" {
		t.Fatalf("restore = %v, source %s", err, rowState(t, source, "a"))
	}
}

// TestRestoreRefusesAMovedTombstoneAfterEventRetention: with a grace window
// longer than the retention of events, retention passes while the tombstone
// still stands. It takes the row's other events, and the move's only once the
// row is no longer a tombstone.
func TestRestoreRefusesAMovedTombstoneAfterEventRetention(t *testing.T) {
	const hour = int64(time.Hour / time.Millisecond)
	source, target := openMoveStore(t), openMoveStore(t)
	seedStopped(t, source, "a", "alpha")
	ctx := context.Background()
	in := moveOf("a", "default", "work")
	mustMove(t, source, target, in)
	mustExec(t, source, `INSERT INTO events (session_id, at, kind) VALUES ('a', ?, 'probe.idle')`, in.At)

	now := in.At + 36*hour
	for _, st := range []*Store{source, target} {
		if err := st.EnforceEventRetention(ctx, 1, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := source.SweepTombstones(ctx, 48*time.Hour, now); err != nil {
		t.Fatal(err)
	}
	if got := rowState(t, source, "a"); got != "tombstoned" {
		t.Fatalf("source %s within the grace window", got)
	}
	err := source.RestoreSession(ctx, "a", now)
	if err == nil || !strings.Contains(err.Error(), `was moved to profile "work"`) {
		t.Fatalf("restore after retention = %v", err)
	}
	if startable(t, source, "a") || !startable(t, target, "a") {
		t.Fatal("the session must be startable in the target only")
	}
	var others int
	if err := source.DB().QueryRow(`SELECT count(*) FROM events WHERE at < ? AND kind != 'ctl.move'`, now-24*hour).Scan(&others); err != nil || others != 0 {
		t.Fatalf("%d other retired events left, %v", others, err)
	}
	if got := moveEvents(t, target, "a"); got != "" {
		t.Fatalf("retention left the live row's move event %s", got)
	}

	// Reaped, the tombstone takes its events along.
	if _, err := source.SweepTombstones(ctx, 48*time.Hour, now+24*hour); err != nil {
		t.Fatal(err)
	}
	if got := moveEvents(t, source, "a"); got != "" || rowState(t, source, "a") != "absent" {
		t.Fatalf("after the sweep: source %s, move events %q", rowState(t, source, "a"), got)
	}
}
