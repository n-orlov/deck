package main

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

// ctlGroupTombstone tombstones the seeded session called name.
func ctlGroupTombstone(t *testing.T, paths config.Paths, name string) {
	t.Helper()
	db, err := store.Open(paths)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err := db.SoftDeleteSession(context.Background(), "id-"+name, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
}

// R447: `group list` shows an empty group, counts only live members, lists the
// groups in the sidebar's order (case-insensitive by name) and then default.
func TestCtlGroupListOrderCountsAndEmptyGroup(t *testing.T) {
	settings, ids := ctlGroupProfile(t, "zeta", "Alpha", "empty", "beta")
	ctlGroupSeed(t, settings, "a1", &ids[1])
	ctlGroupSeed(t, settings, "a2", &ids[1])
	ctlGroupSeed(t, settings, "gone", &ids[1])
	ctlGroupSeed(t, settings, "z1", &ids[0])
	ctlGroupSeed(t, settings, "d1", nil)
	ctlGroupSeed(t, settings, "dgone", nil)
	ctlGroupTombstone(t, settings.Paths, "gone")
	ctlGroupTombstone(t, settings.Paths, "dgone")

	code, stdout, stderr := runWithEnv(t, nil, "-ctl", "group", "list")
	if code != 0 || stderr != "" {
		t.Fatalf("exit=%d stderr=%q", code, stderr)
	}
	var lines [][]string
	for _, l := range strings.Split(strings.TrimRight(stdout, "\n"), "\n") {
		lines = append(lines, strings.Fields(l))
	}
	want := [][]string{{"Alpha", "2"}, {"beta", "0"}, {"empty", "0"}, {"zeta", "1"}, {"default", "1"}}
	if !reflect.DeepEqual(lines, want) {
		t.Errorf("group list = %q, want %v", stdout, want)
	}

	code, stdout, stderr = runWithEnv(t, nil, "-ctl", "group", "list", "--json")
	var entries []struct {
		ID      *int64 `json:"id"`
		Name    string `json:"name"`
		Members int    `json:"members"`
	}
	ctlOneJSON(t, stdout, &entries)
	if code != 0 || stderr != "" || len(entries) != 5 {
		t.Fatalf("--json: exit=%d stderr=%q entries=%+v", code, stderr, entries)
	}
	for i, e := range entries[:4] {
		if e.ID == nil || e.Name != want[i][0] {
			t.Errorf("entry %d = %+v, want group %s with an id", i, e, want[i][0])
		}
	}
	if d := entries[4]; d.ID != nil || d.Name != "default" || d.Members != 1 {
		t.Errorf("default entry = %+v, want {null default 1}", d)
	}
	if !strings.Contains(stdout, `{"id":null,"name":"default","members":1}`) || !strings.HasPrefix(stdout, `[{"id":`) {
		t.Errorf("--json %q is not an array ending in the default object", stdout)
	}
	if entries[1].Name != "beta" || entries[1].Members != 0 || entries[0].Members != 2 {
		t.Errorf("counts = %+v", entries)
	}
}

// R447: the sidebar's order folds case past ASCII ("Öps" sorts as "öps",
// after "équipe"), and `group list` follows it rather than SQLite's
// ASCII-only NOCASE order, which would put Öps first. internal/tui's
// TestSidebarGroupOrderFoldsNonASCIICase renders this same order.
func TestCtlGroupListFollowsSidebarOrderBeyondASCII(t *testing.T) {
	ctlGroupProfile(t)
	for _, name := range []string{"Öps", "équipe", "beta", "Zed"} {
		if code, _, stderr := runWithEnv(t, nil, "-ctl", "group", "new", name); code != 0 {
			t.Fatalf("new %q: exit=%d stderr=%q", name, code, stderr)
		}
	}
	want := []string{"beta", "Zed", "équipe", "Öps", "default"}
	code, stdout, stderr := runWithEnv(t, nil, "-ctl", "group", "list")
	var names []string
	for _, l := range strings.Split(strings.TrimRight(stdout, "\n"), "\n") {
		if f := strings.Fields(l); len(f) > 0 {
			names = append(names, f[0])
		}
	}
	if code != 0 || stderr != "" || !reflect.DeepEqual(names, want) {
		t.Errorf("group list: exit=%d stderr=%q names=%q, want %q", code, stderr, names, want)
	}
	code, stdout, stderr = runWithEnv(t, nil, "-ctl", "group", "list", "--json")
	var entries []struct {
		Name string `json:"name"`
	}
	ctlOneJSON(t, stdout, &entries)
	names = names[:0]
	for _, e := range entries {
		names = append(names, e.Name)
	}
	if code != 0 || stderr != "" || !reflect.DeepEqual(names, want) {
		t.Errorf("group list --json: exit=%d stderr=%q names=%q, want %q", code, stderr, names, want)
	}
}

// R447: with no groups and no sessions, list still shows default with 0.
func TestCtlGroupListWithNoGroupsShowsDefault(t *testing.T) {
	ctlGroupProfile(t)
	code, stdout, stderr := runWithEnv(t, nil, "-ctl", "group", "list", "--json")
	if code != 0 || stderr != "" || stdout != "[{\"id\":null,\"name\":\"default\",\"members\":0}]\n" {
		t.Errorf("exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

// R447: `group new` created, existing (any case), --strict, default, invalid, --json.
func TestCtlGroupNew(t *testing.T) {
	settings, ids := ctlGroupProfile(t, "Existing")
	code, stdout, stderr := runWithEnv(t, nil, "-ctl", "group", "new", "research")
	if code != 0 || stdout != "created group \"research\"\n" || stderr != "" {
		t.Errorf("created: exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, stdout, stderr = runWithEnv(t, nil, "-ctl", "group", "new", "RESEARCH")
	if code != 0 || stdout != "group \"RESEARCH\" exists\n" || stderr != "" {
		t.Errorf("exists: exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, stdout, stderr = runWithEnv(t, nil, "-ctl", "group", "new", "--strict", "research")
	if code != 4 || stdout != "" || !strings.Contains(stderr, "exists") {
		t.Errorf("--strict: exit=%d stdout=%q stderr=%q, want 4", code, stdout, stderr)
	}
	for _, name := range []string{"default", "DeFault", "#x", "-x", "", "a\x01b", strings.Repeat("n", 33)} {
		code, stdout, stderr = runWithEnv(t, nil, "-ctl", "group", "new", "--", name)
		if code != 2 || stdout != "" || stderr == "" {
			t.Errorf("new %q: exit=%d stdout=%q stderr=%q, want 2", name, code, stdout, stderr)
		}
	}
	code, stdout, _ = runWithEnv(t, nil, "-ctl", "group", "new", "fresh", "--json")
	var made struct {
		ID      int64  `json:"id"`
		Name    string `json:"name"`
		Created bool   `json:"created"`
	}
	ctlOneJSON(t, stdout, &made)
	if code != 0 || !made.Created || made.Name != "fresh" || made.ID == 0 {
		t.Errorf("--json created: exit=%d %+v", code, made)
	}
	code, stdout, _ = runWithEnv(t, nil, "-ctl", "group", "new", "EXISTING", "--json")
	var again struct {
		ID      int64  `json:"id"`
		Name    string `json:"name"`
		Created bool   `json:"created"`
	}
	ctlOneJSON(t, stdout, &again)
	if code != 0 || again.Created || again.ID != ids[0] || again.Name != "Existing" {
		t.Errorf("--json exists: exit=%d %+v, want id %d, created false", code, again, ids[0])
	}
	_, groups := ctlGroupState(t, settings)
	if len(groups) != 3 {
		t.Errorf("groups = %+v, want Existing, research and fresh only", groups)
	}
}

// R447: `group rename` plain, case-only, clash, missing, default either side.
func TestCtlGroupRename(t *testing.T) {
	settings, ids := ctlGroupProfile(t, "ops", "shells", "taken")
	ctlGroupSeed(t, settings, "member", &ids[0])

	code, stdout, stderr := runWithEnv(t, nil, "-ctl", "group", "rename", "OPS", "tooling")
	if code != 0 || stdout != "renamed group \"ops\" to \"tooling\"\n" || stderr != "" {
		t.Errorf("plain: exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	sessions, _ := ctlGroupState(t, settings)
	if len(sessions) != 1 || sessions[0].GroupName != "tooling" || sessions[0].GroupID == nil || *sessions[0].GroupID != ids[0] {
		t.Errorf("member = %+v, want it still in group %d, now tooling", sessions, ids[0])
	}
	if code, _, stderr = runWithEnv(t, nil, "-ctl", "group", "rename", "shells", "Shells"); code != 0 || stderr != "" {
		t.Errorf("case-only: exit=%d stderr=%q", code, stderr)
	}
	_, groups := ctlGroupState(t, settings)
	names := map[string]bool{}
	for _, g := range groups {
		names[g.Name] = true
	}
	if !names["Shells"] || names["shells"] || !names["tooling"] || len(groups) != 3 {
		t.Errorf("groups after renames = %+v", groups)
	}
	for _, c := range []struct {
		args []string
		want int
	}{
		{[]string{"tooling", "TAKEN"}, 4},
		{[]string{"nosuch", "x"}, 3},
		{[]string{"default", "x"}, 2},
		{[]string{"DEFAULT", "x"}, 2},
		{[]string{"tooling", "default"}, 2},
		{[]string{"tooling", "#x"}, 2},
		{[]string{"tooling"}, 2},
	} {
		code, stdout, stderr = runWithEnv(t, nil, append([]string{"-ctl", "group", "rename"}, c.args...)...)
		if code != c.want || stdout != "" || stderr == "" {
			t.Errorf("rename %q: exit=%d stdout=%q stderr=%q, want %d", c.args, code, stdout, stderr, c.want)
		}
	}
	_, groups = ctlGroupState(t, settings)
	if len(groups) != 3 {
		t.Errorf("a refused rename changed the groups: %+v", groups)
	}
	code, stdout, _ = runWithEnv(t, nil, "-ctl", "group", "rename", "tooling", "ops", "--json")
	var view struct {
		ID       int64  `json:"id"`
		Name     string `json:"name"`
		Previous string `json:"previous"`
	}
	ctlOneJSON(t, stdout, &view)
	if code != 0 || view.ID != ids[0] || view.Name != "ops" || view.Previous != "tooling" {
		t.Errorf("--json: exit=%d %+v", code, view)
	}
}

// R447: a renamed group keeps its collapsed state, which ui_state's
// collapsed_groups holds by group id.
func TestCtlGroupRenameKeepsTheCollapsedState(t *testing.T) {
	settings, ids := ctlGroupProfile(t, "ops", "other")
	db, err := store.Open(settings.Paths)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetCollapsedGroups(context.Background(), map[int64]bool{ids[0]: true}); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	if code, _, stderr := runWithEnv(t, nil, "-ctl", "group", "rename", "ops", "tooling"); code != 0 {
		t.Fatalf("rename: exit=%d stderr=%q", code, stderr)
	}
	db, err = store.Open(settings.Paths)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	collapsed, err := db.GetCollapsedGroups(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	groups, _ := db.ListGroups(context.Background())
	var renamed int64
	for _, g := range groups {
		if g.Name == "tooling" {
			renamed = g.ID
		}
	}
	if renamed != ids[0] || !collapsed[renamed] || collapsed[ids[1]] || len(collapsed) != 1 {
		t.Errorf("collapsed = %v for renamed group %d (ids %v), want only the renamed group collapsed", collapsed, renamed, ids)
	}
}

// R447: -ctl help lists group; every help form exits 0 with usage on stdout;
// an unknown or missing subcommand is exit 2.
func TestCtlGroupHelpAndUsageErrors(t *testing.T) {
	ctlGroupProfile(t)
	_, stdout, _ := runWithEnv(t, nil, "-ctl", "help")
	if !strings.Contains(stdout, "\n  group ") {
		t.Errorf("-ctl help does not list group: %q", stdout)
	}
	for args, want := range map[string]string{
		"group --help":        "usage: deck [<profile>] -ctl group <subcommand>",
		"group list --help":   "-ctl group list [--json]",
		"group new --help":    "-ctl group new [--strict] [--json]",
		"group rename --help": "-ctl group rename [--json]",
	} {
		code, stdout, stderr := runWithEnv(t, nil, append([]string{"-ctl"}, strings.Fields(args)...)...)
		if code != 0 || !strings.Contains(stdout, want) || stderr != "" {
			t.Errorf("%s: exit=%d stdout=%q stderr=%q, want 0 and %q", args, code, stdout, stderr, want)
		}
	}
	for _, args := range [][]string{{"group"}, {"group", "bogus"}, {"group", "delete"}, {"group", "list", "extra"}, {"group", "new"}, {"group", "new", "a", "b"}, {"group", "new", "--bogus", "a"}} {
		code, stdout, stderr := runWithEnv(t, nil, append([]string{"-ctl"}, args...)...)
		if code != 2 || stdout != "" || stderr == "" {
			t.Errorf("%q: exit=%d stdout=%q stderr=%q, want 2", args, code, stdout, stderr)
		}
	}
}
