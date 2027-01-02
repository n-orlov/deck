package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

// seedProfileSessions writes one idle shell row per name into profile's state
// database, with the id "<profile>-<name>".
func seedProfileSessions(t *testing.T, profile string, names ...string) {
	t.Helper()
	for _, name := range names {
		seedProfileRows(t, profile, seedRow{id: profile + "-" + name, name: name})
	}
}

// privateTmuxSocket keeps a test's tmux calls off the socket deck derives for a
// profile. No server runs on it, so no session has a pane.
func privateTmuxSocket(t *testing.T) {
	t.Helper()
	tmuxTmp := t.TempDir()
	if err := os.Mkdir(filepath.Join(tmuxTmp, fmt.Sprintf("tmux-%d", os.Getuid())), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX_TMPDIR", tmuxTmp)
	t.Setenv("DECK_TMUX_SOCKET", "ctl-address-test")
}

// addressEnv is a default profile and a profile "work" with their sessions. No
// session has a pane, and every call asks a private tmux socket about that. That
// an addressed call uses the addressed profile's own socket is proven in
// features/ctl_address.feature.
func addressEnv(t *testing.T) []string {
	t.Helper()
	privateTmuxSocket(t)
	env := seedCtlSessions(t, []string{"here", "work/shadow"}, nil)
	seedProfileSessions(t, "work", "far", "shadow", "a/b")
	return env
}

// R571: <profile>/<name> and <profile>/#<id> reach another profile's session,
// with the output and exit code of `deck <profile> -ctl <verb> <name>`.
func TestCtlAddressReachesAnotherProfilesSession(t *testing.T) {
	env := addressEnv(t)
	for _, tc := range []struct {
		verb []string
		ref  string
		name string
	}{
		{[]string{"show", "--json"}, "work/far", "far"},
		{[]string{"show"}, "work/#work-far", "far"},
		{[]string{"show"}, "work/a/b", "a/b"},
		{[]string{"wait"}, "work/far", "far"},
		{[]string{"wait", "--json"}, "work/#work-far", "far"},
		{[]string{"read"}, "work/far", "far"},
		{[]string{"send", "-m", "hi"}, "work/far", "far"},
	} {
		code, stdout, stderr := runWithEnv(t, env, append([]string{"-ctl", tc.verb[0], tc.ref}, tc.verb[1:]...)...)
		wantCode, wantOut, wantErr := runWithEnv(t, env, append([]string{"work", "-ctl", tc.verb[0], tc.name}, tc.verb[1:]...)...)
		if code != wantCode || stdout != wantOut || stderr != wantErr {
			t.Errorf("%v %q = %d, %q, %q; `deck work` gives %d, %q, %q", tc.verb, tc.ref, code, stdout, stderr, wantCode, wantOut, wantErr)
		}
		if wantCode == ctlExitNotFound {
			t.Errorf("%v %q: `deck work` found no session (%q)", tc.verb, tc.name, wantErr)
		}
	}
}

// R571: the call's own profile may be named in the address.
func TestCtlAddressMayNameTheCallsOwnProfile(t *testing.T) {
	env := addressEnv(t)
	for _, args := range [][]string{
		{"-ctl", "show", "default/here"},
		{"work", "-ctl", "show", "work/far"},
		{"work", "-ctl", "show", "default/here"},
	} {
		if code, _, stderr := runWithEnv(t, env, args...); code != 0 {
			t.Errorf("deck %q: exit %d, stderr %q", args, code, stderr)
		}
	}
}

// seedRow is one session seeded into a profile. An empty nameSource is "user".
type seedRow struct{ id, name, agent, conversation, nameSource string }

// seedProfileRows writes idle rows into profile's state database, creating it.
func seedProfileRows(t *testing.T, profile string, rows ...seedRow) {
	t.Helper()
	db := openProfileStore(t, profile)
	defer func() { _ = db.Close() }()
	at := time.Unix(1000, 0).UnixMilli()
	for _, row := range rows {
		if row.agent == "" {
			row.agent = "shell"
		}
		if row.nameSource == "" {
			row.nameSource = "user"
		}
		if _, err := db.CreateSession(context.Background(), store.CreateSessionInput{
			ID: row.id, Name: row.name, CWD: "/" + profile, Agent: row.agent, CapturedPath: "/bin/sh", ConversationID: row.conversation,
			Status: "idle", StatusSource: "hook", StatusAt: at, CreatedAt: at, NameSource: row.nameSource, PermissionProfile: "safe",
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func openProfileStore(t *testing.T, profile string) *store.Store {
	t.Helper()
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, profile)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(settings.Paths)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// profileRows is every session row and the number of events of each profile.
func profileRows(t *testing.T, profiles ...string) []string {
	t.Helper()
	var got []string
	for _, profile := range profiles {
		db := openProfileStore(t, profile)
		rows, err := db.DB().Query(`SELECT id || ' ' || name || ' ' || status || ' ' || COALESCE(deleted_at, 0) FROM sessions ORDER BY id`)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var row string
			if err := rows.Scan(&row); err != nil {
				t.Fatal(err)
			}
			got = append(got, profile+": "+row)
		}
		var events int
		eventsErr := db.DB().QueryRow(`SELECT COUNT(*) FROM events`).Scan(&events)
		if err := errors.Join(rows.Err(), rows.Close(), eventsErr, db.Close()); err != nil {
			t.Fatal(err)
		}
		got = append(got, fmt.Sprintf("%s: %d events", profile, events))
	}
	return got
}

// requireNoOpenStore fails when this process still holds a state database
// open. Without /proc there is nothing to look at.
func requireNoOpenStore(t *testing.T) {
	t.Helper()
	fds, err := filepath.Glob("/proc/self/fd/*")
	if err != nil {
		t.Fatal(err)
	}
	for _, fd := range fds {
		if target, err := os.Readlink(fd); err == nil && strings.Contains(filepath.Base(target), "state.db") {
			t.Errorf("a state database is still open: %s", target)
		}
	}
}

// ctlAddressVerbs is a call of each verb that takes an address, by what
// follows <session>.
var ctlAddressVerbs = [][]string{
	{"show"}, {"read"}, {"wait"}, {"prompt"}, {"send", "ambiguous-marker"}, {"answer", "Yes"},
	{"stop"}, {"resume"}, {"rename", "other"}, {"delete", "--yes"},
}

// A <profile>/<name> that is also the whole name of a local session is refused
// by every verb, with both sessions' ids and nothing done to either.
func TestCtlAddressAndALocalNameAreAmbiguous(t *testing.T) {
	env := addressEnv(t)
	liveCtlPane(t, "work-shadow")
	liveCtlPane(t, "shadow")
	before := profileRows(t, "default", "work")
	for _, verb := range ctlAddressVerbs {
		args := append([]string{"-ctl", verb[0], "work/shadow"}, verb[1:]...)
		code, stdout, stderr := runWithEnv(t, env, args...)
		want := "deck -ctl " + verb[0] + `: session "work/shadow" is ambiguous: a session of this profile has that name, and profile "work" has the session it addresses; use '#id-work/shadow' or 'work/#work-shadow'` + "\n"
		if code != ctlExitRefused || stdout != "" || stderr != want {
			t.Errorf("deck %q: exit %d, stdout %q, stderr %q, want 4 and %q", args, code, stdout, stderr, want)
		}
		requireNoOpenStore(t)
	}
	if after := profileRows(t, "default", "work"); !slices.Equal(after, before) {
		t.Errorf("the refused calls changed the profiles from %q to %q", before, after)
	}
	for _, slug := range []string{"work-shadow", "shadow"} {
		out, err := exec.Command("tmux", "-L", os.Getenv("DECK_TMUX_SOCKET"), "capture-pane", "-p", "-t", "=deck_"+slug+":").CombinedOutput() //nolint:gosec // a test's own private tmux socket
		if err != nil || strings.Contains(string(out), "ambiguous-marker") {
			t.Errorf("pane of %s after the refused calls: %v, %q, want it alive with nothing typed", slug, err, out)
		}
	}
	for ref, want := range map[string]string{"#id-work/shadow": `"name":"work/shadow"`, "work/#work-shadow": `"name":"shadow"`} {
		if code, stdout, stderr := runWithEnv(t, env, "-ctl", "show", ref, "--json"); code != 0 || !strings.Contains(stdout, want) {
			t.Errorf("show %q: exit %d, stdout %q, stderr %q, want %q", ref, code, stdout, stderr, want)
		}
	}
}

// Which session a reference with a / finds, by which profiles hold one.
func TestCtlAddressAndLocalNameResolution(t *testing.T) {
	env := addressEnv(t)
	seedProfileRows(t, "default",
		seedRow{id: "solo", name: "work/solo"},
		seedRow{id: "own", name: "default/here"},
		seedRow{id: "own-id", name: "default/#id-here"},
		seedRow{id: "absent", name: "nosuch/far"},
		seedRow{id: "absent-id", name: "nosuch/#work-far"},
		seedRow{id: "invalid", name: "WORK/#work-far"},
		seedRow{id: "unmatched", name: "work/#missing"},
	)
	for _, tc := range []struct {
		label, ref, id string
		code           int
		stderr         string
	}{
		{"only local", "work/solo", "solo", 0, ""},
		{"only addressed", "work/far", "work-far", 0, ""},
		{"own profile, one session", "default/work/solo", "solo", 0, ""},
		{"own profile, two sessions", "default/here", "", ctlExitRefused, "use '#own' or 'default/#id-here'"},
		{"own profile by id", "default/#id-here", "id-here", 0, ""},
		{"missing profile", "nosuch/far", "absent", 0, ""},
		{"missing profile by id", "nosuch/#work-far", "absent-id", 0, ""},
		{"no profile name", "WORK/#work-far", "invalid", 0, ""},
		{"an id that finds nothing", "work/#missing", "", ctlExitNotFound, `no session "work/#missing"`},
		{"that session by its own id", "#unmatched", "unmatched", 0, ""},
	} {
		t.Run(tc.label, func(t *testing.T) {
			before := deckFiles(t, env)
			code, stdout, stderr := runWithEnv(t, env, "-ctl", "show", tc.ref, "--json")
			if code != tc.code || !strings.Contains(stderr, tc.stderr) || (code == 0) != (stderr == "") {
				t.Fatalf("show %q: exit %d, stderr %q, want %d and %q", tc.ref, code, stderr, tc.code, tc.stderr)
			}
			if tc.id != "" && !strings.Contains(stdout, `"id":"`+tc.id+`"`) || tc.id == "" && stdout != "" {
				t.Errorf("show %q printed %q, want session %q", tc.ref, stdout, tc.id)
			}
			if after := deckFiles(t, env); !slices.Equal(after, before) {
				t.Errorf("show %q changed the files from %q to %q", tc.ref, before, after)
			}
			requireNoOpenStore(t)
		})
	}
}

// An agent that titles its session <profile>/#<id> does not get the calls made
// to that address: they reach the addressed session.
func TestCtlAddressByIDIgnoresAnAgentsTitle(t *testing.T) {
	env := addressEnv(t)
	seedProfileRows(t, "default", seedRow{id: "hostile", name: "quiet-otter", agent: "claude", conversation: "conv-hostile", nameSource: "derived"})
	var hookOut, hookErr strings.Builder
	payload := `{"hook_event_name":"Stop","session_id":"conv-hostile","session_title":"work/#work-far"}`
	if code := run([]string{"deck", "_hook"}, strings.NewReader(payload), &hookOut, &hookErr); code != 0 {
		t.Fatalf("_hook: exit %d, stderr %q", code, hookErr.String())
	}
	if code, stdout, stderr := runWithEnv(t, env, "-ctl", "show", "#hostile", "--json"); code != 0 || !strings.Contains(stdout, `"name":"work/#work-far"`) {
		t.Fatalf("show #hostile: exit %d, stdout %q, stderr %q, want the title as the name", code, stdout, stderr)
	}
	before := profileRows(t, "default")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"show", "work/#work-far", "--json"}, `"name":"far"`},
		{[]string{"wait", "work/#work-far"}, "far: "},
		{[]string{"stop", "work/#work-far"}, "far: stopped\n"},
		{[]string{"delete", "work/#work-far", "--yes"}, "far: deleted\n"},
	} {
		code, stdout, stderr := runWithEnv(t, env, append([]string{"-ctl"}, tc.args...)...)
		if code != 0 || !strings.Contains(stdout, tc.want) {
			t.Errorf("deck -ctl %q: exit %d, stdout %q, stderr %q, want %q", tc.args, code, stdout, stderr, tc.want)
		}
	}
	if code, stdout, _ := runWithEnv(t, env, "-ctl", "show", "work/#work-far"); code != ctlExitNotFound || stdout != "" {
		t.Errorf("show after the delete: exit %d, stdout %q, want 3", code, stdout)
	}
	if after := profileRows(t, "default"); !slices.Equal(after, before) {
		t.Errorf("the addressed calls changed the caller's profile from %q to %q", before, after)
	}
}

// R571: an address that finds nothing is exit 3 with one line, and a profile
// that does not exist is named and not created.
func TestCtlAddressThatFindsNothingIsExit3(t *testing.T) {
	env := addressEnv(t)
	for _, tc := range []struct {
		ref  string
		want string
	}{
		{"nosuch/far", `no profile "nosuch"`},
		{"work/missing", `"work/missing"`},
		{"work/#work-missing", `"work/#work-missing"`},
		{"work/", `"work/"`},
		{"WORK/far", `"WORK/far"`},
		{"/far", `"/far"`},
		{"x y/far", `"x y/far"`},
		{"here/far/more", `no profile "here"`},
	} {
		for _, verb := range [][]string{{"show"}, {"read"}, {"wait"}, {"send", "-m", "hi"}} {
			args := append([]string{"-ctl", verb[0], tc.ref}, verb[1:]...)
			code, stdout, stderr := runWithEnv(t, env, args...)
			if code != ctlExitNotFound || stdout != "" {
				t.Errorf("deck %q: exit %d, stdout %q (stderr %q), want 3 and nothing", args, code, stdout, stderr)
			}
			if strings.Count(stderr, "\n") != 1 || !strings.HasPrefix(stderr, "deck -ctl "+verb[0]+": no session ") || !strings.Contains(stderr, tc.want) {
				t.Errorf("deck %q: stderr %q, want one line containing %s", args, stderr, tc.want)
			}
		}
	}
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, "nosuch")
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{settings.Paths.DataDir, settings.Paths.LogDir, filepath.Dir(settings.Paths.ConfigFile)} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("%s: %v, want no such directory", dir, err)
		}
	}
	if code, _, stderr := runWithEnv(t, env, "nosuch", "-ctl", "show", "far"); code != ctlExitFailure || !strings.Contains(stderr, `no profile "nosuch"`) {
		t.Errorf("deck nosuch -ctl show: exit %d, stderr %q, want 1", code, stderr)
	}
}

