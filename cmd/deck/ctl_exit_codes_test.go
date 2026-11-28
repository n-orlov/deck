package main

import (
	"strings"
	"testing"
	"time"
)

// R431 exit codes, one test per code, each reached through a real `list` or
// `show` invocation. Exit codes 4-7 are added here by the tasks that build the
// verbs that can return them; this file is only ever extended.

// Exit 0: the verb did what it was asked.
func TestCtlExitCode0Success(t *testing.T) {
	env := seedCtlSessions(t, []string{"one"}, nil)
	for _, args := range [][]string{{"-ctl", "list"}, {"-ctl", "show", "one"}, {"-ctl", "show", "#id-one", "--json"}} {
		code, stdout, stderr := runWithEnv(t, env, args...)
		if code != 0 || stdout == "" || stderr != "" {
			t.Errorf("deck %q: exit=%d stdout=%q stderr=%q, want 0 with output on stdout only", args, code, stdout, stderr)
		}
	}
}

// Exit 1: a failure that is not a usage error or an unknown session, here an
// unknown profile (nothing is created and nothing is asked).
func TestCtlExitCode1UnknownProfile(t *testing.T) {
	clearDeckProfile(t)
	env := tempDeckEnv(t)
	for _, verb := range [][]string{{"list"}, {"show", "x"}} {
		code, stdout, stderr := runWithEnv(t, env, append([]string{"nosuch", "-ctl"}, verb...)...)
		if code != 1 || stdout != "" || !strings.HasPrefix(stderr, "deck -ctl "+verb[0]+": no profile \"nosuch\"") {
			t.Errorf("deck nosuch -ctl %v: exit=%d stdout=%q stderr=%q, want 1 and `deck -ctl %s: no profile \"nosuch\"`", verb, code, stdout, stderr, verb[0])
		}
	}
	assertEmptyDirs(t, env)
}

// Exit 2: a usage error, as `deck -ctl <verb>: <cause>` on stderr.
func TestCtlExitCode2Usage(t *testing.T) {
	env := seedCtlSessions(t, []string{"one"}, nil)
	for _, args := range [][]string{{"list", "extra"}, {"show"}, {"show", "one", "--bogus"}} {
		code, stdout, stderr := runWithEnv(t, env, append([]string{"-ctl"}, args...)...)
		if code != 2 || stdout != "" || !strings.HasPrefix(stderr, "deck -ctl "+args[0]+": ") {
			t.Errorf("deck -ctl %q: exit=%d stdout=%q stderr=%q, want 2 and `deck -ctl %s: <cause>`", args, code, stdout, stderr, args[0])
		}
	}
}

// Exit 3: the session is unknown (matches no name or #<id>, or is deleted).
func TestCtlExitCode3UnknownSession(t *testing.T) {
	env := seedCtlSessions(t, []string{"one"}, []string{"gone"})
	for _, ref := range []string{"nosuch", "#nosuch", "gone"} {
		code, stdout, stderr := runWithEnv(t, env, "-ctl", "show", ref)
		if code != 3 || stdout != "" || !strings.HasPrefix(stderr, "deck -ctl show: ") {
			t.Errorf("deck -ctl show %q: exit=%d stdout=%q stderr=%q, want 3 and `deck -ctl show: <cause>`", ref, code, stdout, stderr)
		}
	}
}

// Exit 5: --timeout elapsed before the turn ended. The session is running with
// a live pane and a fresh hook verdict, so nothing ends the wait but the clock.
func TestCtlExitCode5Timeout(t *testing.T) {
	env, slug := seedCtlWaitSession(t, "busy", "claude", "running")
	liveCtlPane(t, slug)
	started := time.Now()
	code, stdout, stderr := runWithEnv(t, env, "-ctl", "wait", "busy", "--timeout", "1s")
	if code != 5 || !strings.HasPrefix(stderr, "deck -ctl wait: ") || !strings.Contains(stderr, "timed out") || stdout != "busy: running\n" {
		t.Errorf("exit=%d stdout=%q stderr=%q, want 5, the status on stdout and `deck -ctl wait: timed out ...`", code, stdout, stderr)
	}
	if elapsed := time.Since(started); elapsed < time.Second || elapsed > 15*time.Second {
		t.Errorf("wait --timeout 1s returned after %s", elapsed)
	}
}

