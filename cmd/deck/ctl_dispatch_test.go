package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/creack/pty"
	"github.com/n-orlov/deck/internal/config"
)

// withCtlProbeVerb registers a verb that records the profile it was handed and
// the arguments after the verb word, and removes it again at cleanup.
func withCtlProbeVerb(t *testing.T) *ctlInvocation {
	t.Helper()
	var got ctlInvocation
	registerCtlVerb(ctlVerb{
		name:    "probe",
		summary: "test verb",
		usage:   "usage: deck -ctl probe PROBE-USAGE\n",
		run: func(inv ctlInvocation) int {
			got = inv
			return 0
		},
	})
	t.Cleanup(func() { delete(ctlVerbs, "probe") })
	return &got
}

// withRecordedTUI replaces the TUI launch with a recorder, so a test can prove
// that an argv reached the TUI path without opening one.
func withRecordedTUI(t *testing.T) *[]string {
	t.Helper()
	var profiles []string
	saved := launchTUI
	launchTUI = func(settings config.Settings, _ io.Writer) int {
		profiles = append(profiles, settings.Profile)
		return 0
	}
	t.Cleanup(func() { launchTUI = saved })
	return &profiles
}

func makeProfile(t *testing.T, env []string, name string) {
	t.Helper()
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "DECK_HOME="); ok {
			if err := os.MkdirAll(filepath.Join(v, "profiles", name), 0o755); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatal("no DECK_HOME in env")
}

func clearDeckProfile(t *testing.T) { t.Setenv("DECK_PROFILE", "") }

// R430: `deck -ctl <verb>` acts on DECK_PROFILE, else `default`; `deck <p>
// -ctl <verb>` acts on <p> (and wins over DECK_PROFILE); `deck new -ctl help`
// acts on the profile named `new`, never the `deck new` alias.
func TestCtlDispatchResolvesTheProfile(t *testing.T) {
	cases := []struct {
		name        string
		args        []string
		envProfile  string
		existing    []string
		wantProfile string
		wantArgs    []string
	}{
		{"no profile and no env is default", []string{"-ctl", "probe"}, "", nil, "default", nil},
		{"DECK_PROFILE is used", []string{"-ctl", "probe"}, "work", []string{"work"}, "work", nil},
		{"positional profile", []string{"home", "-ctl", "probe"}, "", []string{"home"}, "home", nil},
		{"positional wins over DECK_PROFILE", []string{"home", "-ctl", "probe"}, "work", []string{"home", "work"}, "home", nil},
		{"verb arguments are passed through", []string{"-ctl", "probe", "a", "--json", "-m", "x"}, "", nil, "default", []string{"a", "--json", "-m", "x"}},
		{"profile named new", []string{"new", "-ctl", "probe"}, "", []string{"new"}, "new", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := withCtlProbeVerb(t)
			env := tempDeckEnv(t)
			for _, p := range tc.existing {
				makeProfile(t, env, p)
			}
			env = append(env, "DECK_PROFILE="+tc.envProfile)
			code, stdout, stderr := runWithEnv(t, env, tc.args...)
			if code != 0 || stdout != "" || stderr != "" {
				t.Fatalf("deck %v: exit=%d stdout=%q stderr=%q, want a silent 0", tc.args, code, stdout, stderr)
			}
			if got.profile != tc.wantProfile || got.verb != "probe" {
				t.Fatalf("deck %v acted on profile %q verb %q, want %q probe", tc.args, got.profile, got.verb, tc.wantProfile)
			}
			if strings.Join(got.args, "\x00") != strings.Join(tc.wantArgs, "\x00") {
				t.Fatalf("deck %v: verb args = %q, want %q", tc.args, got.args, tc.wantArgs)
			}
		})
	}
}

// `deck new -ctl help` is the profile named `new` plus ctl, so the `deck new`
// alias (which claims every `deck new <anything>`) does not see it.
func TestCtlDispatchBeatsTheNewAlias(t *testing.T) {
	clearDeckProfile(t)
	env := tempDeckEnv(t)
	makeProfile(t, env, "new")
	code, stdout, stderr := runWithEnv(t, env, "new", "-ctl", "help")
	if code != 0 || stderr != "" || !strings.Contains(stdout, `Acting on profile "new"`) {
		t.Fatalf("deck new -ctl help: exit=%d stdout=%q stderr=%q, want 0 acting on profile new", code, stdout, stderr)
	}
}

