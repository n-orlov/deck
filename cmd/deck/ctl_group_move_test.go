package main

import (
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

// ctlGroupMoveShowGroup is `show <ref> --json`'s live group.
func ctlGroupMoveShowGroup(t *testing.T, ref string) string {
	t.Helper()
	code, stdout, stderr := runWithEnv(t, nil, "-ctl", "show", ref, "--json")
	var view map[string]any
	ctlOneJSON(t, stdout, &view)
	group, _ := view["group"].(string)
	if code != 0 || stderr != "" {
		t.Fatalf("show %s: exit=%d stderr=%q", ref, code, stderr)
	}
	return group
}

// ctlGroupEventCount is how many events rows the profile's store holds.
func ctlGroupEventCount(t *testing.T, settings config.Settings) int {
	t.Helper()
	db, err := store.Open(settings.Paths)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var n int
	if err := db.DB().QueryRow(`SELECT COUNT(*) FROM events`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// R449: a running and a stopped session move in one call into a named group; the
// running one keeps its pane id and pid, and show --json reports the group at once.
func TestCtlGroupMoveRunningAndStoppedInOneCall(t *testing.T) {
	settings, ids := ctlGroupProfile(t, "crew")
	paneID, panePID := ctlGroupSeedRunning(t, settings, "live", nil)
	ctlGroupSeed(t, settings, "stopped", nil)
	if paneID == "" || panePID == "" {
		t.Fatalf("no pane started: %q %q", paneID, panePID)
	}
	code, stdout, stderr := runWithEnv(t, nil, "-ctl", "group", "move", "live", "#id-stopped", "CREW")
	if code != 0 || stderr != "" ||
		stdout != "live: moved from \"default\" to \"crew\"\nstopped: moved from \"default\" to \"crew\"\n" {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if gotID, gotPID := ctlGroupPane(t, "live"); gotID != paneID || gotPID != panePID {
		t.Errorf("pane = %q/%q, want unchanged %q/%q", gotID, gotPID, paneID, panePID)
	}
	for _, name := range []string{"live", "stopped"} {
		if s := ctlGroupSession(t, settings, name); s.GroupID == nil || *s.GroupID != ids[0] {
			t.Errorf("%s group = %v, want %d", name, s.GroupID, ids[0])
		}
		if got := ctlGroupMoveShowGroup(t, name); got != "crew" {
			t.Errorf("show %s --json group = %q, want crew", name, got)
		}
	}
	if s := ctlGroupSession(t, settings, "live"); s.Status != "running" || s.DeletedAt != 0 {
		t.Errorf("live: status=%q deleted=%d", s.Status, s.DeletedAt)
	}
}

// R449: `default` and an empty-string NAME ungroup.
func TestCtlGroupMoveToDefaultAndEmptyNameUngroup(t *testing.T) {
	settings, ids := ctlGroupProfile(t, "crew")
	ctlGroupSeed(t, settings, "one", &ids[0])
	ctlGroupSeed(t, settings, "two", &ids[0])
	for _, tc := range []struct{ session, name string }{{"one", "Default"}, {"two", ""}} {
		code, stdout, stderr := runWithEnv(t, nil, "-ctl", "group", "move", tc.session, tc.name)
		if want := tc.session + ": moved from \"crew\" to \"default\"\n"; code != 0 || stdout != want || stderr != "" {
			t.Errorf("move %s to %q: exit=%d stdout=%q stderr=%q, want %q", tc.session, tc.name, code, stdout, stderr, want)
		}
		if s := ctlGroupSession(t, settings, tc.session); s.GroupID != nil {
			t.Errorf("%s still in group %d", tc.session, *s.GroupID)
		}
	}
	if got := ctlGroupMoveShowGroup(t, "one"); got != "" {
		t.Errorf("show one --json group = %q, want empty", got)
	}
	if got := ctlGroupNames(t, settings); len(got) != 1 || got[0] != "crew" {
		t.Errorf("groups = %v, want crew kept", got)
	}
}

// R449: a missing group is created lazily, with a note on stderr.
func TestCtlGroupMoveCreatesAMissingGroup(t *testing.T) {
	settings, _ := ctlGroupProfile(t)
	ctlGroupSeed(t, settings, "one", nil)
	code, stdout, stderr := runWithEnv(t, nil, "-ctl", "group", "move", "one", "fresh")
	if code != 0 || stdout != "one: moved from \"default\" to \"fresh\"\n" || stderr != "created group \"fresh\"\n" {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	groups := ctlGroupNames(t, settings)
	if len(groups) != 1 || groups[0] != "fresh" {
		t.Fatalf("groups = %v, want fresh", groups)
	}
	if got := ctlGroupMoveShowGroup(t, "one"); got != "fresh" {
		t.Errorf("show one --json group = %q, want fresh", got)
	}
}

// R449: --strict with a missing group is exit 2, nothing created, nothing moved.
func TestCtlGroupMoveStrictWithAMissingGroupIsUsageError(t *testing.T) {
	settings, _ := ctlGroupProfile(t)
	ctlGroupSeed(t, settings, "one", nil)
	code, stdout, stderr := runWithEnv(t, nil, "-ctl", "group", "move", "one", "nosuch", "--strict")
	if code != 2 || stdout != "" || !strings.Contains(stderr, "nosuch") {
		t.Errorf("exit=%d stdout=%q stderr=%q, want 2, nothing, a message naming the group", code, stdout, stderr)
	}
	if got := ctlGroupNames(t, settings); len(got) != 0 {
		t.Errorf("groups = %v, want none created", got)
	}
	if s := ctlGroupSession(t, settings, "one"); s.GroupID != nil {
		t.Errorf("one moved to group %d", *s.GroupID)
	}
}

// R449: --strict with an existing group still moves.
func TestCtlGroupMoveStrictWithAnExistingGroupMoves(t *testing.T) {
	settings, ids := ctlGroupProfile(t, "crew")
	ctlGroupSeed(t, settings, "one", nil)
	code, _, stderr := runWithEnv(t, nil, "-ctl", "group", "move", "--strict", "one", "crew")
	if s := ctlGroupSession(t, settings, "one"); code != 0 || stderr != "" || s.GroupID == nil || *s.GroupID != ids[0] {
		t.Errorf("exit=%d stderr=%q group=%v", code, stderr, s.GroupID)
	}
}

// R449: moving into the current group succeeds and changes nothing (no event).
func TestCtlGroupMoveIntoTheCurrentGroupChangesNothing(t *testing.T) {
	settings, ids := ctlGroupProfile(t, "crew")
	ctlGroupSeed(t, settings, "in", &ids[0])
	ctlGroupSeed(t, settings, "out", nil)
	before := ctlGroupEventCount(t, settings)
	for _, tc := range []struct{ session, name string }{{"in", "crew"}, {"out", "default"}} {
		code, stdout, stderr := runWithEnv(t, nil, "-ctl", "group", "move", tc.session, tc.name)
		if want := tc.session + ": already in \"" + tc.name + "\"\n"; code != 0 || stdout != want || stderr != "" {
			t.Errorf("move %s to %s: exit=%d stdout=%q stderr=%q, want %q", tc.session, tc.name, code, stdout, stderr, want)
		}
	}
	if after := ctlGroupEventCount(t, settings); after != before {
		t.Errorf("events %d -> %d: a no-op move wrote one", before, after)
	}
	if s := ctlGroupSession(t, settings, "in"); s.GroupID == nil || *s.GroupID != ids[0] {
		t.Errorf("in group = %v, want %d", s.GroupID, ids[0])
	}
}

// R449: one missing session among several is exit 3, nothing moves and a missing
// target group is not created.
func TestCtlGroupMoveWithAMissingSessionMovesNothing(t *testing.T) {
	settings, ids := ctlGroupProfile(t, "crew")
	ctlGroupSeed(t, settings, "one", nil)
	ctlGroupSeed(t, settings, "two", &ids[0])
	ctlGroupSeed(t, settings, "gone", nil)
	ctlGroupTombstone(t, settings.Paths, "gone")
	for _, target := range []string{"crew", "newgroup"} {
		for _, args := range [][]string{{"one", "ghost", "two"}, {"one", "gone"}, {"one", "#nope"}} {
			code, stdout, stderr := runWithEnv(t, nil, append(append([]string{"-ctl", "group", "move"}, args...), target)...)
			if code != 3 || stdout != "" || stderr == "" {
				t.Errorf("move %v to %s: exit=%d stdout=%q stderr=%q, want 3, nothing, a message", args, target, code, stdout, stderr)
			}
		}
	}
	if s := ctlGroupSession(t, settings, "one"); s.GroupID != nil {
		t.Errorf("one moved to group %d", *s.GroupID)
	}
	if got := ctlGroupNames(t, settings); len(got) != 1 || got[0] != "crew" {
		t.Errorf("groups = %v, want only crew", got)
	}
}

// R449: --json is an array of {"id","name","from","to","group_created"} with
// default for NULL, group_created true only for a group this call made.
func TestCtlGroupMoveJSONShape(t *testing.T) {
	settings, ids := ctlGroupProfile(t, "crew")
	ctlGroupSeed(t, settings, "a", nil)
	ctlGroupSeed(t, settings, "b", &ids[0])
	type entry struct {
		ID           string `json:"id"`
		Name         string `json:"name"`
		From         string `json:"from"`
		To           string `json:"to"`
		GroupCreated bool   `json:"group_created"`
	}
	var got []entry
	code, stdout, stderr := runWithEnv(t, nil, "-ctl", "group", "move", "--json", "a", "b", "fresh")
	ctlOneJSON(t, stdout, &got)
	want := []entry{{"id-a", "a", "default", "fresh", true}, {"id-b", "b", "crew", "fresh", true}}
	if code != 0 || stderr != "created group \"fresh\"\n" || len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("exit=%d stderr=%q got=%+v want=%+v", code, stderr, got, want)
	}
	code, stdout, _ = runWithEnv(t, nil, "-ctl", "group", "move", "--json", "a", "")
	got = nil
	ctlOneJSON(t, stdout, &got)
	if code != 0 || len(got) != 1 || got[0] != (entry{"id-a", "a", "fresh", "default", false}) {
		t.Errorf("to default: exit=%d got=%+v", code, got)
	}
	var raw []map[string]any
	_, stdout, _ = runWithEnv(t, nil, "-ctl", "group", "move", "--json", "a", "crew")
	ctlOneJSON(t, stdout, &raw)
	if len(raw) != 1 || len(raw[0]) != 5 || raw[0]["group_created"] != false || raw[0]["from"] != "default" || raw[0]["to"] != "crew" {
		t.Errorf("raw = %v, want exactly the five keys with group_created false", raw)
	}
}

// R449: usage errors (exit 2) change nothing; --help is exit 0 with usage on stdout.
func TestCtlGroupMoveUsageErrorsAndHelp(t *testing.T) {
	settings, _ := ctlGroupProfile(t)
	ctlGroupSeed(t, settings, "one", nil)
	for _, args := range [][]string{{"one"}, {}, {"one", "-bad"}, {"one", "#hash"}, {"one", "--bogus", "x"}, {"one", "default", "--strict-no"}, {"one", "x\t"}, {"one", "default\t"}} {
		code, stdout, stderr := runWithEnv(t, nil, append([]string{"-ctl", "group", "move"}, args...)...)
		if code != 2 || stdout != "" || stderr == "" {
			t.Errorf("move %q: exit=%d stdout=%q stderr=%q, want 2", args, code, stdout, stderr)
		}
	}
	if got := ctlGroupNames(t, settings); len(got) != 0 {
		t.Errorf("groups = %v, want none", got)
	}
	for _, args := range [][]string{{"-ctl", "group", "move", "--help"}, {"-ctl", "group", "move", "one", "-h"}} {
		code, stdout, stderr := runWithEnv(t, nil, args...)
		if code != 0 || stderr != "" || !strings.Contains(stdout, "-ctl group move [--strict] [--json] [--] <session|#id>... <name>") {
			t.Errorf("%q: exit=%d stdout=%q stderr=%q", args, code, stdout, stderr)
		}
	}
	_, stdout, _ := runWithEnv(t, nil, "-ctl", "group", "--help")
	if !strings.Contains(stdout, "  move ") {
		t.Errorf("group --help does not list move: %q", stdout)
	}
}
