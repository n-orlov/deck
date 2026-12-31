package main

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
)

// R437: the command line `send` reads, in every spelling of its message
// sources and options.
func TestParseCtlSendArgs(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want ctlSendArgs
		err  string
	}{
		{name: "argument", args: []string{"calm", "hi"}, want: ctlSendArgs{ref: "calm", message: "hi", sources: 1}},
		{name: "-m", args: []string{"calm", "-m", "hi"}, want: ctlSendArgs{ref: "calm", message: "hi", sources: 1}},
		{name: "-m=", args: []string{"-m=hi", "calm"}, want: ctlSendArgs{ref: "calm", message: "hi", sources: 1}},
		{name: "stdin", args: []string{"calm", "-"}, want: ctlSendArgs{ref: "calm", stdin: true, sources: 1}},
		{name: "-m - is not stdin", args: []string{"calm", "-m", "-"}, err: "use the positional - for stdin"},
		{name: "no source", args: []string{"calm"}, want: ctlSendArgs{ref: "calm"}},
		{name: "dash message after --", args: []string{"calm", "--", "-x"}, want: ctlSendArgs{ref: "calm", message: "-x", sources: 1}},
		{name: "options", args: []string{"calm", "--wait", "--resume", "--json", "--timeout=2s", "hi"},
			want: ctlSendArgs{ref: "calm", message: "hi", sources: 1, wait: true, resume: true, asJSON: true, timeout: 2 * time.Second}},
		{name: "two sources", args: []string{"calm", "-m", "a", "b"}, err: "one source"},
		{name: "argument and stdin", args: []string{"calm", "hi", "-"}, err: "one source"},
		{name: "no session", args: nil, err: "send takes a session"},
		{name: "three arguments", args: []string{"a", "b", "c"}, err: "send takes a session"},
		{name: "unknown option", args: []string{"calm", "--bogus"}, err: "unknown option"},
		{name: "-m without value", args: []string{"calm", "-m"}, err: "needs a value"},
		{name: "bad timeout", args: []string{"calm", "--timeout", "soon"}, err: "positive duration"},
	} {
		got, err := parseCtlSendArgs(tc.args)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%s: err = %v, want one containing %q", tc.name, err, tc.err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%s: got %+v, %v, want %+v", tc.name, got, err, tc.want)
		}
	}
}

// R437: the state rules, row by row.
func TestPlanCtlSend(t *testing.T) {
	for _, tc := range []struct {
		agent, status string
		wait, resume  bool
		want          ctlSendPlan
		refused       string
	}{
		{agent: "claude", status: "idle", want: ctlSendPlan{}},
		{agent: "claude", status: "error", want: ctlSendPlan{}},
		{agent: "shell", status: "running", want: ctlSendPlan{}},
		{agent: "claude", status: "running", refused: "running"},
		{agent: "claude", status: "starting", refused: "starting"},
		{agent: "shell", status: "starting", refused: "starting"},
		{agent: "claude", status: "running", wait: true, want: ctlSendPlan{wait: true}},
		{agent: "claude", status: "starting", wait: true, want: ctlSendPlan{wait: true}},
		{agent: "claude", status: "running", resume: true, refused: "running"},
		{agent: "claude", status: "waiting", refused: "waiting"},
		{agent: "claude", status: "waiting", wait: true, resume: true, refused: "waiting"},
		{agent: "claude", status: "stopped", refused: "stopped"},
		{agent: "claude", status: "stopped", wait: true, refused: "stopped"},
		{agent: "claude", status: "stopped", resume: true, want: ctlSendPlan{resume: true, wait: true}},
		{agent: "claude", status: "idle", wait: true, resume: true, want: ctlSendPlan{}},
		{agent: "claude", status: "mystery", refused: "mystery"},
	} {
		got := planCtlSend(store.Session{Name: "x", Agent: tc.agent, Status: tc.status}, ctlSendArgs{wait: tc.wait, resume: tc.resume})
		if tc.refused != "" {
			if !strings.Contains(got.refusal, tc.refused) || got.wait || got.resume {
				t.Errorf("%s %s wait=%v resume=%v: plan %+v, want a refusal naming %q", tc.agent, tc.status, tc.wait, tc.resume, got, tc.refused)
			}
			continue
		}
		if got != tc.want {
			t.Errorf("%s %s wait=%v resume=%v: plan %+v, want %+v", tc.agent, tc.status, tc.wait, tc.resume, got, tc.want)
		}
	}
}

// R437: `send` receives a --help or -h that is its -m value, its --timeout
// value or an operand after `--`, as the message: it is typed into the live
// session and no usage is printed.
func TestCtlSendHelpLookalikeMessagesReachTheVerb(t *testing.T) {
	for _, tc := range []struct {
		name  string
		args  []string
		typed string
	}{
		{"m-long", []string{"-m", "--help"}, "--help"},
		{"m-short", []string{"-m", "-h"}, "-h"},
		{"end-of-options-long", []string{"--", "--help"}, "--help"},
		{"end-of-options-short", []string{"--json", "--", "-h"}, "-h"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := ctlNewTypedShellNamed(t, "/bin/sh", "", "--agent", "shell", "--name", "target", "--wait")
			if code != 0 {
				t.Fatalf("creating the target: exit=%d stdout=%q stderr=%q", code, stdout, stderr)
			}
			var out, errb bytes.Buffer
			argv := append([]string{"deck", "-ctl", "send", "target"}, tc.args...)
			code = run(argv, strings.NewReader(""), &out, &errb)
			if code != 0 || errb.Len() != 0 || strings.Contains(out.String(), "usage:") {
				t.Fatalf("send %v: exit=%d stdout=%q stderr=%q, want a normal send (0, no usage)", tc.args, code, out.String(), errb.String())
			}
			waitCtlPaneHas(t, "target", tc.typed+": ")
		})
	}
}

// R437: the same operands are real input to send's parser, and a real help
// option (also after a value option) still prints the usage with exit 0.
func TestCtlSendRealHelpOptionStillPrintsUsage(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"-h"}, {"s", "-m", "x", "--help"}, {"s", "--timeout", "5s", "-h"}} {
		clearDeckProfile(t)
		env := tempDeckEnv(t)
		code, stdout, stderr := runWithEnv(t, env, append([]string{"-ctl", "send"}, args...)...)
		if code != 0 || stderr != "" || !strings.HasPrefix(stdout, "usage: deck [<profile>] -ctl send") {
			t.Errorf("send %v: exit=%d stdout=%.60q stderr=%q, want the usage and 0", args, code, stdout, stderr)
		}
	}
}

// Exit 4 (SPEC §3.4): a message the agent cannot take typed is refused with exit 4 even
// when TypeMessage itself is the one to say so (bare or wrapped); any other
// typing failure (a pane that is gone, no adapter) is exit 1.
func TestTypeMessageExitCode(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{"multi-line without bracketed paste", service.ErrMultilineUntyped, 4},
		{"control character", service.ErrControlCharacter, 4},
		{"unsent rename in the input", service.ErrUnsentRename, 4},
		{"wrapped multi-line", fmt.Errorf("typing: %w", service.ErrMultilineUntyped), 4},
		{"wrapped control character", fmt.Errorf("typing: %w", service.ErrControlCharacter), 4},
		{"pane gone", errors.New("can't find pane: deck-x"), 1},
		{"no adapter", errors.New(`no adapter for agent kind "nosuch"`), 1},
	} {
		if got := typeMessageExitCode(tc.err); got != tc.want {
			t.Errorf("%s: exit %d, want %d", tc.name, got, tc.want)
		}
	}
}
