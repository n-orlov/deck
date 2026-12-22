package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

// `deck -ctl read` of a qwen session prints the last reply alone: the
// transcript's later reasoning, tool call and result, system line and partly
// written line are all left out.
func TestCtlReadQwenPrintsOnlyTheLastReply(t *testing.T) {
	const id = "3f8b1c2a-9d4e-4f6a-8b7c-1a2b3c4d5e6f"
	body, err := os.ReadFile(filepath.Join("..", "..", "internal", "agent", "testdata", "read", "qwen", "several-turns.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"LEAK-REASONING", "LEAK-TOOL-CALL", "LEAK-TOOL-RESULT", "LEAK-SYSTEM", "LEAK-PARTIAL"} {
		if !strings.Contains(string(body), leak) {
			t.Fatalf("the fixture no longer holds %s", leak)
		}
	}
	env, _ := seedCtlWaitSession(t, "asked", "qwen", "idle") // cwd /work, private tmux socket
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, "default")
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(settings.Paths)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err := db.SetConversationID(context.Background(), "id-asked", id, "user", 1); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := runWithEnv(t, env, "-ctl", "read", "asked")
	if code != 1 || stdout != "" || !strings.Contains(stderr, "no transcript could be found") {
		t.Fatalf("before the transcript exists: exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	chats := filepath.Join(home, ".qwen", "projects", "-work", "chats")
	if err := os.MkdirAll(chats, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(chats, id+".jsonl"), body, 0o600); err != nil { //nolint:gosec // G703: under the test's own temporary HOME
		t.Fatal(err)
	}
	code, stdout, stderr = runWithEnv(t, env, "-ctl", "read", "asked")
	if want := "TestParse is fixed.\nTestRender still fails.\n"; code != 0 || stdout != want {
		t.Fatalf("exit=%d stdout=%q stderr=%q, want %q", code, stdout, stderr, want)
	}
}
