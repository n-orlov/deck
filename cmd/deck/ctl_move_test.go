package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

// moveEnv is a default profile and a profile "work" with no session yet. No
// tmux server runs on the private socket both are told to use, so no session
// has a pane. That each profile uses its own socket is proven in
// features/ctl_move.feature.
type moveEnv struct {
	t   *testing.T
	env []string
}

func newMoveEnv(t *testing.T) moveEnv {
	t.Helper()
	privateTmuxSocket(t)
	e := moveEnv{t: t, env: seedCtlSessions(t, nil, nil)}
	if code, _, stderr := runWithEnv(t, e.env, "--create-profile", "work"); code != 0 {
		t.Fatalf("--create-profile work: exit %d, %q", code, stderr)
	}
	return e
}

func (e moveEnv) settings(profile string) config.Settings {
	e.t.Helper()
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, profile)
	if err != nil {
		e.t.Fatal(err)
	}
	return settings
}

// do runs f on profile's store.
func (e moveEnv) do(profile string, f func(*store.Store) error) {
	e.t.Helper()
	db, err := store.Open(e.settings(profile).Paths)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err := f(db); err != nil {
		e.t.Fatal(err)
	}
}

func (e moveEnv) exec(profile, query string) {
	e.t.Helper()
	e.do(profile, func(db *store.Store) error {
		_, err := db.DB().Exec(query)
		return err
	})
}

// seed writes a stopped shell session with the id "id-<name>", in the group
// called group when that is not "".
func (e moveEnv) seed(profile, name, group string) {
	e.t.Helper()
	e.seedAgent(profile, name, group, "shell", "/work", "")
}

func (e moveEnv) seedAgent(profile, name, group, kind, cwd, conversation string) {
	e.t.Helper()
	e.do(profile, func(db *store.Store) error {
		ctx := context.Background()
		var groupID *int64
		if group != "" {
			found, _, err := ctlEnsureGroup(ctx, db, group)
			if err != nil {
				return err
			}
			groupID = &found.ID
		}
		at := time.Unix(1000, 0).UnixMilli()
		_, err := db.CreateSession(ctx, store.CreateSessionInput{
			ID: "id-" + name, Name: name, CWD: cwd, Agent: kind, CapturedPath: "/bin", GroupID: groupID, ConversationID: conversation,
			Status: "stopped", StatusSource: "tmux", StatusAt: at, CreatedAt: at, NameSource: "user", PermissionProfile: "safe",
		})
		return err
	})
}

// dump is every row a move can write in profile.
func (e moveEnv) dump(profile string) string {
	e.t.Helper()
	var b strings.Builder
	for _, table := range []string{"sessions", "events", "groups", "moved_sessions"} {
		e.do(profile, func(db *store.Store) error {
			rows, err := db.DB().Query(`SELECT * FROM ` + table + ` ORDER BY 1`)
			if err != nil {
				return err
			}
			defer func() { _ = rows.Close() }()
			columns, err := rows.Columns()
			if err != nil {
				return err
			}
			for rows.Next() {
				values, into := make([]any, len(columns)), make([]any, len(columns))
				for i := range values {
					into[i] = &values[i]
				}
				if err := rows.Scan(into...); err != nil {
					return err
				}
				fmt.Fprintln(&b, table, values)
			}
			return rows.Err()
		})
	}
	return b.String()
}

// value is the one value query reads in profile.
func (e moveEnv) value(profile, query string, args ...any) string {
	e.t.Helper()
	var value string
	e.do(profile, func(db *store.Store) error { return db.DB().QueryRow(query, args...).Scan(&value) })
	return value
}

// live reports whether profile has the session id, not deleted.
func (e moveEnv) live(profile, id string) bool {
	e.t.Helper()
	return e.value(profile, `SELECT COUNT(*) FROM sessions WHERE id = ? AND deleted_at = 0`, id) == "1"
}

