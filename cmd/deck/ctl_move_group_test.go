package main

import (
	"slices"
	"strings"
	"testing"
)

// R574: every session of the group moves, an archived one still archived, into
// a group of the same name. The source group's row stays, and so does every
// session outside the group.
func TestCtlMoveFromGroup(t *testing.T) {
	e := newMoveEnv(t)
	e.seed("default", "one", "Team")
	e.seed("default", "two", "Team")
	e.seed("default", "loose", "")
	e.seed("default", "else", "Else")
	e.exec("default", `UPDATE sessions SET archived_at = 5 WHERE name = 'two'`)
	e.expect("one: moved to profile \"work\", group \"Team\"\ntwo: moved to profile \"work\", group \"Team\"\n",
		"created group \"Team\"\n", "-ctl", "move", "--from-group", "team", "--to-profile", "work")
	got := e.value("work", `SELECT group_concat(line, ' ') FROM (SELECT s.name || '/' || g.name || '/' || s.archived_at AS line
		FROM sessions s JOIN groups g ON g.id = s.group_id ORDER BY s.name)`)
	if got != "one/Team/0 two/Team/5" {
		t.Errorf("work holds %q", got)
	}
	if got := e.value("default", `SELECT group_concat(name) FROM (SELECT name FROM sessions WHERE deleted_at = 0 ORDER BY name)`); got != "else,loose" {
		t.Errorf("default keeps %q, want else and loose", got)
	}
	if got := e.value("default", `SELECT COUNT(*) FROM groups WHERE name = 'Team'`); got != "1" {
		t.Errorf("the source group's row is gone")
	}
}

// R574: one session of the group that is not stopped refuses the whole call,
// also when it comes after one that could move.
func TestCtlMoveFromGroupRefusedWhole(t *testing.T) {
	e := newMoveEnv(t)
	e.seed("default", "fine", "Team")
	e.seed("default", "busy", "Team")
	e.exec("default", `UPDATE sessions SET status = 'running', created_at = created_at + 1 WHERE name = 'busy'`)
	before, files := e.dump("default"), e.workFiles()
	code, stdout, stderr := e.run("-ctl", "move", "--from-group", "Team", "--to-profile", "work", "--json")
	if code != ctlExitRefused || stdout != "" || !strings.Contains(stderr, `"busy" is running, not stopped`) {
		t.Fatalf("move = %d, %q, %q; want 4 naming busy", code, stdout, stderr)
	}
	if after := e.dump("default"); after != before {
		t.Errorf("the source changed:\n%s\nwas\n%s", after, before)
	}
	if after := e.workFiles(); !slices.Equal(after, files) {
		t.Errorf("work holds %v, want %v", after, files)
	}

	e.seed("work", "kept", "")
	kept := e.dump("work")
	if code, _, _ = e.run("-ctl", "move", "--from-group", "Team", "--to-profile", "work"); code != ctlExitRefused {
		t.Fatalf("move into a profile with a database: exit %d, want 4", code)
	}
	if e.dump("default") != before || e.dump("work") != kept {
		t.Error("a refused call changed a database")
	}
}

// R574: "default" is the sessions in no group, and --group names another target.
func TestCtlMoveFromGroupDefaultAndTarget(t *testing.T) {
	e := newMoveEnv(t)
	e.seed("default", "loose", "")
	e.seed("default", "old", "")
	e.seed("default", "one", "Team")
	e.exec("default", `UPDATE sessions SET archived_at = 5 WHERE name = 'old'`)
	e.expect("loose: moved to profile \"work\"\nold: moved to profile \"work\"\n", "",
		"-ctl", "move", "--from-group=DeFault", "--to-profile", "work")
	if !e.live("default", "id-one") || e.live("default", "id-loose") || !e.live("work", "id-old") {
		t.Fatal("want the two sessions in no group moved, and only them")
	}
	if got := e.value("work", `SELECT COUNT(*) FROM sessions WHERE group_id IS NULL`); got != "2" {
		t.Errorf("%s sessions of work are in the default group, want 2", got)
	}
	e.expect("one: moved to profile \"work\", group \"Other\"\n", "created group \"Other\"\n",
		"-ctl", "move", "--from-group", "Team", "--group", "Other", "--to-profile", "work")
	if got := e.value("work", `SELECT g.name FROM sessions s JOIN groups g ON g.id = s.group_id WHERE s.name = 'one'`); got != "Other" {
		t.Errorf("one is in %q, want Other", got)
	}
}

