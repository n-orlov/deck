package main

import (
	"strings"
	"testing"
)

func TestParseJoinsPositionalPromptWordsWithSingleSpaces(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		want options
	}{
		"no prompt":             {nil, options{}},
		"one word":              {[]string{"hello"}, options{message: "hello"}},
		"several words":         {[]string{"write", "the", "tests"}, options{message: "write the tests"}},
		"after the separator":   {[]string{"--approve", "--", "--not-a-flag", "x"}, options{approve: true, message: "--not-a-flag x"}},
		"flags around a prompt": {[]string{"a", "--session-id", "s1", "b"}, options{sessionID: "s1", message: "a b"}},
	} {
		got, err := parse(tc.args)
		if err != nil || got != tc.want {
			t.Errorf("%s: parse(%q) = (%+v, %v), want %+v", name, tc.args, got, err, tc.want)
		}
	}
}

func TestParseRejectsAnUnknownFlagAndAMissingSessionIDValue(t *testing.T) {
	for name, args := range map[string][]string{
		"unknown flag":     {"--nope"},
		"missing value":    {"--session-id"},
		"unknown after ok": {"word", "-x"},
	} {
		if _, err := parse(args); err == nil {
			t.Errorf("%s: parse(%q) succeeded, want an error", name, args)
		}
	}
}

func TestParseNameFlag(t *testing.T) {
	for _, flag := range []string{"-n", "--name"} {
		got, err := parse([]string{"--session-id", "s1", flag, "my work"})
		if err != nil || got.name != "my work" || got.sessionID != "s1" {
			t.Errorf("parse with %s = (%+v, %v)", flag, got, err)
		}
		if _, err := parse([]string{flag}); err == nil {
			t.Errorf("parse(%s) with no value succeeded", flag)
		}
	}
}

// Pi takes its name only as two arguments (R487). The fixture refuses the
// attached form, so a deck that passed it would fail every Pi scenario.
func TestRunRefusesTheAttachedNameForm(t *testing.T) {
	var stdout strings.Builder
	getenv := func(string) string { return "" }
	getwd := func() (string, error) { return t.TempDir(), nil }
	for _, argument := range []string{"--name=x", "--name="} {
		// main exits 2 on any error run returns.
		if _, err := run([]string{"--session-id", "s1", argument}, &stdout, getenv, getwd); err == nil || !strings.Contains(err.Error(), argument) {
			t.Errorf("run with %q: err = %v, want an error naming it", argument, err)
		}
	}
}