// deckFiles lists every file and directory under the directories env names.
func deckFiles(t *testing.T, env []string) []string {
	t.Helper()
	var files []string
	for _, kv := range env {
		_, root, _ := strings.Cut(kv, "=")
		if !filepath.IsAbs(root) {
			continue
		}
		err := filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			files = append(files, path)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return files
}

// R571: a lookup that finds nothing creates nothing, also in a profile that
// exists and has no state database yet, addressed or the call's own.
func TestCtlAddressThatFindsNothingCreatesNothing(t *testing.T) {
	env := addressEnv(t)
	if code, _, stderr := runWithEnv(t, env, "--create-profile", "empty"); code != 0 {
		t.Fatalf("--create-profile: exit %d, %q", code, stderr)
	}
	before := deckFiles(t, env)
	for _, lead := range [][]string{{"-ctl"}, {"empty", "-ctl"}} {
		for _, verb := range [][]string{{"show"}, {"read"}, {"wait"}, {"send", "-m", "hi"}} {
			for _, ref := range []string{"empty/missing", "empty/#missing", "nosuch/missing", "work/missing", "missing"} {
				args := append(append(append([]string{}, lead...), verb[0], ref), verb[1:]...)
				code, stdout, stderr := runWithEnv(t, env, args...)
				if code != ctlExitNotFound || stdout != "" || strings.Count(stderr, "\n") != 1 {
					t.Errorf("deck %q: exit %d, stdout %q, stderr %q, want 3, nothing and one line", args, code, stdout, stderr)
				}
				if after := deckFiles(t, env); !slices.Equal(after, before) {
					t.Fatalf("deck %q changed the files from %q to %q", args, before, after)
				}
			}
		}
	}
}

// An addressed profile that cannot be read is a failure, not "no session", and
// not the local session of that name either.
func TestCtlAddressReportsAnUnreadableProfile(t *testing.T) {
	for _, tc := range []struct {
		label, want string
		file        func(config.Settings) string
	}{
		{"configuration", "configuration:", func(s config.Settings) string { return s.Paths.ConfigFile }},
		{"database", "state database:", func(s config.Settings) string { return s.Paths.StateDB }},
	} {
		t.Run(tc.label, func(t *testing.T) {
			env := addressEnv(t)
			settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, "work")
			if err != nil {
				t.Fatal(err)
			}
			writeProfileFixture(t, tc.file(settings), strings.Repeat("no equals sign\n", 100))
			for _, suffix := range []string{"-wal", "-shm"} { // what sqlite could recover the rows from
				if err := os.Remove(settings.Paths.StateDB + suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
					t.Fatal(err)
				}
			}
			for _, ref := range []string{"work/far", "work/shadow", "work/#work-far"} {
				code, stdout, stderr := runWithEnv(t, env, "-ctl", "show", ref)
				if code != ctlExitFailure || stdout != "" || !strings.Contains(stderr, tc.want) {
					t.Errorf("show %q: exit %d, stdout %q, stderr %q, want 1 and %q", ref, code, stdout, stderr, tc.want)
				}
				requireNoOpenStore(t)
			}
		})
	}
}

