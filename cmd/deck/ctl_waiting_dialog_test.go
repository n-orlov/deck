package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/store"
)

// R514: `new --help`, `wait --help` and the exit 6 line of `new --wait` and
// `wait` say that deck does not answer the dialog and that the session must be
// opened to answer it.
func TestCtlExit6SaysDeckDoesNotAnswerTheDialog(t *testing.T) {
	const what, where = "deck does not answer the dialog", "open the session to answer it"
	says := func(label, text string) {
		t.Helper()
		flat := strings.Join(strings.Fields(text), " ")
		if !strings.Contains(flat, what) || !strings.Contains(flat, where) {
			t.Errorf("%s = %q, want %q and %q", label, text, what, where)
		}
	}
	env, _ := seedCtlWaitSession(t, "asking", "claude", "waiting")
	for _, verb := range []string{"new", "wait"} {
		code, stdout, stderr := runWithEnv(t, env, "-ctl", verb, "--help")
		if code != 0 {
			t.Fatalf("-ctl %s --help: exit=%d stderr=%q", verb, code, stderr)
		}
		says("-ctl "+verb+" --help", stdout)
	}
	code, _, stderr := runWithEnv(t, env, "-ctl", "wait", "asking")
	if code != ctlExitWaiting {
		t.Fatalf("wait: exit=%d stderr=%q, want 6", code, stderr)
	}
	says("the exit 6 line of wait", stderr)

	var errOut bytes.Buffer
	inv := ctlInvocation{verb: "new", stderr: &errOut}
	turn := ctlTurn{row: store.Session{Name: "asking", Status: "waiting"}, outcome: "waiting"}
	if code := failCtlNewOutcome(inv, turn); code != ctlExitWaiting || !strings.HasPrefix(errOut.String(), "deck -ctl new: ") {
		t.Fatalf("new: exit=%d stderr=%q, want 6 and `deck -ctl new: ...`", code, errOut.String())
	}
	says("the exit 6 line of new", errOut.String())
}
