package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

// ctlGroupProfile is a throwaway profile with its own tmux server whose store
// holds the manual groups named groups; it returns the settings to reopen the
// store with and the ids the groups got, in order.
func ctlGroupProfile(t *testing.T, groups ...string) (config.Settings, []int64) {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("no tmux to launch a pane")
	}
	clearDeckProfile(t)
	env := tempDeckEnv(t)
	socket := "ctlgrp" + strings.NewReplacer("/", "", "_", "", "-", "").Replace(strings.ToLower(t.Name()))
	if len(socket) > 40 {
		socket = socket[len(socket)-40:]
	}
	// A private tmux socket directory, made 0700 up front: tmux creates
	// $TMUX_TMPDIR/tmux-<uid> itself otherwise, and a run racing another run in
	// this process can do so while store.Open has narrowed the shared umask to
	// 0o177, leaving it 0600 (no search bit, so tmux reports permission
	// denied). os.MkdirTemp keeps the socket path short of the sun_path limit.
	tmuxTmp, err := os.MkdirTemp("", "dkg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmuxTmp) })
	if err := os.Mkdir(filepath.Join(tmuxTmp, fmt.Sprintf("tmux-%d", os.Getuid())), 0o700); err != nil {
		t.Fatal(err)
	}
	env = append(env, "DECK_TMUX_SOCKET="+socket, "SHELL=/bin/sh", "TMUX_TMPDIR="+tmuxTmp)
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		t.Setenv(k, v)
	}
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() })
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, "default")
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(settings.Paths)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var ids []int64
	for _, name := range groups {
		g, err := db.CreateGroup(context.Background(), name)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, g.ID)
	}
	return settings, ids
}

