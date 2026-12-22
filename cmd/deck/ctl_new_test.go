package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/testexec"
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
		{name: "group", args: []string{"--group", "Ops", "--agent=pi"}, want: ctlNewArgs{create: newCreateArgs{agent: "pi"}, group: "Ops"}},
		{name: "empty group", args: []string{"--group="}, want: ctlNewArgs{}},
		{name: "group without a value", args: []string{"--group"}, wantErr: "--group needs a value"},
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
		{name: "--timeout with --wait", args: []string{"--wait", "--timeout", "30s"}, want: ctlNewArgs{wait: true, timeout: 30 * time.Second, timeouts: 1}},
		{name: "--timeout=value", args: []string{"--timeout=2m", "--wait", "x"}, want: ctlNewArgs{wait: true, timeout: 2 * time.Minute, timeouts: 1, message: "x", sources: 1}},
		{name: "a message after -- may be --timeout", args: []string{"--", "--timeout"}, want: ctlNewArgs{message: "--timeout", sources: 1}},
		{name: "--timeout needs a value", args: []string{"--wait", "--timeout"}, wantErr: "--timeout needs a duration"},
		{name: "--timeout not a duration", args: []string{"--wait", "--timeout", "soon"}, wantErr: "positive duration"},
		{name: "--timeout without a unit", args: []string{"--wait", "--timeout=5"}, wantErr: "positive duration"},
		{name: "--timeout empty", args: []string{"--wait", "--timeout="}, wantErr: "positive duration"},
		{name: "--timeout zero", args: []string{"--wait", "--timeout=0s"}, wantErr: "positive duration"},
		{name: "--timeout negative", args: []string{"--wait", "--timeout", "-1s"}, wantErr: "positive duration"},
		{name: "--timeout twice", args: []string{"--wait", "--timeout=1s", "--timeout", "2s"}, wantErr: "given twice"},
		{name: "--timeout without --wait", args: []string{"--timeout", "5s"}, wantErr: "--timeout needs --wait"},
		{name: "-m - is not stdin", args: []string{"-m", "-"}, wantErr: "use the positional - for stdin"},
		{name: "-m=- is not stdin", args: []string{"-m=-"}, wantErr: "use the positional - for stdin"},
		{name: "positional - is stdin", args: []string{"-"}, want: ctlNewArgs{stdin: true, sources: 1}},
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

// ctlNewTypedShell runs the real `-ctl new` for a typed shell session. shell is
// the pane's $SHELL: /bin/true exits cleanly at once (the session is stopped
// before it is ready), /bin/false exits non-zero at once (error), and /bin/sh
// stays alive and has the message typed.
// stdin feeds a `-` message source; args carry the message source itself.
func ctlNewTypedShell(t *testing.T, shell, stdin string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	return ctlNewTypedShellNamed(t, shell, stdin, append([]string{"--agent", "shell", "--name", "typed-shell"}, args...)...)
}

// R434, R431: a typed session that stopped (/bin/true) or errored (/bin/false)
// before it was ready is exit 7 with its terminal status named, and never
// reports the message delivered -- with and without --wait, in text and JSON.
func TestCtlNewTypedSessionStoppedBeforeReadyIsExit7(t *testing.T) {
	for _, shell := range []struct{ path, status string }{{"/bin/true", "stopped"}, {"/bin/false", "error"}} {
		for _, mode := range []struct {
			name       string
			wait, json bool
		}{{"plain", false, false}, {"wait", true, false}, {"json", false, true}, {"wait-json", true, true}} {
			t.Run(shell.status+"-"+mode.name, func(t *testing.T) {
				args := []string{}
				if mode.wait {
					args = append(args, "--wait")
				}
				if mode.json {
					args = append(args, "--json")
				}
				code, stdout, stderr := ctlNewTypedShell(t, shell.path, "", append(args, "echo never-typed")...)
				assertCtlNewEndedBeforeReady(t, shell.status, mode.wait, mode.json, code, stdout, stderr)
			})
		}
	}
}

