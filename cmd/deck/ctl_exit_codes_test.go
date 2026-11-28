package main

import (
	"strings"
	"testing"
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
