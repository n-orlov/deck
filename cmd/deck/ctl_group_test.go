package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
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
	env = append(env, "DECK_TMUX_SOCKET="+socket, "SHELL=/bin/sh")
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

// R434, R431, steer 002: a group that does not exist is exit 2 (usage); no
// session and no group is created.
func TestCtlNewGroupUnknownNameIsUsageAndCreatesNothing(t *testing.T) {
	settings, _ := ctlGroupProfile(t, "Ops")
	code, stdout, stderr := ctlNewShellIn("--name", "orphan", "--group", "nosuch")
	if code != 2 || stdout != "" || !strings.HasPrefix(stderr, "deck -ctl new: ") || !strings.Contains(stderr, `"nosuch"`) {
		t.Fatalf("exit=%d stdout=%q stderr=%q, want 2 and `deck -ctl new: no group \"nosuch\"...`", code, stdout, stderr)
	}
	sessions, groups := ctlGroupState(t, settings)
	if len(sessions) != 0 || len(groups) != 1 {
		t.Errorf("after the refusal: %d sessions and %d groups, want 0 and 1", len(sessions), len(groups))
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