// R434, R431: the same rule holds whichever source carries the message: -m
// and a `-` stdin message are typed only once the session is ready, so a
// session that ended first is exit 7 for them too, with and without --wait.
func TestCtlNewTypedSessionEndedBeforeReadyAnySource(t *testing.T) {
	for _, src := range []struct {
		name, stdin string
		args        []string
	}{{"m-flag", "", []string{"-m", "echo never-typed"}}, {"stdin", "echo never-typed\n", []string{"-"}}} {
		for _, shell := range []struct{ path, status string }{{"/bin/true", "stopped"}, {"/bin/false", "error"}} {
			for _, wait := range []bool{false, true} {
				name := src.name + "-" + shell.status + "-nowait"
				args := append([]string{"--json"}, src.args...)
				if wait {
					name = src.name + "-" + shell.status + "-wait"
					args = append([]string{"--wait"}, args...)
				}
				t.Run(name, func(t *testing.T) {
					code, stdout, stderr := ctlNewTypedShell(t, shell.path, src.stdin, args...)
					assertCtlNewEndedBeforeReady(t, shell.status, wait, true, code, stdout, stderr)
				})
			}
		}
	}
}

// R434: a typed shell that becomes ready has its message typed and run, and
// new exits 0, with and without --wait.
func TestCtlNewTypedSessionReadyRunsTheMessage(t *testing.T) {
	for _, wait := range []bool{false, true} {
		name := "nowait"
		if wait {
			name = "wait"
		}
		t.Run(name, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "typed")
			args := []string{"--json"}
			if wait {
				args = append(args, "--wait")
			}
			code, stdout, stderr := ctlNewTypedShell(t, "/bin/sh", "", append(args, "touch "+marker)...)
			if code != 0 || stderr != "" {
				t.Fatalf("exit=%d stdout=%q stderr=%q, want 0 and no stderr", code, stdout, stderr)
			}
			var doc map[string]any
			if err := json.Unmarshal([]byte(stdout), &doc); err != nil || doc["name"] != "typed-shell" {
				t.Fatalf("stdout %q: want one JSON document naming typed-shell (%v)", stdout, err)
			}
			if outcome, has := doc["outcome"]; has != wait || (wait && outcome != "idle") {
				t.Errorf("wait=%v: document %v: want outcome idle only with --wait", wait, doc)
			}
			deadline := time.Now().Add(5 * time.Second)
			for {
				if _, err := os.Stat(marker); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("the typed message never ran: %s was not created", marker)
				}
				time.Sleep(20 * time.Millisecond)
			}
		})
	}
}

// assertCtlNewEndedBeforeReady checks a `-ctl new` whose typed session ended
// before its message could be typed: exit 7, the name on stdout, the terminal
// status on stderr, and with --json one document whose status is that status
// and which carries an outcome (equal to it) only with --wait.
func assertCtlNewEndedBeforeReady(t *testing.T, status string, wait, asJSON bool, code int, stdout, stderr string) {
	t.Helper()
	if code != 7 {
		t.Errorf("exit=%d stdout=%q stderr=%q, want 7", code, stdout, stderr)
	}
	if want := `deck -ctl new: session "typed-shell" is ` + status; !strings.HasPrefix(stderr, want) {
		t.Errorf("stderr=%q, want it to start with %q", stderr, want)
	}
	if !asJSON {
		if stdout != "typed-shell\n" {
			t.Errorf("stdout=%q, want only the session name", stdout)
		}
		return
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("stdout %q is not one JSON document: %v", stdout, err)
	}
	if doc["name"] != "typed-shell" || doc["status"] != status {
		t.Errorf("document %v: want name typed-shell and status %q", doc, status)
	}
	outcome, has := doc["outcome"]
	if has != wait || (wait && outcome != status) {
		t.Errorf("wait=%v: document %v: outcome %v (present %v), want %q only with --wait", wait, doc, outcome, has, status)
	}
	if _, has := doc["reply"]; has {
		t.Errorf("document %v carries a reply for a message that was never typed", doc)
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

// ctlNewFakeClaude runs the real `-ctl new --agent claude` against a fake claude
// executable that stays alive and never reports a turn outcome, so nothing but
// a --timeout ends a wait on it.
func ctlNewFakeClaude(t *testing.T, args ...string) (code int, stdout, stderr string, elapsed time.Duration) {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("no tmux to launch a pane")
	}
	clearDeckProfile(t)
	bin := t.TempDir()
	if err := testexec.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nexec sleep 120\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	socket := "ctlnewfc" + strings.NewReplacer("/", "", "_", "", "-", "").Replace(strings.ToLower(t.Name()))
	if len(socket) > 40 {
		socket = socket[len(socket)-40:]
	}
	env := append(tempDeckEnv(t), "DECK_TMUX_SOCKET="+socket, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		t.Setenv(k, v)
	}
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() })
	var out, errb bytes.Buffer
	argv := append([]string{"deck", "-ctl", "new", "--agent", "claude", "--name", "slow-claude", "--cwd", t.TempDir()}, args...)
	started := time.Now()
	code = run(argv, strings.NewReader(""), &out, &errb)
	return code, out.String(), errb.String(), time.Since(started)
}

