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
	const keys = "\x1b[B\r"
	code, err := runWithIO([]string{"--session-id", "6f1f8a3e-3c1a-4a0e-9a53-5b1f0f6f0a11"}, strings.NewReader(keys), &stdout, io.Discard,
		func(key string) string { return env[key] }, func() (string, error) { return "/work/project", nil })
	if err != nil || code != 0 {
		t.Fatalf("runWithIO = (%d, %v)", code, err)
	}
	if status, reason := agent.NewClaude().Probe(stdout.String()); status != "waiting" || reason != "folder trust" {
		t.Fatalf("Probe of the fake's screen = (%q, %q):\n%s", status, reason, stdout.String())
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
	if err := showTrustDialog(strings.NewReader("x"), &stdout, func(string) string { return "" }, cwd); err != nil {
		t.Fatal(err)
	}
	notDir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notDir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := showTrustDialog(strings.NewReader(""), &stdout, func(string) string { return notDir }, cwd); err == nil {
		t.Fatal("an unwritable DECK_HOME was accepted")
	}
}