// records is the ctl.move events and audit lines of the session id in profile.
func (e moveEnv) records(profile, id string) (events []string, lines int) {
	e.t.Helper()
	e.do(profile, func(db *store.Store) error {
		rows, err := db.DB().Query(`SELECT payload FROM events WHERE session_id = ? AND kind = 'ctl.move' ORDER BY seq`, id)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var payload string
			if err := rows.Scan(&payload); err != nil {
				return err
			}
			events = append(events, payload)
		}
		return rows.Err()
	})
	log, err := os.ReadFile(filepath.Join(e.settings(profile).Paths.LogDir, "deck.jsonl"))
	if err != nil && !os.IsNotExist(err) {
		e.t.Fatal(err)
	}
	for _, line := range strings.Split(string(log), "\n") {
		if strings.Contains(line, `"event":"ctl.move"`) && strings.Contains(line, `"session_id":"`+id+`"`) {
			lines++
		}
	}
	return events, lines
}

func (e moveEnv) run(args ...string) (int, string, string) {
	e.t.Helper()
	return runWithEnv(e.t, e.env, args...)
}

// expect runs args, which must succeed, and checks both streams exactly.
func (e moveEnv) expect(stdout, stderr string, args ...string) {
	e.t.Helper()
	gotCode, gotOut, gotErr := e.run(args...)
	if gotCode != 0 || gotOut != stdout || gotErr != stderr {
		e.t.Fatalf("deck %q = %d, %q, %q; want 0, %q, %q", args, gotCode, gotOut, gotErr, stdout, stderr)
	}
}

// R572: stdout, the group each session arrives in and the record in both
// profiles; a move back while the tombstone is still there.
func TestCtlMoveMovesRecordsAndMovesBack(t *testing.T) {
	e := newMoveEnv(t)
	e.seed("default", "one", "Team")
	e.seed("default", "two", "")
	e.expect("one: moved to profile \"work\", group \"Team\"\ntwo: moved to profile \"work\"\n", "created group \"Team\"\n",
		"-ctl", "move", "one", "#id-two", "two", "#id-one", "--to-profile", "work")
	for _, id := range []string{"id-one", "id-two"} {
		for _, side := range []struct{ profile, payload string }{
			{"default", `{"to_profile":"work"}`}, {"work", `{"from_profile":"default"}`},
		} {
			events, lines := e.records(side.profile, id)
			if !slices.Equal(events, []string{side.payload}) || lines != 1 {
				t.Errorf("profile %s, %s: events %v and %d audit lines, want one %s and one line", side.profile, id, events, lines, side.payload)
			}
		}
		if e.live("default", id) || !e.live("work", id) {
			t.Errorf("%s: live in default %v, in work %v", id, e.live("default", id), e.live("work", id))
		}
	}
	for _, args := range [][]string{{"show", "one"}, {"resume", "one"}} {
		if code, _, stderr := e.run(append([]string{"-ctl"}, args...)...); code != ctlExitNotFound {
			t.Errorf("-ctl %q in the old profile: exit %d, %q, want 3", args, code, stderr)
		}
	}
	if code, stdout, _ := e.run("-ctl", "list"); code != 0 || strings.Contains(stdout, "one") {
		t.Errorf("-ctl list in the old profile: exit %d, %q", code, stdout)
	}

	code, stdout, stderr := e.run("work", "-ctl", "move", "one", "two", "--to-profile=default", "--json")
	if code != 0 || stderr != "" {
		t.Fatalf("move back: exit %d, %q", code, stderr)
	}
	var got []map[string]any
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatal(err)
	}
	want := []map[string]any{
		{"id": "id-one", "name": "one", "from_profile": "work", "to_profile": "default", "group": "Team", "group_created": false},
		{"id": "id-two", "name": "two", "from_profile": "work", "to_profile": "default", "group": "default", "group_created": false},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("--json = %v, want %v", got, want)
	}
	if !e.live("default", "id-one") || e.live("work", "id-one") {
		t.Fatal("one did not come back")
	}
}

