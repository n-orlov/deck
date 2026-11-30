package main

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

// ctlGroupEventRow is one events row of a ctl.group.* kind.
type ctlGroupEventRow struct {
	Kind, Session, Payload string
}

// ctlGroupEventRows is every ctl.group.* events row, oldest first; Session is ""
// for a row of no session (NULL session id).
func ctlGroupEventRows(t *testing.T, settings config.Settings) []ctlGroupEventRow {
	t.Helper()
	db, err := store.Open(settings.Paths)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	rows, err := db.DB().QueryContext(context.Background(),
		`SELECT kind, COALESCE(session_id, ''), COALESCE(payload, '') FROM events WHERE kind LIKE 'ctl.group.%' ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []ctlGroupEventRow
	for rows.Next() {
		var r ctlGroupEventRow
		if err := rows.Scan(&r.Kind, &r.Session, &r.Payload); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

// ctlGroupAuditLines is every ctl.group.* line of the profile's audit log.
func ctlGroupAuditLines(t *testing.T, settings config.Settings) []map[string]any {
	t.Helper()
	f, err := os.Open(filepath.Join(settings.Paths.LogDir, "deck.jsonl"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var out []map[string]any
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var line map[string]any
		if err := json.Unmarshal(sc.Bytes(), &line); err != nil {
			t.Fatalf("audit line %q: %v", sc.Text(), err)
		}
		if event, _ := line["event"].(string); strings.HasPrefix(event, "ctl.group.") {
			out = append(out, line)
		}
	}
	return out
}

// ctlGroupWantRecord checks the profile holds exactly one new ctl.group.<sub>
// event of no session and one audit line of that name, counting from the
// given totals.
func ctlGroupWantRecord(t *testing.T, settings config.Settings, sub string, events, lines int) {
	t.Helper()
	kind := "ctl.group." + sub
	rows, audit := ctlGroupEventRows(t, settings), ctlGroupAuditLines(t, settings)
	if len(rows) != events || rows[events-1].Kind != kind || rows[events-1].Session != "" {
		t.Errorf("%s: events = %+v, want %d rows ending in %s of no session", sub, rows, events, kind)
	}
	if len(audit) != lines || audit[lines-1]["event"] != kind {
		t.Errorf("%s: audit lines = %v, want %d ending in %s", sub, audit, lines, kind)
	}
	if lines > 0 && (audit[lines-1]["timestamp"] == nil || audit[lines-1]["session_id"] != nil) {
		t.Errorf("%s: audit line %v wants a timestamp and no session id", sub, audit[lines-1])
	}
}

// R451: group new, rename and delete each write one events row and one audit
// line of their own kind; group list writes neither.
func TestCtlGroupNewRenameDeleteEachWriteOneEventAndOneAuditLine(t *testing.T) {
	settings, _ := ctlGroupProfile(t)
	for i, step := range []struct {
		sub  string
		args []string
	}{
		{"new", []string{"new", "crew"}},
		{"rename", []string{"rename", "crew", "team"}},
		{"delete", []string{"delete", "team"}},
	} {
		if code, _, stderr := runWithEnv(t, nil, append([]string{"-ctl", "group"}, step.args...)...); code != 0 || stderr != "" {
			t.Fatalf("group %s: exit=%d stderr=%q", step.sub, code, stderr)
		}
		ctlGroupWantRecord(t, settings, step.sub, i+1, i+1)
		if code, _, stderr := runWithEnv(t, nil, "-ctl", "group", "list"); code != 0 || stderr != "" {
			t.Fatalf("group list: exit=%d stderr=%q", code, stderr)
		}
		ctlGroupWantRecord(t, settings, step.sub, i+1, i+1)
	}
	rows := ctlGroupEventRows(t, settings)
	for i, want := range []string{`{"group":"crew"}`, `{"group":"team","previous":"crew"}`, `{"group":"team","sessions":"none"}`} {
		if rows[i].Payload != want {
			t.Errorf("event %d payload = %q, want %q", i, rows[i].Payload, want)
		}
	}
}

// R451: a call that changed nothing (an existing group, a refused delete, a rename
// to a missing group) writes no record.
func TestCtlGroupVerbsThatChangeNothingWriteNoRecord(t *testing.T) {
	settings, ids := ctlGroupProfile(t, "crew")
	ctlGroupSeed(t, settings, "one", &ids[0])
	for _, args := range [][]string{
		{"new", "crew"}, {"rename", "nosuch", "x"}, {"delete", "crew"}, {"delete", "nosuch"}, {"move", "nosuch", "crew"}, {"move", "one", "crew"},
	} {
		runWithEnv(t, nil, append([]string{"-ctl", "group"}, args...)...)
	}
	if rows, lines := ctlGroupEventRows(t, settings), ctlGroupAuditLines(t, settings); len(rows) != 0 || len(lines) != 0 {
		t.Errorf("events = %+v, audit lines = %v, want none", rows, lines)
	}
}

// R451: one group move of two sessions writes a ctl.group.move event on each and
// exactly one audit line; a session already in the target gets no event.
func TestCtlGroupMoveWritesOneEventPerChangedSessionAndOneAuditLine(t *testing.T) {
	settings, ids := ctlGroupProfile(t, "crew")
	ctlGroupSeed(t, settings, "one", nil)
	ctlGroupSeed(t, settings, "two", nil)
	ctlGroupSeed(t, settings, "home", &ids[0])
	if code, _, stderr := runWithEnv(t, nil, "-ctl", "group", "move", "one", "two", "home", "crew"); code != 0 || stderr != "" {
		t.Fatalf("exit=%d stderr=%q", code, stderr)
	}
	rows := ctlGroupEventRows(t, settings)
	if len(rows) != 2 || rows[0].Kind != "ctl.group.move" || rows[1].Kind != "ctl.group.move" ||
		rows[0].Session != "id-one" || rows[1].Session != "id-two" {
		t.Fatalf("events = %+v, want ctl.group.move on id-one then id-two", rows)
	}
	if rows[0].Payload != `{"from":"default","to":"crew"}` {
		t.Errorf("payload = %q", rows[0].Payload)
	}
	lines := ctlGroupAuditLines(t, settings)
	if len(lines) != 1 || lines[0]["event"] != "ctl.group.move" || lines[0]["group"] != "crew" || lines[0]["sessions"] != float64(2) {
		t.Errorf("audit lines = %v, want one ctl.group.move for crew over 2 sessions", lines)
	}
}

// R451: a group delete that also deletes its members writes the members' own
// ctl.delete records plus one ctl.group.delete.
func TestCtlGroupDeleteWithSessionsWritesOneGroupEvent(t *testing.T) {
	settings, ids := ctlGroupProfile(t, "crew")
	ctlGroupSeed(t, settings, "one", &ids[0])
	if code, _, stderr := runWithEnv(t, nil, "-ctl", "group", "delete", "crew", "--delete-sessions", "--yes"); code != 0 {
		t.Fatalf("exit=%d stderr=%q", code, stderr)
	}
	rows := ctlGroupEventRows(t, settings)
	if len(rows) != 1 || rows[0].Payload != `{"group":"crew","sessions":"deleted"}` {
		t.Errorf("events = %+v, want one ctl.group.delete over deleted sessions", rows)
	}
	if lines := ctlGroupAuditLines(t, settings); len(lines) != 1 {
		t.Errorf("audit lines = %v, want one", lines)
	}
}

// R451: the create dialog's remembered last group, once `-ctl group delete`
// removes its group, reads back as default, for both delete modes.
func TestCtlGroupDeleteMakesTheRememberedCreateGroupFallBackToDefault(t *testing.T) {
	for _, flag := range []string{"--move-to-default", "--delete-sessions"} {
		settings, ids := ctlGroupProfile(t, "crew")
		ctlGroupSeed(t, settings, "one", &ids[0])
		remember := func() *int64 {
			db, err := store.Open(settings.Paths)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close() }()
			if err := db.SetLastCreateGroup(context.Background(), ids[0]); err != nil {
				t.Fatal(err)
			}
			got, err := db.GetLastCreateGroup(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			return got
		}
		if got := remember(); got == nil || *got != ids[0] {
			t.Fatalf("remembered group = %v, want %d before the delete", got, ids[0])
		}
		if code, _, stderr := runWithEnv(t, nil, "-ctl", "group", "delete", "crew", flag, "--yes"); code != 0 {
			t.Fatalf("delete %s: exit=%d stderr=%q", flag, code, stderr)
		}
		db, err := store.Open(settings.Paths)
		if err != nil {
			t.Fatal(err)
		}
		got, err := db.GetLastCreateGroup(context.Background())
		_ = db.Close()
		if err != nil || got != nil {
			t.Errorf("%s: remembered group = %v (%v), want default (nil)", flag, got, err)
		}
	}
}