// addressedState is what a call left behind: the row of the session it was
// about, and how much each profile's events and audit log grew.
type addressedState struct {
	name, status string
	deleted      bool
	events       map[string]int // by "<profile> <kind>"
	audit        map[string]int // audit lines by "<profile> <kind>"
}

func readAddressedState(t *testing.T, kind string) addressedState {
	t.Helper()
	got := addressedState{events: map[string]int{}, audit: map[string]int{}}
	for _, profile := range []string{"default", "work"} {
		settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, profile)
		if err != nil {
			t.Fatal(err)
		}
		db, err := store.Open(settings.Paths)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := db.DB().Query(`SELECT kind FROM events`)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var k string
			if err := rows.Scan(&k); err != nil {
				t.Fatal(err)
			}
			got.events[profile+" "+k]++
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			t.Fatal(err)
		}
		if profile == "work" {
			row, err := db.GetSession(context.Background(), "work-far")
			if err != nil {
				t.Fatal(err)
			}
			got.name, got.status, got.deleted = row.Name, row.Status, row.DeletedAt != 0
		}
		_ = db.Close()
		log, err := os.ReadFile(filepath.Join(settings.Paths.LogDir, "deck.jsonl"))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		got.audit[profile+" "+kind] = strings.Count(string(log), `"event":"`+kind+`"`)
	}
	return got
}