// R572: --group names the group, matched without regard to case and created
// once when it does not exist; --group default is the default group.
func TestCtlMoveGroupOption(t *testing.T) {
	e := newMoveEnv(t)
	for _, name := range []string{"one", "two", "three", "four"} {
		e.seed("default", name, "Team")
	}
	code, stdout, stderr := e.run("-ctl", "move", "one", "two", "--to-profile", "work", "--group", "Other", "--json")
	if code != 0 || stderr != "created group \"Other\"\n" || strings.Count(stdout, `"group":"Other","group_created":true`) != 2 {
		t.Fatalf("--group Other: %d, %q, %q", code, stdout, stderr)
	}
	e.expect("three: moved to profile \"work\", group \"Other\"\n", "", "-ctl", "move", "three", "--to-profile", "work", "--group=oTHER")
	e.expect("four: moved to profile \"work\"\n", "", "-ctl", "move", "--group", "Default", "--to-profile", "work", "--", "four")
	if got := e.value("work", `SELECT COUNT(*) FROM sessions WHERE id = 'id-four' AND group_id IS NULL`); got != "1" {
		t.Errorf("four is not in the default group")
	}
	if got := e.value("work", `SELECT group_concat(name) FROM groups`); got != "Other" {
		t.Errorf("groups of work = %q, want only Other", got)
	}
}

// startPane runs a session with a live pane for slug on the private socket.
func startPane(t *testing.T, slug string) {
	t.Helper()
	const socket = "ctl-address-test" // privateTmuxSocket's
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() })
	if out, err := exec.Command("tmux", "-L", socket, "new-session", "-d", "-s", "deck_"+slug, "sleep 60").CombinedOutput(); err != nil {
		t.Fatalf("start a pane: %v: %s", err, out)
	}
}

// R572: every refusal returns its exit code for the whole call and changes
// neither database, whatever other session the call names first.
func TestCtlMoveRefusalsChangeNothing(t *testing.T) {
	e := newMoveEnv(t)
	for _, name := range []string{"fine", "busy", "paned", "taken", "slugged", "ided", "kept", "unfinished"} {
		e.seed("default", name, "Team")
	}
	e.exec("default", `UPDATE sessions SET status = 'idle' WHERE name = 'busy'`)
	e.exec("default", `UPDATE sessions SET unfinished_from = 'work' WHERE name = 'unfinished'`)
	startPane(t, "paned")
	e.seed("work", "taken", "")
	e.seed("work", "kept", "")
	e.exec("work", `UPDATE sessions SET id = 'other-kept', archived_at = 5 WHERE name = 'kept'`)
	e.seed("work", "holds-slug", "")
	e.exec("work", `UPDATE sessions SET slug = 'slugged' WHERE name = 'holds-slug'`)
	e.seed("work", "holds-id", "")
	e.exec("work", `UPDATE sessions SET id = 'id-ided' WHERE name = 'holds-id'`)
	before := e.dump("default") + e.dump("work")

	for _, tc := range []struct {
		code int
		says string
		args []string
	}{
		{ctlExitUsage, "one or more sessions", []string{"--to-profile", "work"}},
		{ctlExitUsage, "--to-profile", []string{"fine"}},
		{ctlExitUsage, "takes a value", []string{"fine", "--to-profile"}},
		{ctlExitUsage, "takes a value", []string{"fine", "--to-profile", "work", "--group"}},
		{ctlExitUsage, "unknown option", []string{"fine", "--to-profile", "work", "--force"}},
		{ctlExitUsage, "lowercase", []string{"fine", "--to-profile", "Bad"}},
		{ctlExitUsage, "", []string{"fine", "--to-profile", ""}},
		{ctlExitUsage, "already", []string{"fine", "--to-profile", "default"}},
		{ctlExitUsage, "", []string{"fine", "--to-profile", "work", "--group", "-x"}},
		{ctlExitUsage, "", []string{"fine", "--to-profile", "work", "--group", "#x"}},
		{ctlExitNotFound, `no profile "nosuch"`, []string{"fine", "--to-profile", "nosuch"}},
		{ctlExitNotFound, `no session "missing"`, []string{"fine", "missing", "--to-profile", "work"}},
		{ctlExitNotFound, `no session "work/taken"`, []string{"fine", "work/taken", "--to-profile", "work"}},
		{ctlExitRefused, `"busy" is idle, not stopped: stop it first`, []string{"fine", "busy", "--to-profile", "work"}},
		{ctlExitRefused, `"paned" has a live pane: stop it first`, []string{"fine", "paned", "--to-profile", "work"}},
		{ctlExitRefused, `"taken"`, []string{"fine", "taken", "--to-profile", "work"}},
		{ctlExitRefused, `"holds-slug"`, []string{"fine", "slugged", "--to-profile", "work"}},
		{ctlExitRefused, `"holds-id"`, []string{"fine", "ided", "--to-profile", "work"}},
		{ctlExitRefused, `"kept"`, []string{"fine", "kept", "--to-profile", "work"}},
		{ctlExitRefused, `unfinished move`, []string{"fine", "unfinished", "--to-profile", "work"}},
	} {
		args := append([]string{"-ctl", "move"}, tc.args...)
		code, stdout, stderr := e.run(args...)
		if code != tc.code || stdout != "" || !strings.Contains(stderr, tc.says) || strings.Count(stderr, "\n") != 1 {
			t.Errorf("deck %q = %d, %q, %q; want %d and one line saying %q", args, code, stdout, stderr, tc.code, tc.says)
		}
		if after := e.dump("default") + e.dump("work"); after != before {
			t.Fatalf("deck %q changed a database:\n%s\nwas\n%s", args, after, before)
		}
	}
	if _, err := os.Stat(e.settings("nosuch").Paths.DataDir); !os.IsNotExist(err) {
		t.Errorf("profile nosuch was created: %v", err)
	}
}