// R434: new --wait --timeout ends a wait that no turn outcome ends with exit 5
// once the deadline has passed (not before), naming the session on stdout and
// the timeout on stderr, in the text, `=` and JSON spellings and with a message.
func TestCtlNewWaitTimeoutExpiresWithExit5(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		json bool
	}{
		{"separate", []string{"--wait", "--timeout", "1s"}, false},
		{"equals", []string{"--wait", "--timeout=1s"}, false},
		{"json", []string{"--wait", "--timeout", "1s", "--json"}, true},
		{"message", []string{"--wait", "--timeout", "1s", "-m", "do the thing"}, false},
		{"print", []string{"--wait", "--print", "--timeout", "1s", "--json"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr, elapsed := ctlNewFakeClaude(t, tc.args...)
			if code != 5 || !strings.HasPrefix(stderr, `deck -ctl new: timed out waiting for session "slow-claude"`) {
				t.Fatalf("exit=%d stdout=%q stderr=%q, want 5 and `deck -ctl new: timed out waiting for session ...`", code, stdout, stderr)
			}
			if elapsed < time.Second || elapsed > 20*time.Second {
				t.Errorf("--timeout 1s returned after %s", elapsed)
			}
			if !tc.json {
				if stdout != "slow-claude\n" {
					t.Errorf("stdout=%q, want only the session name", stdout)
				}
				return
			}
			var doc map[string]any
			if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
				t.Fatalf("stdout %q is not one JSON document: %v", stdout, err)
			}
			if doc["name"] != "slow-claude" || doc["outcome"] != "timeout" {
				t.Errorf("document %v: want name slow-claude and outcome timeout", doc)
			}
			if _, has := doc["reply"]; has {
				t.Errorf("document %v carries a reply for a turn that never ended", doc)
			}
		})
	}
}

// R434: an invalid --timeout is exit 2 before anything is created, whatever the
// agent and whichever way it is invalid.
func TestCtlNewTimeoutUsageErrorsCreateNothing(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"not a duration", []string{"--wait", "--timeout", "soon"}, "positive duration"},
		{"zero", []string{"--wait", "--timeout=0s"}, "positive duration"},
		{"negative", []string{"--wait", "--timeout=-5s"}, "positive duration"},
		{"no value", []string{"--wait", "--timeout"}, "--timeout needs a duration"},
		{"twice", []string{"--wait", "--timeout=1s", "--timeout=2s"}, "given twice"},
		{"without --wait", []string{"--timeout=1s"}, "--timeout needs --wait"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearDeckProfile(t)
			env := tempDeckEnv(t)
			code, stdout, stderr := runWithEnv(t, env, append([]string{"-ctl", "new", "--agent", "shell", "--name", "never"}, tc.args...)...)
			if code != 2 || stdout != "" || !strings.HasPrefix(stderr, "deck -ctl new: ") || !strings.Contains(stderr, tc.want) {
				t.Fatalf("exit=%d stdout=%q stderr=%q, want 2, nothing on stdout and `deck -ctl new: ... %s ...`", code, stdout, stderr, tc.want)
			}
			code, stdout, _ = runWithEnv(t, env, "-ctl", "list", "--json")
			if code != 0 || strings.Contains(stdout, "never") {
				t.Errorf("list after the refusal: exit=%d stdout=%q, want no session named never", code, stdout)
			}
		})
	}
}