// ctlGroupState reads the sessions and the groups the profile's store holds.
func ctlGroupState(t *testing.T, settings config.Settings) ([]store.Session, []store.Group) {
	t.Helper()
	db, err := store.Open(settings.Paths)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	sessions, err := db.ListSessionsIncludingArchived(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	groups, err := db.ListGroups(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return sessions, groups
}

func ctlNewShellIn(args ...string) (code int, stdout, stderr string) {
	var out, errb bytes.Buffer
	code = run(append([]string{"deck", "-ctl", "new", "--agent", "shell"}, args...), strings.NewReader(""), &out, &errb)
	return code, out.String(), errb.String()
}

// R434, steer 002: --group NAME creates the session in the existing group of
// that name, matched without regard to ASCII case; the row's group_id is that
// group's id.
func TestCtlNewGroupCreatesIntoTheNamedGroupCaseInsensitively(t *testing.T) {
	settings, ids := ctlGroupProfile(t, "Ops", "Research")
	code, stdout, stderr := ctlNewShellIn("--name", "grouped", "--group", "rESEARCH")
	if code != 0 || stdout != "grouped\n" || stderr != "" {
		t.Fatalf("exit=%d stdout=%q stderr=%q, want 0 and the name", code, stdout, stderr)
	}
	sessions, groups := ctlGroupState(t, settings)
	if len(sessions) != 1 || sessions[0].GroupID == nil || *sessions[0].GroupID != ids[1] || sessions[0].GroupName != "Research" {
		t.Fatalf("sessions = %+v, want one session in group id %d (Research)", sessions, ids[1])
	}
	if len(groups) != 2 {
		t.Errorf("groups = %+v, want the two that existed", groups)
	}
}

// R434, steer 002: `--group default` (any case) and an empty `--group` value create into
// the implicit default group (group_id NULL), as does no --group.
func TestCtlNewGroupDefaultAndEmptyAreTheDefaultGroup(t *testing.T) {
	settings, _ := ctlGroupProfile(t, "Ops")
	for i, args := range [][]string{{"--group", "default"}, {"--group", "DeFault"}, {"--group", ""}, {"--group="}, {}} {
		name := "plain" + string(rune('a'+i))
		if code, stdout, stderr := ctlNewShellIn(append([]string{"--name", name}, args...)...); code != 0 || stderr != "" {
			t.Fatalf("new %q: exit=%d stdout=%q stderr=%q", args, code, stdout, stderr)
		}
	}
	sessions, _ := ctlGroupState(t, settings)
	if len(sessions) != 5 {
		t.Fatalf("%d sessions, want 5", len(sessions))
	}
	for _, s := range sessions {
		if s.GroupID != nil || s.GroupName != "" {
			t.Errorf("session %s has group %v %q, want the default group (NULL)", s.Name, s.GroupID, s.GroupName)
		}
	}
}

// R450 (the R434 unknown-group exit 2 became these tests): a group that does not
// exist is created by `new --group`, the session is made in it, stderr says
// created group "NOSUCH" and --json carries group_created true.
func TestCtlNewGroupCreatesAMissingGroupLazily(t *testing.T) {
	settings, _ := ctlGroupProfile(t, "Ops")
	code, stdout, stderr := ctlNewShellIn("--name", "lazy", "--group", "NOSUCH", "--json")
	if code != 0 || stderr != "created group \"NOSUCH\"\n" {
		t.Fatalf("exit=%d stdout=%q stderr=%q, want 0 and `created group \"NOSUCH\"` on stderr", code, stdout, stderr)
	}
	var view map[string]any
	if err := json.Unmarshal([]byte(stdout), &view); err != nil || view["group_created"] != true || view["group"] != "NOSUCH" {
		t.Errorf("--json = %q (%v), want group_created true and group NOSUCH", stdout, err)
	}
	sessions, groups := ctlGroupState(t, settings)
	if len(groups) != 2 || len(sessions) != 1 || sessions[0].GroupID == nil || sessions[0].GroupName != "NOSUCH" {
		t.Fatalf("sessions %+v groups %+v, want the new group NOSUCH holding the one session", sessions, groups)
	}
	if code, stdout, _ := ctlNewShellIn("--name", "plain"); code != 0 || stdout != "plain\n" {
		t.Fatalf("plain new: exit=%d stdout=%q", code, stdout)
	}
}

// R450: an existing group is reported group_created false and says nothing on
// stderr; so does a new without --group.
func TestCtlNewGroupExistingGroupIsNotCreated(t *testing.T) {
	ctlGroupProfile(t, "Ops")
	code, stdout, stderr := ctlNewShellIn("--name", "joined", "--group", "oPS", "--json")
	var view map[string]any
	if err := json.Unmarshal([]byte(stdout), &view); code != 0 || stderr != "" || err != nil || view["group_created"] != false || view["group"] != "Ops" {
		t.Fatalf("exit=%d stdout=%q stderr=%q (%v), want group_created false, no stderr", code, stdout, stderr, err)
	}
	code, stdout, stderr = ctlNewShellIn("--name", "ungrouped", "--json")
	view = nil
	if err := json.Unmarshal([]byte(stdout), &view); code != 0 || stderr != "" || err != nil || view["group_created"] != false {
		t.Fatalf("no --group: exit=%d stdout=%q stderr=%q (%v), want group_created false", code, stdout, stderr, err)
	}
}

// R450, R431: --group-strict with a group that does not exist is exit 2, and no
// group and no session is created; an existing group still works under it.
func TestCtlNewGroupStrictUnknownIsUsageAndCreatesNothing(t *testing.T) {
	settings, _ := ctlGroupProfile(t, "Ops")
	code, stdout, stderr := ctlNewShellIn("--name", "orphan", "--group", "nosuch", "--group-strict")
	if code != 2 || stdout != "" || !strings.HasPrefix(stderr, "deck -ctl new: ") || !strings.Contains(stderr, `"nosuch"`) {
		t.Fatalf("exit=%d stdout=%q stderr=%q, want 2 and `deck -ctl new: no group \"nosuch\"...`", code, stdout, stderr)
	}
	sessions, groups := ctlGroupState(t, settings)
	if len(sessions) != 0 || len(groups) != 1 {
		t.Errorf("after the refusal: %d sessions and %d groups, want 0 and 1", len(sessions), len(groups))
	}
	if code, stdout, stderr := ctlNewShellIn("--name", "fine", "--group", "ops", "--group-strict"); code != 0 || stdout != "fine\n" || stderr != "" {
		t.Errorf("strict with an existing group: exit=%d stdout=%q stderr=%q, want 0", code, stdout, stderr)
	}
}

// R450: a --group name the §11 validator refuses is exit 2 with nothing created.
// A control character anywhere is refused before any trimming, so a trailing
// tab or newline is never trimmed into a new name, an existing group's name,
// "default" or the empty name.
func TestCtlNewGroupInvalidNameIsUsageAndCreatesNothing(t *testing.T) {
	settings, _ := ctlGroupProfile(t, "Ops")
	for _, name := range []string{"-dash", "#hash", "bad\x01name", "R450TAB\t", "\tR450TAB", "R450NL\n", "Ops\t", "default\t", "\t"} {
		if code, stdout, stderr := ctlNewShellIn("--name", "orphan", "--group", name); code != 2 || stdout != "" || stderr == "" {
			t.Errorf("--group %q: exit=%d stdout=%q stderr=%q, want 2", name, code, stdout, stderr)
		}
	}
	if sessions, groups := ctlGroupState(t, settings); len(sessions) != 0 || len(groups) != 1 {
		t.Errorf("%d sessions and %d groups, want none and only Ops", len(sessions), len(groups))
	}
}

// ctlRaceAfterLookup installs a ctlGroupAfterLookup that holds each of n
// creators between its lookup and its insert until all n have looked, so every
// one saw the name absent before any inserted.
func ctlRaceAfterLookup(t *testing.T, n int) {
	t.Helper()
	var mu sync.Mutex
	arrived := 0
	all := make(chan struct{})
	ctlGroupAfterLookup = func(string) {
		mu.Lock()
		if arrived++; arrived == n {
			close(all)
		}
		mu.Unlock()
		select {
		case <-all:
		case <-time.After(30 * time.Second):
			t.Error("the creators did not all reach the lookup-to-insert window")
		}
	}
	t.Cleanup(func() { ctlGroupAfterLookup = nil })
}

// ctlRaceResult is what one racing run printed.
type ctlRaceResult struct {
	code           int
	stdout, stderr string
}

// ctlRace runs each argument list as a concurrent `-ctl` invocation.
func ctlRace(runs ...[]string) []ctlRaceResult {
	results := make([]ctlRaceResult, len(runs))
	var wg sync.WaitGroup
	for i, args := range runs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var out, errb bytes.Buffer
			code := run(append([]string{"deck", "-ctl"}, args...), strings.NewReader(""), &out, &errb)
			results[i] = ctlRaceResult{code, out.String(), errb.String()}
		}()
	}
	wg.Wait()
	return results
}