// R572: a refused call creates no state database and no other file either, in a
// profile that has none yet, be it <p> or the call's own. A move creates it.
func TestCtlMoveRefusalCreatesNoDatabase(t *testing.T) {
	e := newMoveEnv(t)
	e.seed("default", "fine", "")
	e.seed("default", "busy", "")
	e.seed("default", "paned", "")
	e.seed("default", "unfinished", "")
	e.exec("default", `UPDATE sessions SET status = 'idle' WHERE name = 'busy'`)
	e.exec("default", `UPDATE sessions SET unfinished_from = 'work' WHERE name = 'unfinished'`)
	startPane(t, "paned")
	before, files := e.dump("default"), e.workFiles()
	if slices.Contains(files, "state.db") {
		t.Fatalf("work starts with a database: %v", files)
	}
	for _, tc := range []struct {
		code int
		says string
		args []string
	}{
		{ctlExitNotFound, `no session "missing"`, []string{"-ctl", "move", "missing", "--to-profile", "work"}},
		{ctlExitNotFound, `no session "missing"`, []string{"-ctl", "move", "fine", "missing", "--to-profile", "work", "--group", "New"}},
		{ctlExitRefused, `"busy" is idle`, []string{"-ctl", "move", "fine", "busy", "--to-profile", "work"}},
		{ctlExitRefused, `"paned" has a live pane`, []string{"-ctl", "move", "fine", "paned", "--to-profile", "work"}},
		{ctlExitRefused, `unfinished move`, []string{"-ctl", "move", "fine", "unfinished", "--to-profile", "work"}},
		{ctlExitNotFound, `no session "fine"`, []string{"work", "-ctl", "move", "fine", "--to-profile", "default"}},
	} {
		code, stdout, stderr := e.run(tc.args...)
		if code != tc.code || stdout != "" || !strings.Contains(stderr, tc.says) || strings.Count(stderr, "\n") != 1 {
			t.Errorf("deck %q = %d, %q, %q; want %d and one line saying %q", tc.args, code, stdout, stderr, tc.code, tc.says)
		}
		if after := e.workFiles(); !slices.Equal(after, files) {
			t.Fatalf("deck %q left %v in work, want %v", tc.args, after, files)
		}
		if after := e.dump("default"); after != before {
			t.Fatalf("deck %q changed the database:\n%s\nwas\n%s", tc.args, after, before)
		}
	}
	e.expect("fine: moved to profile \"work\", group \"New\"\n", "created group \"New\"\n",
		"-ctl", "move", "fine", "--to-profile", "work", "--group", "New")
	if !e.live("work", "id-fine") || e.live("default", "id-fine") {
		t.Fatal("fine did not move to the profile that had no database")
	}
}