// R434: a turn outcome that arrives before the deadline wins over --timeout: a
// ready typed shell is exit 0 (outcome idle), a stopped one exit 7, and the
// default (no --timeout) is unbounded as before.
func TestCtlNewWaitTimeoutDoesNotPreemptAnOutcome(t *testing.T) {
	t.Run("ready", func(t *testing.T) {
		code, stdout, stderr := ctlNewTypedShell(t, "/bin/sh", "", "--wait", "--timeout", "30s", "--json", "true")
		if code != 0 || stderr != "" {
			t.Fatalf("exit=%d stdout=%q stderr=%q, want 0 and no stderr", code, stdout, stderr)
		}
		var doc map[string]any
		if err := json.Unmarshal([]byte(stdout), &doc); err != nil || doc["outcome"] != "idle" {
			t.Errorf("stdout %q: want one document with outcome idle (%v)", stdout, err)
		}
	})
	t.Run("stopped", func(t *testing.T) {
		code, stdout, stderr := ctlNewTypedShell(t, "/bin/true", "", "--wait", "--timeout=30s", "echo never-typed")
		assertCtlNewEndedBeforeReady(t, "stopped", true, false, code, stdout, stderr)
	})
}

// R434, R438: --wait --print prints a shell's reply as a plain read does: from
// the pane, never a transcript error. A shell session that is ready has its
// message typed, the wait ends idle, and the name is followed by the pane's
// text (one JSON document with the pane's text as reply under --json).
func TestCtlNewWaitPrintOfATypedShellPrintsItsPane(t *testing.T) {
	t.Run("text", func(t *testing.T) {
		code, stdout, stderr := ctlNewTypedShell(t, "/bin/sh", "", "--wait", "--print", "echo shell-print-marker")
		if code != 0 || stderr != "" {
			t.Fatalf("exit=%d stdout=%q stderr=%q, want 0 and no stderr (no transcript error for a shell)", code, stdout, stderr)
		}
		if !strings.HasPrefix(stdout, "typed-shell\n") || strings.Contains(stdout, "transcript") {
			t.Fatalf("stdout=%q, want the name then the pane's text", stdout)
		}
	})
	t.Run("json", func(t *testing.T) {
		code, stdout, stderr := ctlNewTypedShell(t, "/bin/sh", "", "--wait", "--print", "--json", "echo shell-print-marker")
		if code != 0 || stderr != "" {
			t.Fatalf("exit=%d stdout=%q stderr=%q, want 0 and no stderr", code, stdout, stderr)
		}
		var doc map[string]any
		if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
			t.Fatalf("stdout %q is not one JSON document: %v", stdout, err)
		}
		if _, has := doc["reply"].(string); !has || doc["outcome"] != "idle" || doc["name"] != "typed-shell" {
			t.Errorf("document %v: want name typed-shell, outcome idle and a string reply", doc)
		}
	})
}

// R434, R438: --print takes the reply from the same source a plain read does,
// for every agent kind: a shell's pane, any other agent's adapter transcript.
// With nothing to read, the reason is the source's own.
func TestCtlNewReplySourceMatchesPlainRead(t *testing.T) {
	settings := config.Settings{Socket: "ctlnew-no-such-server", Env: map[string]string{}}
	for _, kind := range []string{"shell", "claude", "codex", "copilot", "pi", "qwen", "agy"} {
		t.Run(kind, func(t *testing.T) {
			row := store.Session{Name: "n", Agent: kind, Slug: "n"}
			args := ctlNewArgs{wait: true, print: true}
			turn := readCtlReply(settings, args, row, "idle")
			wantPane := kind == "shell"
			if got := ctlReadsPane(row); got != wantPane {
				t.Fatalf("ctlReadsPane(%s) = %v, want %v", kind, got, wantPane)
			}
			if turn.replied || turn.readErr == nil {
				t.Fatalf("turn %+v: want a read error for a session with nothing to read", turn)
			}
			isPane := errors.Is(turn.readErr, service.ErrNoLivePane)
			if isPane != wantPane {
				t.Errorf("%s: error %q: pane source = %v, want %v", kind, turn.readErr, isPane, wantPane)
			}
			if wantPane && errors.Is(turn.readErr, agent.ErrNoTranscript) {
				t.Errorf("shell: error %q names a transcript", turn.readErr)
			}
		})
	}
}