// Exit 6: the session is waiting for an answer.
func TestCtlExitCode6Waiting(t *testing.T) {
	env, _ := seedCtlWaitSession(t, "asking", "claude", "waiting")
	code, _, stderr := runWithEnv(t, env, "-ctl", "wait", "asking")
	if code != 6 || !strings.HasPrefix(stderr, "deck -ctl wait: ") || !strings.Contains(stderr, "waiting") {
		t.Errorf("exit=%d stderr=%q, want 6 and `deck -ctl wait: ... waiting ...`", code, stderr)
	}
}

// Exit 7: the session stopped or errored while being waited on: an error row
// directly, and a running row whose pane is gone through the scoped reconcile.
func TestCtlExitCode7StoppedOrErrored(t *testing.T) {
	for _, tc := range []struct{ status, word string }{{"error", "error"}, {"stopped", "stopped"}, {"running", "stopped"}} {
		env, _ := seedCtlWaitSession(t, "dead", "claude", tc.status)
		code, _, stderr := runWithEnv(t, env, "-ctl", "wait", "dead", "--timeout", "20s")
		if code != 7 || !strings.HasPrefix(stderr, "deck -ctl wait: ") || !strings.Contains(stderr, tc.word) {
			t.Errorf("status %s: exit=%d stderr=%q, want 7 and `deck -ctl wait: ... %s`", tc.status, code, stderr, tc.word)
		}
	}
}

// Exit 1 again, for `new`: an agent whose executable is not on PATH. The create
// fails, the cause is one line on stderr, nothing is written to stdout and no
// session row is left behind.
func TestCtlExitCode1NewMissingAgentExecutable(t *testing.T) {
	clearDeckProfile(t)
	env := tempDeckEnv(t)
	t.Setenv("PATH", t.TempDir())
	code, stdout, stderr := runWithEnv(t, env, "-ctl", "new", "--agent", "claude", "--name", "ghost", "--cwd", t.TempDir())
	if code != 1 || stdout != "" || !strings.HasPrefix(stderr, "deck -ctl new: ") || !strings.Contains(stderr, "claude") {
		t.Errorf("exit=%d stdout=%q stderr=%q, want 1, nothing on stdout and `deck -ctl new: ... claude ...`", code, stdout, stderr)
	}
	code, stdout, stderr = runWithEnv(t, env, "-ctl", "list", "--json")
	if code != 0 || strings.TrimSpace(stdout) != "[]" || stderr != "" {
		t.Errorf("list after the failed create: exit=%d stdout=%q stderr=%q, want an empty list", code, stdout, stderr)
	}
}

// Exit 4: the session's state refuses the request, reached through `send`: a
// running, starting, waiting or stopped session is refused with nothing on
// stdout, the cause as one line on stderr, and the session left as it was.
func TestCtlExitCode4RefusedBySessionState(t *testing.T) {
	for _, tc := range []struct{ status, word string }{
		{"running", "running"}, {"starting", "starting"}, {"waiting", "waiting"}, {"stopped", "stopped"},
	} {
		env, _ := seedCtlWaitSession(t, "held", "claude", tc.status)
		code, stdout, stderr := runWithEnv(t, env, "-ctl", "send", "held", "hello")
		if code != 4 || stdout != "" || !strings.HasPrefix(stderr, "deck -ctl send: ") || !strings.Contains(stderr, tc.word) {
			t.Errorf("status %s: exit=%d stdout=%q stderr=%q, want 4, nothing on stdout and `deck -ctl send: ... %s ...`", tc.status, code, stdout, stderr, tc.word)
		}
		code, stdout, _ = runWithEnv(t, env, "-ctl", "show", "held", "--json")
		if code != 0 || !strings.Contains(stdout, `"status": "`+tc.status+`"`) && !strings.Contains(stdout, `"status":"`+tc.status+`"`) {
			t.Errorf("status %s: the refused send changed the session: %q", tc.status, stdout)
		}
	}
}

