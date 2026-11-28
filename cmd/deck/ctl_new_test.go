package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

func TestParseCtlNewArgs(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    ctlNewArgs
		wantErr string
	}{
		{name: "no arguments", args: nil},
		{name: "options and a message", args: []string{"--agent", "claude", "--name=n", "--cwd", "/w", "--permission", "yolo", "do X"},
			want: ctlNewArgs{create: newCreateArgs{agent: "claude", name: "n", cwd: "/w", permission: "yolo"}, message: "do X", sources: 1}},
		{name: "message before options", args: []string{"do X", "--agent", "pi"},
			want: ctlNewArgs{create: newCreateArgs{agent: "pi"}, message: "do X", sources: 1}},
		{name: "a message after -- may start with a dash", args: []string{"--agent", "pi", "--", "-fix it"},
			want: ctlNewArgs{create: newCreateArgs{agent: "pi"}, message: "-fix it", sources: 1}},
		{name: "an option after -- is message text", args: []string{"--", "--agent"}, want: ctlNewArgs{message: "--agent", sources: 1}},
		{name: "unknown option", args: []string{"--bogus"}, wantErr: "unknown option --bogus"},
		{name: "a leading-dash message needs --", args: []string{"-fix it"}, wantErr: "unknown option -fix it"},
		{name: "option without a value", args: []string{"--agent"}, wantErr: "--agent needs a value"},
		{name: "two messages", args: []string{"a", "b"}, wantErr: "one source only"},
		{name: "two messages across --", args: []string{"a", "--", "b"}, wantErr: "one source only"},
		{name: "-m is a source", args: []string{"-m", "text"}, want: ctlNewArgs{message: "text", sources: 1}},
		{name: "-m=text", args: []string{"-m=a b"}, want: ctlNewArgs{message: "a b", sources: 1}},
		{name: "an empty -m is still a source", args: []string{"-m", ""}, want: ctlNewArgs{sources: 1}},
		{name: "-m without a value", args: []string{"-m"}, wantErr: "-m needs a value"},
		{name: "- is the stdin source", args: []string{"-"}, want: ctlNewArgs{stdin: true, sources: 1}},
		{name: "- after -- is message text", args: []string{"--", "-"}, want: ctlNewArgs{message: "-", sources: 1}},
		{name: "-m and an argument", args: []string{"-m", "a", "b"}, wantErr: "one source only"},
		{name: "-m and -", args: []string{"-m", "a", "-"}, wantErr: "one source only"},
		{name: "- and an argument", args: []string{"-", "b"}, wantErr: "one source only"},
		{name: "-m twice", args: []string{"-m", "a", "-m", "b"}, wantErr: "one source only"},
		{name: "switches", args: []string{"--wait", "--attach", "--agent", "shell"}, want: ctlNewArgs{create: newCreateArgs{agent: "shell"}, wait: true, attach: true}},
		{name: "--json", args: []string{"--json", "--wait"}, want: ctlNewArgs{asJSON: true, wait: true}},
		{name: "--attach with --json", args: []string{"--attach", "--json"}, wantErr: "cannot be combined"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseCtlNewArgs(tc.args)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want one containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("parseCtlNewArgs(%q) = %+v, %v; want %+v", tc.args, got, err, tc.want)
			}
		})
	}
}

// resolveCtlMessage settles the message from its one source and enforces the
// 64 KiB limit before anything is created (R434).
func TestResolveCtlMessage(t *testing.T) {
	long := strings.Repeat("x", ctlMessageLimit)
	tests := []struct {
		name     string
		args     ctlNewArgs
		stdin    string
		want     string
		wantCode int
	}{
		{name: "the argument", args: ctlNewArgs{message: "arg", sources: 1}, stdin: "ignored", want: "arg"},
		{name: "-m", args: ctlNewArgs{message: "m", sources: 1}, want: "m"},
		{name: "- reads stdin", args: ctlNewArgs{stdin: true, sources: 1}, stdin: "from stdin", want: "from stdin"},
		{name: "one trailing newline is dropped", args: ctlNewArgs{stdin: true, sources: 1}, stdin: "a\nb\n", want: "a\nb"},
		{name: "a CRLF ending is dropped", args: ctlNewArgs{stdin: true, sources: 1}, stdin: "a\r\n", want: "a"},
		{name: "only the last newline is dropped", args: ctlNewArgs{stdin: true, sources: 1}, stdin: "a\n\n", want: "a\n"},
		{name: "a non-terminal stdin is the source when none is given", stdin: "implicit\n", want: "implicit"},
		{name: "an empty stdin is no message", want: ""},
		{name: "an empty -m is no message", args: ctlNewArgs{sources: 1}, stdin: "ignored", want: ""},
		{name: "exactly 64 KiB is accepted", args: ctlNewArgs{message: long, sources: 1}, want: long},
		{name: "64 KiB and a newline on stdin is accepted", args: ctlNewArgs{stdin: true, sources: 1}, stdin: long + "\n", want: long},
		{name: "over 64 KiB as an argument", args: ctlNewArgs{message: long + "y", sources: 1}, wantCode: ctlExitUsage},
		{name: "over 64 KiB on stdin", args: ctlNewArgs{stdin: true, sources: 1}, stdin: long + "y", wantCode: ctlExitUsage},
		{name: "far over 64 KiB on stdin", args: ctlNewArgs{stdin: true, sources: 1}, stdin: strings.Repeat("x", 4*ctlMessageLimit), wantCode: ctlExitUsage},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stderr bytes.Buffer
			inv := ctlInvocation{verb: "new", stdin: strings.NewReader(tc.stdin), stdout: io.Discard, stderr: &stderr}
			got, code := resolveCtlMessage(inv, tc.args)
			if code != tc.wantCode || got != tc.want {
				t.Fatalf("resolveCtlMessage = %.20q, %d; want %.20q, %d (stderr %q)", got, code, tc.want, tc.wantCode, stderr.String())
			}
			if code != 0 && !strings.HasPrefix(stderr.String(), "deck -ctl new: the message is over the 64 KiB limit") {
				t.Fatalf("stderr = %q", stderr.String())
			}
		})
	}
}