// R574: the exit codes of a group that does not exist, of an empty one and of
// --from-group beside a session; none of these calls moves or creates anything.
func TestCtlMoveFromGroupNothingToMove(t *testing.T) {
	e := newMoveEnv(t)
	e.seed("default", "one", "")
	e.seed("default", "gone", "Empty")
	e.exec("default", `UPDATE sessions SET deleted_at = 5 WHERE name = 'gone'`)
	before, files := e.dump("default"), e.workFiles()
	for _, tc := range []struct {
		code         int
		stdout, says string
		args         []string
	}{
		{ctlExitNotFound, "", `no group "nosuch"`, []string{"--from-group", "nosuch", "--to-profile", "work"}},
		{ctlExitNotFound, "", `no group ""`, []string{"--from-group", "", "--to-profile", "work"}},
		{0, "", "", []string{"--from-group", "Empty", "--to-profile", "work"}},
		{0, "[]\n", "", []string{"--from-group", "Empty", "--to-profile", "work", "--json", "--group", "New"}},
		{ctlExitUsage, "", "not both", []string{"one", "--from-group", "Empty", "--to-profile", "work"}},
		{ctlExitUsage, "", "--to-profile", []string{"--from-group", "Empty"}},
		{ctlExitUsage, "", "takes a value", []string{"--to-profile", "work", "--from-group"}},
		{ctlExitUsage, "", "control character", []string{"--from-group", "Empty\t", "--to-profile", "work"}},
	} {
		code, stdout, stderr := e.run(append([]string{"-ctl", "move"}, tc.args...)...)
		quiet := tc.code == 0 && stderr == ""
		if code != tc.code || stdout != tc.stdout || !quiet && (tc.says == "" || !strings.Contains(stderr, tc.says)) {
			t.Errorf("move %q = %d, %q, %q; want %d, %q and %q", tc.args, code, stdout, stderr, tc.code, tc.stdout, tc.says)
		}
		if after := e.workFiles(); !slices.Equal(after, files) {
			t.Fatalf("move %q left %v in work, want %v", tc.args, after, files)
		}
		if after := e.dump("default"); after != before {
			t.Fatalf("move %q changed the database:\n%s\nwas\n%s", tc.args, after, before)
		}
	}
	// A profile without a state.db has an empty default group and no other.
	e.expect("[]\n", "", "work", "-ctl", "move", "--from-group", "default", "--to-profile", "default", "--json")
	if code, _, stderr := e.run("work", "-ctl", "move", "--from-group", "Empty", "--to-profile", "default"); code != ctlExitNotFound {
		t.Errorf("a named group of a profile without a database: exit %d, %q, want 3", code, stderr)
	}
	if after := e.workFiles(); !slices.Equal(after, files) {
		t.Errorf("work holds %v, want %v", after, files)
	}
}

// R573, R574: a repeated --from-group call finishes a move cut short and covers
// the sessions the group still has.
func TestCtlMoveFromGroupAgainAfterACutAtStep4(t *testing.T) {
	e := newMoveEnv(t)
	e.seed("default", "one", "Team")
	e.seed("default", "two", "Team")
	e.seed("work", "kept", "")
	e.exec("work", `CREATE TRIGGER cut BEFORE UPDATE OF unfinished_from ON sessions WHEN NEW.unfinished_from IS NULL
		BEGIN SELECT RAISE(ABORT, 'cut at step 4'); END`)
	if code, _, stderr := e.run("-ctl", "move", "--from-group", "Team", "--to-profile", "work"); code != ctlExitFailure {
		t.Fatalf("cut move: exit %d, %q", code, stderr)
	}
	e.exec("work", `DROP TRIGGER cut`)
	e.expect("two: moved to profile \"work\", group \"Team\"\n", "finished the move of \"one\"\n",
		"-ctl", "move", "--from-group", "Team", "--to-profile", "work")
	if got := e.value("work", `SELECT COUNT(*) FROM sessions WHERE unfinished_from IS NOT NULL`); got != "0" {
		t.Fatalf("%s rows are still unfinished", got)
	}
}