// R450: two lazy `new --group RACE` creators contend for the absent name, the
// competing insert landing between the lookup and the insert: one RACE row, both
// exit 0, both sessions in it, exactly one reports group_created true.
func TestCtlNewGroupLazyCreatorsRacingLeaveOneGroup(t *testing.T) {
	settings, _ := ctlGroupProfile(t)
	// Two runs in one process share its umask, which store.Open narrows to 0o177
	// while it opens: make the audit directory and file first so neither run
	// creates them in that window (separate processes never share it).
	if err := os.MkdirAll(settings.Paths.LogDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(settings.Paths.LogDir, "deck.jsonl"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ctlRaceAfterLookup(t, 2)
	results := ctlRace(
		[]string{"new", "--agent", "shell", "--name", "racer-a", "--group", "RACE", "--json"},
		[]string{"new", "--agent", "shell", "--name", "racer-b", "--group", "RACE", "--json"},
	)
	created := 0
	for _, r := range results {
		var view map[string]any
		if err := json.Unmarshal([]byte(r.stdout), &view); r.code != 0 || err != nil || view["group"] != "RACE" {
			t.Fatalf("racer: exit=%d stdout=%q stderr=%q (%v), want 0 and a session in RACE", r.code, r.stdout, r.stderr, err)
		}
		if view["group_created"] == true {
			created++
			if r.stderr != "created group \"RACE\"\n" {
				t.Errorf("the creating racer's stderr = %q", r.stderr)
			}
		} else if r.stderr != "" {
			t.Errorf("the losing racer's stderr = %q, want none", r.stderr)
		}
	}
	if created != 1 {
		t.Errorf("%d racers report group_created true, want exactly 1 (%+v)", created, results)
	}
	sessions, groups := ctlGroupState(t, settings)
	if len(groups) != 1 || groups[0].Name != "RACE" || len(sessions) != 2 {
		t.Fatalf("groups %+v sessions %d, want one RACE row and two sessions", groups, len(sessions))
	}
	for _, s := range sessions {
		if s.GroupID == nil || *s.GroupID != groups[0].ID {
			t.Errorf("session %s is in group %v, want %d", s.Name, s.GroupID, groups[0].ID)
		}
	}
}

// R450: `group new RACE` that loses the insert to another creator is exit 0
// printing group "RACE" exists; the winner reports it created; one row results.
func TestCtlGroupNewLosingTheRaceReportsExists(t *testing.T) {
	settings, _ := ctlGroupProfile(t)
	ctlRaceAfterLookup(t, 2)
	results := ctlRace([]string{"group", "new", "RACE"}, []string{"group", "new", "RACE"})
	var out []string
	for _, r := range results {
		if r.code != 0 || r.stderr != "" {
			t.Fatalf("exit=%d stdout=%q stderr=%q, want 0 from both creators", r.code, r.stdout, r.stderr)
		}
		out = append(out, r.stdout)
	}
	sort.Strings(out)
	if out[0] != "created group \"RACE\"\n" || out[1] != "group \"RACE\" exists\n" {
		t.Errorf("outputs %q, want one created and one exists", out)
	}
	if _, groups := ctlGroupState(t, settings); len(groups) != 1 || groups[0].Name != "RACE" {
		t.Errorf("groups %+v, want exactly one RACE row", groups)
	}
}

// ctlGroupSeed creates a session named name in group (nil: the default group).
func ctlGroupSeed(t *testing.T, settings config.Settings, name string, group *int64) {
	t.Helper()
	db, err := store.Open(settings.Paths)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	at := time.Unix(1000, 0).UnixMilli()
	if _, err := db.CreateSession(context.Background(), store.CreateSessionInput{
		ID: "id-" + name, Name: name, CWD: "/work", Agent: "shell", CapturedPath: "/bin/sh", GroupID: group,
		Status: "idle", StatusSource: "hook", StatusAt: at, CreatedAt: at, NameSource: "user", PermissionProfile: "safe",
	}); err != nil {
		t.Fatal(err)
	}
}

// ctlOneJSON decodes stdout as exactly one JSON document into v.
func ctlOneJSON(t *testing.T, stdout string, v any) {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(stdout))
	if err := dec.Decode(v); err != nil {
		t.Fatalf("stdout %q is not a JSON document: %v", stdout, err)
	}
	if dec.More() {
		t.Fatalf("stdout %q holds more than one JSON document", stdout)
	}
}

// R432, steer 002: show and list carry `group` (the group's name, "" for the
// default group) in text and in --json.
func TestCtlShowAndListCarryTheGroup(t *testing.T) {
	settings, ids := ctlGroupProfile(t, "Research")
	ctlGroupSeed(t, settings, "inside", &ids[0])
	ctlGroupSeed(t, settings, "outside", nil)

	code, stdout, stderr := runWithEnv(t, nil, "-ctl", "list", "--json")
	var views []map[string]any
	ctlOneJSON(t, stdout, &views)
	got := map[string]any{}
	for _, v := range views {
		got[v["name"].(string)] = v["group"]
	}
	if code != 0 || stderr != "" || len(got) != 2 || got["inside"] != "Research" || got["outside"] != "" {
		t.Errorf("list --json: exit=%d stderr=%q groups=%v, want inside=Research outside=\"\"", code, stderr, got)
	}
	for name, want := range map[string]string{"inside": "Research", "outside": ""} {
		code, stdout, _ = runWithEnv(t, nil, "-ctl", "show", name, "--json")
		var view map[string]any
		ctlOneJSON(t, stdout, &view)
		if value, ok := view["group"]; code != 0 || !ok || value != want {
			t.Errorf("show %s --json: exit=%d group=%v (present %v), want %q", name, code, value, ok, want)
		}
	}
	_, stdout, _ = runWithEnv(t, nil, "-ctl", "show", "inside")
	if !strings.Contains(stdout, "group:           Research\n") {
		t.Errorf("show inside: %q lacks the group line", stdout)
	}
	_, stdout, _ = runWithEnv(t, nil, "-ctl", "show", "outside")
	if !strings.Contains(stdout, "group:           \n") {
		t.Errorf("show outside: %q lacks an empty group line", stdout)
	}
	_, stdout, _ = runWithEnv(t, nil, "-ctl", "list")
	if !strings.Contains(stdout, "/work  Research") || strings.Count(stdout, "Research") != 1 {
		t.Errorf("list: %q, want the group last on the grouped line only", stdout)
	}
}

func TestFindCtlGroupFoldsOnlyASCII(t *testing.T) {
	groups := []store.Group{{ID: 1, Name: "Étude"}, {ID: 2, Name: "Ops"}}
	if id, err := findCtlGroup(groups, "oPS"); err != nil || *id != 2 {
		t.Errorf("oPS: %v %v, want id 2", id, err)
	}
	if _, err := findCtlGroup(groups, "étude"); err == nil {
		t.Error("étude matched Étude: the groups table folds ASCII only")
	}
}
