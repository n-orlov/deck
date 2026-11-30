package main

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
)

// ctlResumeFailure maps every outcome of the resume service to the exit code
// the verb returns: a state refusal is 4, a failure 1, a started or adopted pane 0.
func TestCtlResumeFailureCodes(t *testing.T) {
	boom := errors.New("boom")
	for _, tc := range []struct {
		name    string
		outcome service.ResumeOutcome
		err     error
		status  string
		code    int
	}{
		{"started", service.ResumeStarted, nil, "starting", 0},
		{"already running", service.ResumeAlreadyRunning, nil, "running", 0},
		{"not leasable", service.ResumeNotLeasable, nil, "running", 4},
		{"archived", service.ResumeNotLeasable, boom, "stopped", 4},
		{"starting elsewhere", service.ResumeStartingElsewhere, nil, "starting", 4},
		{"launch failed", service.ResumeStarted, boom, "error", 1},
		{"lookup failed", service.ResumeStartingElsewhere, boom, "", 1},
	} {
		if code, cause := ctlResumeFailure(tc.outcome, tc.err, store.Session{Status: tc.status}); code != tc.code || (code != 0) != (cause != "") {
			t.Errorf("%s: code=%d cause=%q, want code %d and a cause exactly when it is not 0", tc.name, code, cause, tc.code)
		}
	}
}

func TestCtlLifecycleArgKinds(t *testing.T) {
	for _, tc := range []struct {
		arg               string
		options, takesYes bool
		want              string
	}{
		{"--", true, false, "end"}, {"--json", true, false, "json"}, {"--yes", true, true, "yes"},
		{"--yes", true, false, "unknown"}, {"-x", true, true, "unknown"}, {"-", true, true, "operand"},
		{"name", true, true, "operand"}, {"--json", false, true, "operand"}, {"--", false, true, "operand"},
	} {
		if got := ctlLifecycleArgKind(tc.arg, tc.options, tc.takesYes); got != tc.want {
			t.Errorf("ctlLifecycleArgKind(%q, options=%v, takesYes=%v) = %q, want %q", tc.arg, tc.options, tc.takesYes, got, tc.want)
		}
	}
}

func TestCtlLifecycleFinishAndDeleteNote(t *testing.T) {
	seedCtlSessions(t, []string{"one"}, nil)
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, "default")
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(settings.Paths)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var stdout, stderr strings.Builder
	l := ctlLifecycle{db: db, inv: ctlInvocation{verb: "delete", stdout: &stdout, stderr: &stderr}, session: store.Session{ID: "id-one", Name: "one"}}
	if code := l.finish(ctlLifecycleView{Session: "one", ID: "i", Status: "stopped", Action: "deleted"}, "one: deleted"); code != 0 || stdout.String() != "one: deleted\n" {
		t.Errorf("line output: code=%d stdout=%q", code, stdout.String())
	}
	if view := l.deleteView("hook failed"); view.Note != "" || !strings.Contains(stderr.String(), "hook failed") {
		t.Errorf("a plain delete reports the note on stderr only: view=%+v stderr=%q", view, stderr.String())
	}
	stdout.Reset()
	l.asJSON = true
	if code := l.finish(l.deleteView("hook failed"), "unused"); code != 0 || !strings.HasPrefix(stdout.String(), `{"session":"one"`) || !strings.Contains(stdout.String(), `"note":"hook failed"`) {
		t.Errorf("json output: code=%d stdout=%q", code, stdout.String())
	}
}

// R459 (#141): a user-given name starting with `#` is exit 2 for rename and for
// new --name, and nothing changes; a script-style round trip (list --json, take
// a name, delete --yes NAME) deletes only the session that name belongs to,
// even when another session's id equals that name.
func TestCtlRefusesALeadingHashNameAndRoundTripDeletesOnlyTheNamedSession(t *testing.T) {
	env := seedCtlSessions(t, []string{"x", "7", "keep"}, nil)
	// A private tmux server directory and socket: delete kills the row's pane.
	tmuxTmp, err := os.MkdirTemp("", "dkh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmuxTmp) })
	socket := "ctlhash" + strings.NewReplacer("/", "", "_", "").Replace(strings.ToLower(t.Name()))[:12]
	env = append(env, "DECK_TMUX_SOCKET="+socket, "TMUX_TMPDIR="+tmuxTmp)
	// Every new case names a valid agent, so the only thing wrong with it is
	// the leading `#`: the exit 2 must come from the name rule, not from a
	// missing agent or any other usage error.
	for _, args := range [][]string{{"rename", "x", "#7"}, {"rename", "x", " ##7"}, {"new", "--agent", "shell", "--name", "#7"}, {"new", "--agent=shell", "--name=#7"}, {"new", "--agent", "shell", "--name", " #7"}} {
		code, stdout, stderr := runWithEnv(t, env, append([]string{"-ctl"}, args...)...)
		want := "deck -ctl " + args[0] + ": " + errNameStartsWithHash.Error()
		if code != 2 || stdout != "" || strings.TrimSpace(stderr) != want {
			t.Errorf("deck -ctl %q: exit=%d stdout=%q stderr=%q, want 2 and %q", args, code, stdout, stderr, want)
		}
	}
	// newCreateInput, where the guard lives, refuses every leading-`#` form
	// and keeps a `#` that is not leading.
	for _, name := range []string{"#7", " #7", "##"} {
		if _, err := newCreateInput(newCreateArgs{agent: "shell", name: name, cwd: "/w"}, "shell", os.Getwd); !errors.Is(err, errNameStartsWithHash) {
			t.Errorf("newCreateInput(name=%q): err=%v, want errNameStartsWithHash", name, err)
		}
	}
	if in, err := newCreateInput(newCreateArgs{agent: "shell", name: "a#7", cwd: "/w"}, "shell", os.Getwd); err != nil || in.Name != "a#7" || in.NameSource != "user" {
		t.Errorf("newCreateInput(name=a#7): %+v %v, want the name kept as given", in, err)
	}
	code, stdout, _ := runWithEnv(t, env, "-ctl", "list", "--json")
	var rows []struct{ Name, ID string }
	if err := json.Unmarshal([]byte(stdout), &rows); err != nil || code != 0 {
		t.Fatalf("list --json: %d %v %q", code, err, stdout)
	}
	if len(rows) != 3 {
		t.Fatalf("a refused rename or new changed the session list: %q", stdout)
	}
	for _, row := range rows {
		if row.Name == "7" {
			if code, _, stderr := runWithEnv(t, env, "-ctl", "delete", "--yes", row.Name); code != 0 {
				t.Fatalf("delete --yes 7: exit %d %q", code, stderr)
			}
		}
	}
	_, stdout, _ = runWithEnv(t, env, "-ctl", "list", "--json")
	if strings.Contains(stdout, `"name":"7"`) || !strings.Contains(stdout, `"name":"x"`) || !strings.Contains(stdout, `"name":"keep"`) {
		t.Fatalf("the round trip deleted more or less than the session it named: %q", stdout)
	}
}