// workFiles lists what the data and log directories of "work" hold.
func (e moveEnv) workFiles() (names []string) {
	e.t.Helper()
	paths := e.settings("work").Paths
	for _, dir := range []string{paths.DataDir, paths.LogDir} {
		entries, err := os.ReadDir(dir)
		if err != nil && !os.IsNotExist(err) {
			e.t.Fatal(err)
		}
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
	}
	return names
}

// R572: an audit line that cannot be written is exit 1, the session printed as
// moved and nothing undone. The sessions after it are not tried.
func TestCtlMoveAuditFailureUndoesNothing(t *testing.T) {
	for _, broken := range []string{"default", "work"} {
		t.Run(broken, func(t *testing.T) {
			e := newMoveEnv(t)
			e.seed("default", "one", "")
			e.seed("default", "two", "")
			log := filepath.Join(e.settings(broken).Paths.LogDir, "deck.jsonl")
			if err := os.RemoveAll(log); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(log, 0o700); err != nil {
				t.Fatal(err)
			}
			code, stdout, stderr := e.run("-ctl", "move", "one", "two", "--to-profile", "work")
			if code != ctlExitFailure || stdout != "one: moved to profile \"work\"\n" ||
				!strings.Contains(stderr, `"one" moved to profile "work", but`) || !strings.Contains(stderr, `audit the move in profile "`+broken+`"`) {
				t.Fatalf("move = %d, %q, %q", code, stdout, stderr)
			}
			if e.live("default", "id-one") || !e.live("work", "id-one") || !e.live("default", "id-two") {
				t.Fatal("want one moved and two not tried")
			}
		})
	}
}

// R573: after a failure at step 4 the row in <p> cannot be resumed and names
// the call to repeat, which finishes the move and prints the session it names.
func TestCtlMoveAgainFinishesAMoveCutAtStep4(t *testing.T) {
	e := newMoveEnv(t)
	for _, name := range []string{"one", "two", "other"} {
		e.seed("default", name, "Team")
	}
	cut := `CREATE TRIGGER cut BEFORE UPDATE OF unfinished_from ON sessions WHEN NEW.unfinished_from IS NULL
		BEGIN SELECT RAISE(ABORT, 'cut at step 4'); END`
	e.exec("work", cut)
	for _, name := range []string{"one", "two"} {
		// A record already there would be finished first: put it aside.
		e.exec("default", `DELETE FROM moved_sessions`)
		code, stdout, stderr := e.run("-ctl", "move", name, "--to-profile", "work")
		if code != ctlExitFailure || !strings.Contains(stdout, name+": moved to profile") || !strings.Contains(stderr, "cut at step 4") {
			t.Fatalf("move %s = %d, %q, %q", name, code, stdout, stderr)
		}
		code, _, stderr = e.run("work", "-ctl", "resume", name)
		want := fmt.Sprintf("repeat `deck default -ctl move '#id-%s' --to-profile work`", name)
		if code != ctlExitRefused && code != ctlExitFailure || !strings.Contains(stderr, want) {
			t.Fatalf("resume of the unfinished %s = %d, %q, want it to say %s", name, code, stderr, want)
		}
	}
	e.exec("default", `INSERT INTO moved_sessions (session_id, to_profile, name, moved_at) VALUES ('id-one', 'work', 'one', 1)`)
	e.exec("work", `DROP TRIGGER cut`)

	// "one" is named: finished and printed. "two" is not: finished only.
	e.expect("one: moved to profile \"work\", group \"Team\"\nother: moved to profile \"work\", group \"Team\"\n",
		"finished the move of \"one\"\nfinished the move of \"two\"\n",
		"-ctl", "move", "one", "other", "--to-profile", "work")
	if got := e.value("work", `SELECT COUNT(*) FROM sessions WHERE unfinished_from IS NOT NULL`); got != "0" {
		t.Fatalf("%s rows are still unfinished", got)
	}
	if got := e.value("default", `SELECT COUNT(*) FROM moved_sessions`); got != "0" {
		t.Fatalf("%s move records are left", got)
	}
	// A move made completely is not found any more.
	if code, _, _ := e.run("-ctl", "move", "one", "--to-profile", "work"); code != ctlExitNotFound {
		t.Fatalf("repeated move: exit %d, want 3", code)
	}
}