// --attach hands the terminal to the session, so it needs one on stdin and
// stdout, and it is refused before anything is created.
func TestCtlNewAttachNeedsATerminal(t *testing.T) {
	clearDeckProfile(t)
	env := tempDeckEnv(t)
	code, stdout, stderr := runWithEnv(t, env, "-ctl", "new", "--agent", "shell", "--name", "x", "--attach")
	if code != 2 || stdout != "" || !strings.HasPrefix(stderr, "deck -ctl new: --attach needs a terminal") {
		t.Errorf("exit=%d stdout=%q stderr=%q, want 2 and `deck -ctl new: --attach needs a terminal ...`", code, stdout, stderr)
	}
	assertEmptyDirs(t, env)
}

// ctlNewDeadShell runs the real `-ctl new` for a typed shell whose pane exits
// at once ($SHELL is /bin/false), so the session stops before it is ready and
// the message cannot be typed.
func ctlNewDeadShell(t *testing.T, extra ...string) (code int, stdout, stderr string) {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("no tmux to launch a pane")
	}
	clearDeckProfile(t)
	env := tempDeckEnv(t)
	socket := "ctlnewdead" + strings.NewReplacer("/", "", "_", "").Replace(strings.ToLower(t.Name()))
	if len(socket) > 40 {
		socket = socket[len(socket)-40:]
	}
	env = append(env, "DECK_TMUX_SOCKET="+socket, "SHELL=/bin/false")
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() })
	args := append([]string{"-ctl", "new", "--agent", "shell", "--name", "dies-early"}, extra...)
	return runWithEnv(t, env, append(args, "echo never-typed")...)
}

// R434, R431: a typed session that stopped or errored before it was ready is
// exit 7 and never reports the message delivered, with and without --wait.
func TestCtlNewTypedSessionStoppedBeforeReadyIsExit7(t *testing.T) {
	for _, extra := range [][]string{nil, {"--wait"}, {"--json"}, {"--wait", "--json"}} {
		code, stdout, stderr := ctlNewDeadShell(t, extra...)
		if code != 7 {
			t.Errorf("args %v: exit=%d stdout=%q stderr=%q, want 7", extra, code, stdout, stderr)
		}
		if !strings.Contains(stdout, "dies-early") || !strings.Contains(stderr, "dies-early") {
			t.Errorf("args %v: stdout=%q stderr=%q, want the name on stdout and the cause on stderr", extra, stdout, stderr)
		}
	}
}

// R434: --json without --wait carries no outcome even when the readiness wait
// ended stopped; with --wait it does.
func TestCtlNewJSONOutcomeOnlyWithWait(t *testing.T) {
	for _, wait := range []bool{false, true} {
		extra := []string{"--json"}
		if wait {
			extra = append(extra, "--wait")
		}
		_, stdout, _ := ctlNewDeadShell(t, extra...)
		var doc map[string]any
		if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
			t.Fatalf("wait=%v: stdout %q is not one JSON document: %v", wait, stdout, err)
		}
		if _, has := doc["outcome"]; has != wait {
			t.Errorf("wait=%v: document %v: outcome present = %v, want %v", wait, doc, has, wait)
		}
	}
}

// R434, R431: finishCtlNew maps every readiness outcome that ended before the
// message was typed to its exit code, without --wait as with it.
func TestFinishCtlNewReadinessOutcomes(t *testing.T) {
	for _, tc := range []struct {
		outcome string
		wait    bool
		want    int
	}{
		{"stopped", false, 7}, {"stopped", true, 7}, {"error", false, 7}, {"error", true, 7},
		{"waiting", false, 6}, {"waiting", true, 6}, {"timeout", false, 5}, {"timeout", true, 5},
		{"idle", true, 0}, {"", false, 0},
	} {
		var out, errb bytes.Buffer
		inv := ctlInvocation{stdout: &out, stderr: &errb}
		row := store.Session{Name: "n", Status: tc.outcome}
		got := finishCtlNew(inv, config.Settings{}, ctlNewArgs{wait: tc.wait}, ctlTurn{row: row, outcome: tc.outcome})
		if got != tc.want {
			t.Errorf("outcome %q wait=%v: exit %d, want %d (stderr %q)", tc.outcome, tc.wait, got, tc.want, errb.String())
		}
	}
}