// R434, R437: the help check of the dispatcher respects the verb's own parser.
// A --help or -h that is an option's value (`-m --help`, `--name -h`) or comes
// after a `--` is an operand: `new` creates the session and types it as the
// first message, with no usage printed.
func TestCtlNewHelpLookalikeOperandsReachTheVerb(t *testing.T) {
	for _, tc := range []struct {
		name, session, typed string
		args                 []string
	}{
		{"m-long", "typed-shell", "--help", []string{"-m", "--help"}},
		{"m-short", "typed-shell", "-h", []string{"-m", "-h"}},
		{"end-of-options-long", "typed-shell", "--help", []string{"--", "--help"}},
		{"end-of-options-short", "typed-shell", "-h", []string{"--", "-h"}},
		{"after-switches", "typed-shell", "-h", []string{"--wait", "--", "-h"}},
		{"name-value", "-h", "", []string{"--name", "-h"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := tc.args
			if tc.session == "typed-shell" {
				args = append([]string{"--name", "typed-shell"}, args...)
			}
			code, stdout, stderr := ctlNewTypedShellNamed(t, "/bin/sh", "", append([]string{"--agent", "shell"}, args...)...)
			if code != 0 || stderr != "" || strings.Contains(stdout, "usage:") {
				t.Fatalf("exit=%d stdout=%q stderr=%q, want a normal create (0, no usage)", code, stdout, stderr)
			}
			if first, _, _ := strings.Cut(stdout, "\n"); first != tc.session {
				t.Fatalf("stdout=%q, want the session name %q first", stdout, tc.session)
			}
			if tc.typed != "" {
				waitCtlPaneHas(t, tc.session, tc.typed)
			}
		})
	}
}

// ctlNewTypedShellNamed runs the real `-ctl new` with exactly args, in a
// throwaway profile with its own tmux server and $SHELL set to shell.
func ctlNewTypedShellNamed(t *testing.T, shell, stdin string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("no tmux to launch a pane")
	}
	clearDeckProfile(t)
	env := tempDeckEnv(t)
	socket := "ctlnew" + strings.NewReplacer("/", "", "_", "", "-", "").Replace(strings.ToLower(t.Name()))
	if len(socket) > 40 {
		socket = socket[len(socket)-40:]
	}
	env = append(env, "DECK_TMUX_SOCKET="+socket, "SHELL="+shell)
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		t.Setenv(k, v)
	}
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() })
	var out, errb bytes.Buffer
	code = run(append([]string{"deck", "-ctl", "new"}, args...), strings.NewReader(stdin), &out, &errb)
	return code, out.String(), errb.String()
}

// waitCtlPaneHas waits until `-ctl read --pane` of the session shows want.
func waitCtlPaneHas(t *testing.T, session, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var out, errb bytes.Buffer
		code := run([]string{"deck", "-ctl", "read", "--pane", session}, strings.NewReader(""), &out, &errb)
		if code == 0 && strings.Contains(out.String(), want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the pane of %q never showed %q (last read: exit=%d %q %q)", session, want, code, out.String(), errb.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// R437: a real --help or -h in option position still prints the verb's usage
// and exits 0 -- even after another option's value, and with nothing created.
func TestCtlNewRealHelpOptionStillPrintsUsage(t *testing.T) {
	for _, args := range [][]string{
		{"--help"}, {"-h"}, {"-m", "x", "--help"}, {"--name", "n", "-h"}, {"--json", "--help"},
	} {
		clearDeckProfile(t)
		env := tempDeckEnv(t)
		code, stdout, stderr := runWithEnv(t, env, append([]string{"-ctl", "new"}, args...)...)
		if code != 0 || stderr != "" || !strings.HasPrefix(stdout, "usage: deck [<profile>] -ctl new") {
			t.Errorf("new %v: exit=%d stdout=%.60q stderr=%q, want the usage and 0", args, code, stdout, stderr)
		}
		assertEmptyDirs(t, env)
	}
}