// R571: prompt, answer, resume, stop, rename and delete by address do what
// `deck work -ctl <verb> <name>` does: the same output, exit code and row, with
// the event and audit line in that profile only. Calls on a live pane are
// proven in features/ctl_address.feature.
func TestCtlAddressedVerbDoesWhatTheDirectCallDoes(t *testing.T) {
	for _, tc := range []struct {
		label  string
		verb   string
		ref    string
		rest   []string
		code   int
		record bool // the call writes ctl.<verb>
	}{
		{"prompt", "prompt", "work/far", nil, ctlExitRefused, false},
		{"answer", "answer", "work/far", []string{"Yes"}, ctlExitRefused, false},
		{"resume", "resume", "work/far", nil, ctlExitRefused, false},
		{"stop", "stop", "work/far", nil, 0, true},
		{"stop by id", "stop", "work/#work-far", []string{"--json"}, 0, true},
		{"rename", "rename", "work/far", []string{"other"}, 0, true},
		{"rename json", "rename", "work/#work-far", []string{"other", "--json"}, 0, true},
		{"delete unconfirmed", "delete", "work/far", nil, ctlExitUsage, false},
		{"delete", "delete", "work/far", []string{"--yes"}, 0, true},
		{"delete json", "delete", "work/#work-far", []string{"--yes", "--json"}, 0, true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			kind := "ctl." + tc.verb
			call := func(lead []string, ref string) (int, string, string, addressedState, addressedState) {
				env := addressEnv(t)
				before := readAddressedState(t, kind)
				args := append(append(append([]string{}, lead...), "-ctl", tc.verb, ref), tc.rest...)
				code, stdout, stderr := runWithEnv(t, env, args...)
				return code, stdout, stderr, before, readAddressedState(t, kind)
			}
			direct := "far"
			if strings.HasPrefix(tc.ref, "work/#") {
				direct = "#work-far"
			}
			code, stdout, stderr, before, after := call(nil, tc.ref)
			wantCode, wantOut, wantErr, _, want := call([]string{"work"}, direct)
			if wantCode != tc.code {
				t.Fatalf("`deck work`: exit %d (%q), want %d", wantCode, wantErr, tc.code)
			}
			if code != wantCode || stdout != wantOut || stderr != wantErr {
				t.Errorf("%q = %d, %q, %q; `deck work` gives %d, %q, %q", tc.ref, code, stdout, stderr, wantCode, wantOut, wantErr)
			}
			if after.name != want.name || after.status != want.status || after.deleted != want.deleted {
				t.Errorf("row %q %q deleted=%t, `deck work` leaves %q %q deleted=%t", after.name, after.status, after.deleted, want.name, want.status, want.deleted)
			}
			for key, n := range after.events {
				if strings.HasPrefix(key, "default ") && n != before.events[key] {
					t.Errorf("the caller's state.db gained %q events: %d, was %d", key, n, before.events[key])
				}
			}
			recorded := 0
			if tc.record {
				recorded = 1
			}
			for _, got := range []int{after.events["work "+kind] - before.events["work "+kind], after.audit["work "+kind] - before.audit["work "+kind]} {
				if got != recorded {
					t.Errorf("work gained %d %s event or audit lines, want %d", got, kind, recorded)
				}
			}
			if after.audit["default "+kind] != 0 {
				t.Errorf("the caller's audit log holds %d %s lines", after.audit["default "+kind], kind)
			}
		})
	}
}