// No verb and an unknown verb are exit 2 with usage on stderr and nothing on
// stdout, whether or not the profile exists, and they create nothing.
func TestCtlDispatchUsageErrorsAreExit2(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"no verb", []string{"-ctl"}, "a verb is required"},
		{"no verb with profile", []string{"work", "-ctl"}, "a verb is required"},
		{"unknown verb", []string{"-ctl", "frobnicate"}, `unknown verb "frobnicate"`},
		{"unknown verb with unknown profile", []string{"nosuch", "-ctl", "frobnicate"}, `unknown verb "frobnicate"`},
		{"flag where the verb goes", []string{"-ctl", "--version"}, `unknown verb "--version"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearDeckProfile(t)
			env := tempDeckEnv(t)
			code, stdout, stderr := runWithEnv(t, env, tc.args...)
			if code != 2 || stdout != "" {
				t.Fatalf("deck %v: exit=%d stdout=%q, want 2 and an empty stdout", tc.args, code, stdout)
			}
			if !strings.Contains(stderr, tc.want) || !strings.Contains(stderr, "usage: deck [<profile>] -ctl <verb>") {
				t.Fatalf("deck %v: stderr=%q, want %q and the usage", tc.args, stderr, tc.want)
			}
			assertEmptyDirs(t, env)
		})
	}
}

// `-ctl help` and `-ctl <verb> --help` print usage on stdout and exit 0.
func TestCtlDispatchHelpIsExit0WithUsageOnStdout(t *testing.T) {
	withCtlProbeVerb(t)
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"help", []string{"-ctl", "help"}, "usage: deck [<profile>] -ctl <verb>"},
		{"help lists the verbs", []string{"-ctl", "help"}, "  probe "},
		{"help --help", []string{"-ctl", "help", "--help"}, "usage: deck [<profile>] -ctl <verb>"},
		{"--help as the verb", []string{"-ctl", "--help"}, "usage: deck [<profile>] -ctl <verb>"},
		{"verb --help", []string{"-ctl", "probe", "--help"}, "PROBE-USAGE"},
		{"verb --help after arguments", []string{"-ctl", "probe", "x", "--help"}, "PROBE-USAGE"},
		{"profile then help", []string{"default", "-ctl", "help"}, `Acting on profile "default"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearDeckProfile(t)
			env := tempDeckEnv(t)
			code, stdout, stderr := runWithEnv(t, env, tc.args...)
			if code != 0 || stderr != "" || !strings.Contains(stdout, tc.want) {
				t.Fatalf("deck %v: exit=%d stdout=%q stderr=%q, want 0 with %q on stdout", tc.args, code, stdout, stderr, tc.want)
			}
		})
	}
}

// An unknown profile is exit 1 with nothing created and never a prompt,
// whatever stdin is; an invalid name is the validator's exit 2.
func TestCtlDispatchUnknownProfileIsRefused(t *testing.T) {
	clearDeckProfile(t)
	for _, tc := range []struct {
		name string
		args []string
		env  string
		code int
		want string
	}{
		{"positional", []string{"nosuch", "-ctl", "help"}, "", 1, `no profile "nosuch" (known: default)`},
		{"DECK_PROFILE", []string{"-ctl", "help"}, "nosuch", 1, `no profile "nosuch"`},
		{"invalid positional", []string{"Work", "-ctl", "help"}, "", 2, "profile"},
		{"empty positional", []string{"", "-ctl", "help"}, "", 2, "profile"},
		{"invalid DECK_PROFILE", []string{"-ctl", "help"}, "a.b", 2, "profile"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := append(tempDeckEnv(t), "DECK_PROFILE="+tc.env)
			code, stdout, stderr := runWithEnv(t, env, tc.args...)
			if code != tc.code || stdout != "" || !strings.Contains(stderr, tc.want) || strings.Contains(stderr, "Create it?") {
				t.Fatalf("deck %v: exit=%d stdout=%q stderr=%q, want %d, %q and no prompt", tc.args, code, stdout, stderr, tc.code, tc.want)
			}
			assertEmptyDirs(t, env)
		})
	}
}

// With a terminal on stdin the unknown profile is still refused without
// reading an answer, and nothing is created.
func TestCtlDispatchUnknownProfileOnATerminalDoesNotPrompt(t *testing.T) {
	clearDeckProfile(t)
	env := tempDeckEnv(t)
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		t.Setenv(k, v)
	}
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Fatalf("open a pseudo-terminal: %v", err)
	}
	defer ptmx.Close()
	defer tty.Close()
	var out, errb bytes.Buffer
	if code := run([]string{"deck", "nosuch", "-ctl", "help"}, tty, &out, &errb); code != 1 || strings.Contains(errb.String(), "Create it?") {
		t.Fatalf("exit=%d stderr=%q, want 1 and no prompt", code, errb.String())
	}
	assertEmptyDirs(t, env)
}