// Exit 4 again, for the lifecycle verbs: `resume` of a session that is not
// stopped and `stop` of one that already is. Each is refused with nothing on
// stdout, the cause as one line on stderr, and the session left as it was.
func TestCtlExitCode4RefusedByLifecycleVerbs(t *testing.T) {
	for _, tc := range []struct{ verb, status, word string }{
		{"resume", "running", "running"}, {"resume", "idle", "idle"}, {"stop", "stopped", "already stopped"},
	} {
		env, _ := seedCtlWaitSession(t, "held", "claude", tc.status)
		code, stdout, stderr := runWithEnv(t, env, "-ctl", tc.verb, "held")
		if code != 4 || stdout != "" || !strings.HasPrefix(stderr, "deck -ctl "+tc.verb+": ") || !strings.Contains(stderr, tc.word) {
			t.Errorf("%s of a %s session: exit=%d stdout=%q stderr=%q, want 4, nothing on stdout and `deck -ctl %s: ... %s ...`", tc.verb, tc.status, code, stdout, stderr, tc.verb, tc.word)
		}
		code, stdout, _ = runWithEnv(t, env, "-ctl", "show", "held", "--json")
		if code != 0 || !strings.Contains(stdout, `"status":"`+tc.status+`"`) {
			t.Errorf("%s of a %s session changed it: %q", tc.verb, tc.status, stdout)
		}
	}
}

// Exit 2 again, for the lifecycle verbs: a missing argument, and `delete` of a
// session without --yes when stdin is not a terminal, which deletes nothing.
func TestCtlExitCode2LifecycleUsage(t *testing.T) {
	env := seedCtlSessions(t, []string{"one"}, nil)
	for _, args := range [][]string{{"resume"}, {"stop"}, {"rename", "one"}, {"rename", "one", "  "}, {"delete"}, {"delete", "one"}, {"stop", "one", "--bogus"}} {
		code, stdout, stderr := runWithEnv(t, env, append([]string{"-ctl"}, args...)...)
		if code != 2 || stdout != "" || !strings.HasPrefix(stderr, "deck -ctl "+args[0]+": ") {
			t.Errorf("deck -ctl %q: exit=%d stdout=%q stderr=%q, want 2 and `deck -ctl %s: <cause>`", args, code, stdout, stderr, args[0])
		}
	}
	code, stdout, _ := runWithEnv(t, env, "-ctl", "list", "--json")
	if code != 0 || !strings.Contains(stdout, `"name":"one"`) {
		t.Errorf("a refused delete or rename changed the session: %q", stdout)
	}
}

// Exit 3 again, for the lifecycle verbs: a session that matches nothing.
func TestCtlExitCode3LifecycleUnknownSession(t *testing.T) {
	env := seedCtlSessions(t, []string{"one"}, []string{"gone"})
	for _, args := range [][]string{{"resume", "nosuch"}, {"stop", "#nosuch"}, {"rename", "gone", "x"}, {"delete", "nosuch", "--yes"}} {
		code, stdout, stderr := runWithEnv(t, env, append([]string{"-ctl"}, args...)...)
		if code != 3 || stdout != "" || !strings.HasPrefix(stderr, "deck -ctl "+args[0]+": ") {
			t.Errorf("deck -ctl %q: exit=%d stdout=%q stderr=%q, want 3 and `deck -ctl %s: <cause>`", args, code, stdout, stderr, args[0])
		}
	}
}