// R573: by #<id> too, and a refusal of another session still reports what the
// call finished.
func TestCtlMoveFinishedByIDBesideARefusal(t *testing.T) {
	e := newMoveEnv(t)
	e.seed("default", "one", "")
	e.seed("default", "busy", "")
	e.exec("default", `UPDATE sessions SET status = 'idle' WHERE name = 'busy'`)
	e.exec("work", `CREATE TRIGGER cut BEFORE UPDATE OF unfinished_from ON sessions WHEN NEW.unfinished_from IS NULL
		BEGIN SELECT RAISE(ABORT, 'cut at step 4'); END`)
	e.run("-ctl", "move", "one", "--to-profile", "work")
	// Still cut: the call fails before it moves anything.
	code, stdout, stderr := e.run("-ctl", "move", "busy", "--to-profile", "work")
	if code != ctlExitFailure || stdout != "" || !strings.Contains(stderr, `finish the move of "one"`) {
		t.Fatalf("move = %d, %q, %q", code, stdout, stderr)
	}
	e.exec("work", `DROP TRIGGER cut`)
	code, stdout, stderr = e.run("-ctl", "move", "busy", "#id-one", "--to-profile", "work")
	if code != ctlExitRefused || stdout != "one: moved to profile \"work\"\n" || !strings.HasPrefix(stderr, "finished the move of \"one\"\n") {
		t.Fatalf("move = %d, %q, %q", code, stdout, stderr)
	}
}

// R573: the call a refused launch suggests holds the id and not the name, which
// a shell would run parts of, and pasted into a shell it finishes the move,
// whether the row here is still live (cut at step 3) or tombstoned (at step 4).
func TestCtlMoveSuggestionPastes(t *testing.T) {
	const name, id = "a$(touch x)`y`", "0b1e7c52-3f6a-4d8e-9a41-6c2d5f708192"
	for _, tc := range []struct {
		cut        string
		sourceLive bool
		triggers   map[string]string
	}{
		{"step3", true, map[string]string{
			"default": `CREATE TRIGGER cut BEFORE INSERT ON moved_sessions BEGIN SELECT RAISE(ABORT, 'cut'); END`,
			"work":    `CREATE TRIGGER cut BEFORE UPDATE OF deleted_at ON sessions BEGIN SELECT RAISE(ABORT, 'cut'); END`,
		}},
		{"step4", false, map[string]string{
			"work": `CREATE TRIGGER cut BEFORE UPDATE OF unfinished_from ON sessions WHEN NEW.unfinished_from IS NULL
				BEGIN SELECT RAISE(ABORT, 'cut'); END`,
		}},
	} {
		t.Run(tc.cut, func(t *testing.T) {
			e := newMoveEnv(t)
			e.do("default", func(db *store.Store) error {
				_, err := db.CreateSession(context.Background(), store.CreateSessionInput{
					ID: id, Name: name, CWD: "/work", Agent: "shell", CapturedPath: "/bin",
					Status: "stopped", StatusSource: "tmux", StatusAt: 1, CreatedAt: 1, NameSource: "user", PermissionProfile: "safe",
				})
				return err
			})
			for profile, trigger := range tc.triggers {
				e.exec(profile, trigger)
			}
			code, _, cutErr := e.run("-ctl", "move", "#"+id, "--to-profile", "work")
			if code != ctlExitFailure {
				t.Fatalf("cut move = %d, %q, want %d", code, cutErr, ctlExitFailure)
			}
			if e.live("default", id) != tc.sourceLive || !e.live("work", id) {
				t.Fatalf("the move was not cut where the case wants it: %q", cutErr)
			}
			for profile := range tc.triggers {
				e.exec(profile, `DROP TRIGGER cut`)
			}

			_, _, stderr := e.run("work", "-ctl", "resume", "#"+id)
			_, rest, _ := strings.Cut(stderr, ", repeat `")
			command, _, found := strings.Cut(rest, "` to finish it")
			if strings.Contains(command, name) {
				t.Fatalf("the suggested command %q holds the name", command)
			}
			if want := "deck default -ctl move '#" + id + "' --to-profile work"; !found || command != want {
				t.Fatalf("resume suggests %q, want %q, in %q", command, want, stderr)
			}
			out, err := exec.Command("sh", "-c", `deck() { printf '%s\n' "$@"; }; `+command).Output()
			if err != nil {
				t.Fatal(err)
			}
			args := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
			if code, stdout, stderr := e.run(args...); code != 0 || !strings.HasSuffix(stdout, ": moved to profile \"work\"\n") {
				t.Fatalf("%q = %d, %q, %q", args, code, stdout, stderr)
			}
			if e.live("default", id) || e.value("work", `SELECT COUNT(*) FROM sessions WHERE id = ? AND deleted_at = 0 AND unfinished_from IS NULL`, id) != "1" {
				t.Fatal("the suggested command did not finish the move")
			}
		})
	}
}

