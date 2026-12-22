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

// `deck -ctl read` of an agy session prints the last PLANNER_RESPONSE that has
// content, on a transcript that ends in tool-call responses with none, and
// shows nothing of the user's prompt or the metadata around it.
func TestCtlReadAgyPrintsTheLastReplyWithContent(t *testing.T) {
	const id = "48f6497e-f46b-45c7-8372-7ff6eeaa639c"
	body, err := os.ReadFile(filepath.Join("..", "..", "internal", "agent", "testdata", "read", "agy", "several-turns.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"LEAK-METADATA", "LEAK-PROMPT", "LEAK-TOOL-CALL", "LEAK-TOOL-RESULT", "LEAK-SYSTEM", "LEAK-PARTIAL"} {
		if !strings.Contains(string(body), leak) {
			t.Fatalf("the fixture no longer holds %s", leak)
		}
	}
	env, _ := seedCtlWaitSession(t, "asked", "agy", "idle") // private tmux socket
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
	logs := filepath.Join(home, ".gemini", "antigravity-cli", "brain", id, ".system_generated", "logs")
	if err := os.MkdirAll(logs, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logs, "transcript_full.jsonl"), body, 0o600); err != nil { //nolint:gosec // G703: under the test's own temporary HOME
		t.Fatal(err)
	}
	code, stdout, stderr = runWithEnv(t, env, "-ctl", "read", "asked")
	if want := "TestParse is fixed.\nTestRender still fails.\n"; code != 0 || stdout != want {
		t.Fatalf("exit=%d stdout=%q stderr=%q, want %q", code, stdout, stderr, want)
	}
}
