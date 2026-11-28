package main

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

func TestCtlReadReasonNamesWhyNothingWasRead(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{agent.ErrNoTranscript, "no transcript"},
		{fmt.Errorf("wrapped: %w", agent.ErrNoAssistantMessage), "no assistant message yet"},
		{errors.New("something else"), "something else"},
	} {
		if got := ctlReadReason(tc.err); !strings.Contains(got, tc.want) {
			t.Errorf("ctlReadReason(%v) = %q, want it to contain %q", tc.err, got, tc.want)
		}
	}
}

// --print needs --wait, and only a turn that ended idle has a reply to read.
func TestCtlNewPrintNeedsWaitAndAnIdleTurn(t *testing.T) {
	if _, err := parseCtlNewArgs([]string{"--print", "hi"}); err == nil || !strings.Contains(err.Error(), "--print needs --wait") {
		t.Fatalf("--print alone: error = %v", err)
	}
	args, err := parseCtlNewArgs([]string{"--wait", "--print", "hi"})
	if err != nil || !args.print || !args.wait {
		t.Fatalf("--wait --print = %+v, %v", args, err)
	}
	for _, outcome := range []string{"waiting", "stopped", "error", ""} {
		turn := readCtlReply(config.Settings{}, args, store.Session{}, outcome)
		if turn.replied || turn.readErr != nil {
			t.Errorf("outcome %q: read a reply (%+v), want none read", outcome, turn)
		}
	}
	if turn := readCtlReply(config.Settings{}, ctlNewArgs{}, store.Session{}, "idle"); turn.replied || turn.readErr != nil {
		t.Errorf("no --print: read a reply (%+v)", turn)
	}
}

func TestPrintCtlNewPrintsTheReplyAfterTheName(t *testing.T) {
	var out bytes.Buffer
	inv := ctlInvocation{verb: "new", stdout: &out, stderr: &bytes.Buffer{}}
	turn := ctlTurn{row: store.Session{Name: "n"}, outcome: "idle", reply: "the reply", replied: true}
	if code := printCtlNew(inv, ctlNewArgs{}, turn); code != 0 || out.String() != "n\nthe reply\n" {
		t.Fatalf("printCtlNew = %d, %q", code, out.String())
	}
	out.Reset()
	if code := printCtlNew(inv, ctlNewArgs{asJSON: true}, turn); code != 0 || !strings.Contains(out.String(), `"reply":"the reply"`) {
		t.Fatalf("printCtlNew --json = %d, %q", code, out.String())
	}
	out.Reset()
	if code := printCtlNew(inv, ctlNewArgs{asJSON: true}, ctlTurn{row: store.Session{Name: "n"}}); code != 0 || strings.Contains(out.String(), "reply") {
		t.Fatalf("printCtlNew --json without a reply = %d, %q", code, out.String())
	}
}

// A reply that cannot be read is exit 1 after the name, with the reason.
func TestFinishCtlNewReportsAnUnreadableReply(t *testing.T) {
	var out, errOut bytes.Buffer
	inv := ctlInvocation{verb: "new", stdout: &out, stderr: &errOut}
	turn := ctlTurn{row: store.Session{Name: "n"}, outcome: "idle", readErr: agent.ErrNoAssistantMessage}
	if code := finishCtlNew(inv, config.Settings{}, ctlNewArgs{wait: true, print: true}, turn); code != ctlExitFailure {
		t.Fatalf("exit %d, want 1", code)
	}
	if out.String() != "n\n" || !strings.Contains(errOut.String(), "no assistant message yet") {
		t.Fatalf("stdout %q, stderr %q", out.String(), errOut.String())
	}
}

func TestPrintCtlReadTextAndJSON(t *testing.T) {
	var out bytes.Buffer
	inv := ctlInvocation{verb: "read", stdout: &out, stderr: &bytes.Buffer{}}
	session := store.Session{Name: "asked"}
	if code := printCtlRead(inv, session, "line one\nline two", false); code != 0 || out.String() != "line one\nline two\n" {
		t.Fatalf("text: %d, %q", code, out.String())
	}
	out.Reset()
	if code := printCtlRead(inv, session, "a \"quoted\" reply", true); code != 0 || out.String() != `{"session":"asked","source":"transcript","text":"a \"quoted\" reply"}`+"\n" {
		t.Fatalf("json: %d, %q", code, out.String())
	}
}