// R573: a session that stops the call after the first check leaves the ones
// before it moved and does not try the ones after it.
func TestCtlMoveStoppedByTheSecondOfThree(t *testing.T) {
	for _, tc := range []struct {
		name, profile, trigger, says string
		code                         int
	}{
		{"recheck", "default", `CREATE TRIGGER stop_b AFTER UPDATE OF deleted_at ON sessions
			WHEN OLD.id = 'id-a' AND NEW.deleted_at != 0
			BEGIN UPDATE sessions SET status = 'running' WHERE id = 'id-b'; END`, "is running, not stopped", ctlExitRefused},
		{"write", "work", `CREATE TRIGGER stop_b BEFORE INSERT ON sessions WHEN NEW.id = 'id-b'
			BEGIN SELECT RAISE(ABORT, 'no room'); END`, "no room", ctlExitFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newMoveEnv(t)
			for _, name := range []string{"a", "b", "c"} {
				e.seed("default", name, "")
			}
			e.exec(tc.profile, tc.trigger)
			row := `SELECT * FROM (SELECT json_array(name, slug, status_seq, deleted_at, unfinished_from, conversation_id) FROM sessions WHERE id = 'id-b')`
			before := e.value("default", row)
			code, stdout, stderr := e.run("-ctl", "move", "a", "b", "c", "--to-profile", "work")
			if code != tc.code || stdout != "a: moved to profile \"work\"\n" ||
				!strings.Contains(stderr, `stopped at session "b"`) || !strings.Contains(stderr, tc.says) {
				t.Fatalf("move = %d, %q, %q", code, stdout, stderr)
			}
			for _, profile := range []string{"default", "work"} {
				if events, lines := e.records(profile, "id-a"); len(events) != 1 || lines != 1 {
					t.Errorf("a in %s: %v and %d lines, want one each", profile, events, lines)
				}
				for _, id := range []string{"id-b", "id-c"} {
					if events, lines := e.records(profile, id); len(events) != 0 || lines != 0 {
						t.Errorf("%s in %s: %v and %d lines, want none", id, profile, events, lines)
					}
				}
			}
			if after := e.value("default", row); after != before {
				t.Errorf("b in default is %s, was %s", after, before)
			}
			if got := e.value("work", `SELECT group_concat(id) FROM sessions`); got != "id-a" {
				t.Errorf("work holds %q, want only a", got)
			}
			if got := e.value("default", `SELECT COUNT(*) FROM sessions WHERE id = 'id-c' AND deleted_at = 0 AND status = 'stopped'`); got != "1" {
				t.Errorf("c is no longer live and stopped in default")
			}
		})
	}
}