// `deck` and `deck <profile>` still take the TUI path, and `deck <p> <q>`
// and unknown flags are still refused as before.
func TestCtlDispatchLeavesTheTUIPathAlone(t *testing.T) {
	launched := withRecordedTUI(t)
	clearDeckProfile(t)
	env := tempDeckEnv(t)
	makeProfile(t, env, "work")
	if code, _, stderr := runWithEnv(t, env); code != 0 || stderr != "" {
		t.Fatalf("deck: exit=%d stderr=%q", code, stderr)
	}
	if code, _, stderr := runWithEnv(t, env, "work"); code != 0 || stderr != "" {
		t.Fatalf("deck work: exit=%d stderr=%q", code, stderr)
	}
	if got := strings.Join(*launched, ","); got != "default,work" {
		t.Fatalf("TUI launched for profiles %q, want default,work", got)
	}
	if code, _, stderr := runWithEnv(t, env, "work", "home"); code != 2 || !strings.Contains(stderr, "at most one profile argument") {
		t.Fatalf("deck work home: exit=%d stderr=%q, want the old refusal", code, stderr)
	}
	if code, _, stderr := runWithEnv(t, env, "-x"); code != 2 || !strings.Contains(stderr, "unknown flag -x") {
		t.Fatalf("deck -x: exit=%d stderr=%q, want the old refusal", code, stderr)
	}
	if len(*launched) != 2 {
		t.Fatalf("a refused argv reached the TUI: %v", *launched)
	}
}

func TestIsCtlRequest(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{[]string{"deck"}, false},
		{[]string{"deck", "work"}, false},
		{[]string{"deck", "-ctl"}, true},
		{[]string{"deck", "-ctl", "list"}, true},
		{[]string{"deck", "work", "-ctl"}, true},
		{[]string{"deck", "new", "-ctl", "help"}, true},
		{[]string{"deck", "work", "home", "-ctl"}, false},
		{[]string{"deck", "-x", "-ctl"}, false},
		{[]string{"deck", "new", "--agent", "x"}, false},
	} {
		if got := isCtlRequest(tc.args); got != tc.want {
			t.Errorf("isCtlRequest(%q) = %v, want %v", tc.args, got, tc.want)
		}
	}
}

// R437: help detection follows each verb's own option grammar: the argument
// after a value option is that option's value, and everything after a `--` is
// an operand, so neither asks for help; a --help or -h in option position does.
func TestWantsCtlHelpRespectsEachVerbsGrammar(t *testing.T) {
	for _, tc := range []struct {
		verb string
		args []string
		want bool
	}{
		{"new", []string{"--help"}, true},
		{"new", []string{"-m", "--help"}, false},
		{"new", []string{"-m", "-h"}, false},
		{"new", []string{"--agent", "--help"}, false},
		{"new", []string{"--name", "-h"}, false},
		{"new", []string{"--cwd", "-h"}, false},
		{"new", []string{"--permission", "--help"}, false},
		{"new", []string{"--timeout", "-h"}, false},
		{"new", []string{"-m", "x", "-h"}, true},
		{"new", []string{"--", "--help"}, false},
		{"new", []string{"--wait", "--", "-h"}, false},
		{"new", []string{"--json", "-h"}, true},
		{"new", []string{"--name=-h"}, false},
		{"new", []string{"-m"}, false},
		{"send", []string{"s", "-m", "--help"}, false},
		{"send", []string{"s", "--timeout", "-h"}, false},
		{"send", []string{"s", "--", "-h"}, false},
		{"send", []string{"s", "-h"}, true},
		{"send", []string{"--agent", "-h"}, true}, // --agent is not a send option
		{"wait", []string{"s", "--timeout", "--help"}, false},
		{"wait", []string{"s", "--help"}, true},
		{"read", []string{"s", "--lines", "-h"}, false},
		{"read", []string{"s", "--pane", "-h"}, true},
		{"list", []string{"-h"}, true},
		{"show", []string{"s", "--help"}, true},
		{"stop", []string{"--", "-h"}, false},
		{"rename", []string{"s", "--", "--help"}, false},
		{"rename", []string{"s", "--help"}, true},
	} {
		verb, ok := ctlVerbs[tc.verb]
		if !ok {
			t.Fatalf("no verb %q", tc.verb)
		}
		if got := wantsCtlHelp(tc.args, verb.valueOptions); got != tc.want {
			t.Errorf("%s %v: wantsCtlHelp = %v, want %v", tc.verb, tc.args, got, tc.want)
		}
	}
}
