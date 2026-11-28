package main

import (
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
