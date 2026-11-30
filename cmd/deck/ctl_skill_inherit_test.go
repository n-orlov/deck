package main

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/skill"
	"github.com/n-orlov/deck/internal/store"
)

// skillInheritRE reads one line of the skill's inheritance list: the flag a
// child gets and the field of the parent's `show --json` record it copies.
var skillInheritRE = regexp.MustCompile("(?m)^- (\\w[\\w ]*): `--([a-z-]+)` with your record's `([a-z_]+)`")

// skillInheritRecipe is the skill's inheritance list as flag -> record field.
func skillInheritRecipe(t *testing.T) map[string]string {
	t.Helper()
	recipe := map[string]string{}
	for _, m := range skillInheritRE.FindAllStringSubmatch(skill.Body(), -1) {
		recipe[m[2]] = m[3]
	}
	for _, flag := range []string{"agent", "group", "permission", "cwd"} {
		if recipe[flag] == "" {
			t.Fatalf("the skill does not say which show --json field --%s copies (read %v)", flag, recipe)
		}
	}
	return recipe
}

// R454 (#143 inheritance): the skill copies a child's agent, group, permission
// and cwd from the parent's live `show --json` record, never from the
// launch-time DECK_SESSION_* environment, which a later rename or move leaves
// stale. Following the skill's own recipe after `group move` puts the child in
// the parent's current group.
func TestSkillInheritanceFollowsTheParentsLiveGroup(t *testing.T) {
	if body := skill.Body(); regexp.MustCompile(`--\w[\w-]* "?\$DECK_SESSION_(GROUP|CWD|AGENT|PROFILE|NAME)`).MatchString(body) {
		t.Fatal("the skill passes a launch-time DECK_SESSION_* value as a flag; it must copy the live show --json record")
	}
	recipe := skillInheritRecipe(t)
	settings, ids := ctlGroupProfile(t, "original")
	db, err := store.Open(settings.Paths)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Unix(1000, 0).UnixMilli()
	cwd := t.TempDir()
	if _, err := db.CreateSession(context.Background(), store.CreateSessionInput{
		ID: "id-parent", Name: "parent", CWD: cwd, Agent: "shell", CapturedPath: "/bin/sh", GroupID: &ids[0],
		Status: "idle", StatusSource: "hook", StatusAt: at, CreatedAt: at, NameSource: "user", PermissionProfile: "safe",
	}); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	// The parent was launched in "original" (its DECK_SESSION_GROUP), then moved.
	if code, _, stderr := runWithEnv(t, nil, "-ctl", "group", "move", "parent", "destination"); code != 0 {
		t.Fatalf("group move: exit=%d stderr=%q", code, stderr)
	}
	code, stdout, stderr := runWithEnv(t, nil, "-ctl", "show", "#id-parent", "--json")
	if code != 0 {
		t.Fatalf("show: exit=%d stderr=%q", code, stderr)
	}
	var record map[string]any
	ctlOneJSON(t, stdout, &record)
	args := []string{"--name", "child"}
	for _, flag := range []string{"agent", "group", "permission", "cwd"} {
		value, _ := record[recipe[flag]].(string)
		if flag == "agent" {
			if value != "shell" {
				t.Fatalf("record %s = %q, want shell", recipe[flag], value)
			}
			continue // ctlNewShellIn passes --agent shell itself
		}
		args = append(args, "--"+flag, value)
	}
	if code, stdout, stderr := ctlNewShellIn(args...); code != 0 || stdout != "child\n" {
		t.Fatalf("new %v: exit=%d stdout=%q stderr=%q", args, code, stdout, stderr)
	}
	sessions, _ := ctlGroupState(t, settings)
	for _, s := range sessions {
		if s.Name != "child" {
			continue
		}
		if s.GroupName != "destination" || s.CWD != cwd || s.PermissionProfile != "safe" || s.Agent != "shell" {
			t.Fatalf("child = group %q cwd %q permission %q agent %q, want destination %q safe shell",
				s.GroupName, s.CWD, s.PermissionProfile, s.Agent, cwd)
		}
		return
	}
	t.Fatalf("no child among %d sessions", len(sessions))
}