const movedConversation = "6a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"

// R572: when only the old profile would find the conversation, the move says so,
// exits 0 and the used mark arrives set.
func TestCtlMoveNotesAConversationTheNewProfileWouldNotFind(t *testing.T) {
	for _, tc := range []struct {
		kind, variable string
		transcript     func(root, cwd string) string
	}{
		{"claude", "CLAUDE_CONFIG_DIR", func(root, cwd string) string {
			return filepath.Join(root, "projects", agent.ClaudeProjectDir(cwd), movedConversation+".jsonl")
		}},
		{"agy", "HOME", func(root, _ string) string {
			return filepath.Join(root, ".gemini", "antigravity-cli", "brain", movedConversation, ".system_generated", "logs", "transcript_full.jsonl")
		}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			e := newMoveEnv(t)
			t.Setenv("HOME", t.TempDir())
			t.Setenv("CLAUDE_CONFIG_DIR", "")
			e.env = append(e.env, "HOME="+os.Getenv("HOME"), "CLAUDE_CONFIG_DIR=")
			root, cwd := t.TempDir(), t.TempDir()
			path := tc.transcript(root, cwd)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			e.seedAgent("default", "one", "", tc.kind, cwd, movedConversation)
			e.seedAgent("default", "unused", "", tc.kind, cwd, "7a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d")
			// Only the old profile's [env] says where the agent keeps it.
			conf := e.settings("default").Paths.ConfigFile
			if err := os.WriteFile(conf, []byte(fmt.Sprintf("[env]\n%s = %q\n", tc.variable, root)), 0o600); err != nil {
				t.Fatal(err)
			}
			code, stdout, stderr := e.run("-ctl", "move", "one", "unused", "--to-profile", "work")
			want := "note: session \"one\": profile \"work\" does not find its conversation, which a relaunch there would start without\n"
			if code != 0 || stderr != want || strings.Count(stdout, "\n") != 2 {
				t.Fatalf("move = %d, %q, %q", code, stdout, stderr)
			}
			if got := e.value("work", `SELECT group_concat(id || '=' || conversation_used) FROM (SELECT id, conversation_used FROM sessions ORDER BY id)`); got != "id-one=1,id-unused=0" {
				t.Fatalf("used marks in work = %q", got)
			}
			if tc.kind != "claude" {
				return
			}
			code, _, stderr = e.run("work", "-ctl", "resume", "one")
			if code != ctlExitRefused || !strings.Contains(stderr, "--fresh") {
				t.Fatalf("resume in work = %d, %q, want the refusal of a blank start", code, stderr)
			}
		})
	}
}

// R572: where both profiles find the conversation there is no note, and a
// transcript the old profile looks for marks it used.
func TestCtlMoveOfAConversationBothProfilesFind(t *testing.T) {
	e := newMoveEnv(t)
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	e.env = append(e.env, "HOME="+home, "CLAUDE_CONFIG_DIR=")
	path := filepath.Join(home, ".claude", "projects", agent.ClaudeProjectDir(cwd), movedConversation+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.seedAgent("default", "one", "", "claude", cwd, movedConversation)
	e.expect("one: moved to profile \"work\"\n", "", "-ctl", "move", "one", "--to-profile", "work")
	if got := e.value("work", `SELECT conversation_used FROM sessions WHERE id = 'id-one'`); got != "1" {
		t.Fatalf("conversation_used = %s, want 1", got)
	}
}

// R572: the verb is listed and describes itself.
func TestCtlMoveHelp(t *testing.T) {
	e := newMoveEnv(t)
	code, stdout, _ := e.run("-ctl", "move", "--help")
	for _, want := range []string{"--to-profile <p>", "--group NAME", "--from-group NAME", "--json", "exit 4"} {
		if code != 0 || !strings.Contains(stdout, want) {
			t.Errorf("move --help = %d, missing %q", code, want)
		}
	}
	if _, stdout, _ := e.run("-ctl", "help"); !strings.Contains(stdout, "\n  move ") {
		t.Errorf("-ctl help does not list move: %q", stdout)
	}
}