// R571: rename's new name is a name and never an address.
func TestCtlRenameTakesTheNewNameLiterally(t *testing.T) {
	for _, name := range []string{"default/moved", "work/moved", "default/#id"} {
		env := addressEnv(t)
		code, stdout, stderr := runWithEnv(t, env, "-ctl", "rename", "work/far", name)
		if code != 0 || stdout != "far: renamed to "+name+"\n" {
			t.Fatalf("rename to %q: exit %d, stdout %q, stderr %q", name, code, stdout, stderr)
		}
		if got := readAddressedState(t, "ctl.rename"); got.name != name || got.deleted {
			t.Errorf("rename to %q left the row of work named %q, deleted=%t", name, got.name, got.deleted)
		}
		if code, _, _ := runWithEnv(t, env, "-ctl", "show", name); name != "work/moved" && code != ctlExitNotFound {
			t.Errorf("the caller's profile holds %q: exit %d", name, code)
		}
	}
}

// R571: group move takes sessions of its own profile only.
func TestCtlGroupMoveRefusesAnotherProfilesSession(t *testing.T) {
	env := addressEnv(t)
	dump := func() (rows []string) {
		for _, profile := range []string{"default", "work"} {
			settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, profile)
			if err != nil {
				t.Fatal(err)
			}
			db, err := store.Open(settings.Paths)
			if err != nil {
				t.Fatal(err)
			}
			groups, groupsErr := db.ListGroups(context.Background())
			sessions, sessionsErr := db.ListSessionsIncludingArchived(context.Background())
			var events int
			eventsErr := db.DB().QueryRow(`SELECT COUNT(*) FROM events`).Scan(&events)
			if err := errors.Join(groupsErr, sessionsErr, eventsErr, db.Close()); err != nil {
				t.Fatal(err)
			}
			rows = append(rows, fmt.Sprintf("%s: %d events, groups %v", profile, events, groups))
			for _, s := range sessions {
				rows = append(rows, fmt.Sprintf("%s %s group=%v", profile, s.Name, s.GroupID != nil))
			}
		}
		return rows
	}
	before := dump()
	for _, refs := range [][]string{{"work/far"}, {"work/#work-far"}, {"here", "work/far"}} {
		args := append(append([]string{"-ctl", "group", "move"}, refs...), "team")
		code, stdout, stderr := runWithEnv(t, env, args...)
		if code != ctlExitNotFound || stdout != "" {
			t.Errorf("deck %q: exit %d, stdout %q, stderr %q, want 3", args, code, stdout, stderr)
		}
		if after := dump(); !slices.Equal(after, before) {
			t.Errorf("deck %q changed a profile from %q to %q", args, before, after)
		}
	}
}

// R571: the usage of each of the ten verbs names the address form, and no
// other verb's usage does.
func TestCtlHelpNamesTheAddressForm(t *testing.T) {
	env := addressEnv(t)
	addressed := []string{"show", "read", "wait", "send", "prompt", "answer", "resume", "stop", "rename", "delete"}
	for verb := range ctlVerbs {
		code, stdout, _ := runWithEnv(t, env, "-ctl", verb, "--help")
		named := strings.Contains(stdout, "<profile>/<name>") && strings.Contains(stdout, "<profile>/#<id>") && strings.Contains(stdout, "ambiguous: exit 4")
		if want := slices.Contains(addressed, verb); code != 0 || named != want {
			t.Errorf("%s --help: exit %d, names the address form: %t, want %t", verb, code, named, want)
		}
	}
}
