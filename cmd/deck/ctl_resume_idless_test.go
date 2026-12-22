package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/testexec"
)

// seedEndedCtlSession writes one `error` row as reconcile or a failed launch
// leaves it (source tmux), with a stub agent executable on its captured PATH
// and a private tmux server.
func seedEndedCtlSession(t *testing.T, agentKind, conversationID string) []string {
	t.Helper()
	env := seedCtlSessions(t, nil, nil)
	tmuxTmp, err := os.MkdirTemp("", "dkr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmuxTmp) })
	bin, cwd := t.TempDir(), t.TempDir()
	if err := testexec.WriteFile(filepath.Join(bin, agentKind), []byte("#!/bin/sh\nsleep 30\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := bin + string(os.PathListSeparator) + os.Getenv("PATH")
	socket := "ctlresume" + agentKind
	t.Cleanup(func() {
		cmd := exec.Command("tmux", "-L", socket, "kill-server")
		cmd.Env = append(os.Environ(), "TMUX_TMPDIR="+tmuxTmp)
		_ = cmd.Run()
	})
	env = append(env, "DECK_TMUX_SOCKET="+socket, "TMUX_TMPDIR="+tmuxTmp, "PATH="+path)
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, "default")
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(settings.Paths)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	now := time.Now().UnixMilli()
	if _, err := db.CreateSession(context.Background(), store.CreateSessionInput{
		ID: "id-ended", Name: "ended", CWD: cwd, Agent: agentKind, CapturedPath: path, ConversationID: conversationID,
		Status: "error", StatusSource: "tmux", StatusAt: now, CreatedAt: now, NameSource: "user", PermissionProfile: "safe",
	}); err != nil {
		t.Fatal(err)
	}
	return env
}

// R486: `deck -ctl resume` accepts an ended Codex row that never got a
// conversation id, and still refuses every other error row.
func TestCtlResumeAcceptsAnIDlessCodexErrorRow(t *testing.T) {
	env := seedEndedCtlSession(t, "codex", "")
	code, stdout, stderr := runWithEnv(t, env, "-ctl", "resume", "ended")
	if code != 0 || strings.TrimSpace(stdout) != "ended: resumed" {
		t.Fatalf("resume: exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, stdout, _ = runWithEnv(t, env, "-ctl", "show", "ended", "--json")
	if code != 0 || !strings.Contains(stdout, `"status":"starting"`) {
		t.Fatalf("after resume: exit=%d %q, want status starting", code, stdout)
	}
}

func TestCtlResumeStillRefusesOtherErrorRows(t *testing.T) {
	for _, tc := range []struct{ kind, conversationID string }{{"claude", ""}, {"codex", "conv-1"}} {
		env := seedEndedCtlSession(t, tc.kind, tc.conversationID)
		code, stdout, stderr := runWithEnv(t, env, "-ctl", "resume", "ended")
		if code != 4 || stdout != "" || !strings.Contains(stderr, "cannot be resumed: it is error") {
			t.Errorf("%s/%q: exit=%d stdout=%q stderr=%q, want 4", tc.kind, tc.conversationID, code, stdout, stderr)
		}
	}
}
