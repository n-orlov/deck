package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/agent"
)

// TestTrustDialogProbesWaitingAndRecordsKeys: the trust screen is one deck
// reads as `waiting` for folder trust, it starts no session, and every byte
// typed at it is kept.
func TestTrustDialogProbesWaitingAndRecordsKeys(t *testing.T) {
	home := t.TempDir()
	env := map[string]string{trustEnvironment: "1", "DECK_HOME": home}
	var stdout bytes.Buffer
	const keys = "\x1b[B\x1b[A\x1b[Cq"
	code, err := runWithIO([]string{"--session-id", "6f1f8a3e-3c1a-4a0e-9a53-5b1f0f6f0a11"}, strings.NewReader(keys), &stdout, io.Discard,
		func(key string) string { return env[key] }, func() (string, error) { return "/work/project", nil })
	if err != nil || code != 0 {
		t.Fatalf("runWithIO = (%d, %v)", code, err)
	}
	draws := strings.Split(stdout.String(), clearScreen)
	if len(draws) != 3 {
		t.Fatalf("the dialog was drawn %d times, want at the start and once per arrow:\n%s", len(draws), stdout.String())
	}
	for _, screen := range draws {
		if status, reason := agent.NewClaude().Probe(screen); status != "waiting" || reason != "folder trust" {
			t.Fatalf("Probe of the fake's screen = (%q, %q):\n%s", status, reason, screen)
		}
	}
	if strings.Contains(stdout.String(), "Fake Claude Code") {
		t.Fatalf("the session started behind the dialog:\n%s", stdout.String())
	}
	got, err := os.ReadFile(filepath.Join(home, "log", trustKeysLogName))
	if err != nil || string(got) != keys {
		t.Fatalf("keys log = %q, %v, want %q", got, err, keys)
	}
}

// TestTrustDialogWithoutDeckHomeKeepsNoLog: a bare invocation discards keys,
// and an unwritable home is an error rather than a silently lost record.
func TestTrustDialogWithoutDeckHomeKeepsNoLog(t *testing.T) {
	cwd := func() (string, error) { return "/work/project", nil }
	var stdout bytes.Buffer
	if _, err := showTrustDialog(strings.NewReader("x"), &stdout, func(string) string { return "" }, cwd); err != nil {
		t.Fatal(err)
	}
	notDir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notDir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := showTrustDialog(strings.NewReader(""), &stdout, func(string) string { return notDir }, cwd); err == nil {
		t.Fatal("an unwritable DECK_HOME was accepted")
	}
}

// TestTrustDialogArrowsAndEnter: Down then Enter accepts and the session
// starts; Enter on the first option declines with exit 1.
func TestTrustDialogArrowsAndEnter(t *testing.T) {
	for keys, want := range map[string]struct {
		code    int
		started bool
	}{
		"\x1b[B\r":       {0, true},
		"\x1bOB\n":       {0, true},
		"\r":             {1, false},
		"\x1b[B\x1b[A\r": {1, false},
	} {
		home := t.TempDir()
		release := filepath.Join(home, "log", trustReleaseName)
		if err := os.MkdirAll(filepath.Dir(release), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(release, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		env := map[string]string{trustEnvironment: "1", trustHoldEnvironment: "1", "DECK_HOME": home}
		var stdout bytes.Buffer
		code, err := runWithIO([]string{"--session-id", "6f1f8a3e-3c1a-4a0e-9a53-5b1f0f6f0a11"}, strings.NewReader(keys), &stdout, io.Discard,
			func(key string) string { return env[key] }, func() (string, error) { return "/work/project", nil })
		if err != nil || code != want.code || strings.Contains(stdout.String(), "Fake Claude Code") != want.started {
			t.Errorf("keys %q: exit=%d err=%v:\n%s", keys, code, err, stdout.String())
		}
	}
}
