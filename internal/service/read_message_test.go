package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/store"
)

func readMessageService() Service {
	registry := agent.NewRegistry()
	registry.Register(agent.Claude{})
	registry.Register(agent.Shell{})
	return Service{Agents: registry}
}

// A session whose adapter reads no transcript says so; one without a
// conversation has no transcript to read.
func TestLastAssistantMessageRefusals(t *testing.T) {
	svc := readMessageService()
	if _, err := svc.LastAssistantMessage(context.Background(), store.Session{Agent: "shell", ConversationID: "c"}); !errors.Is(err, ErrNoTranscriptReader) {
		t.Fatalf("shell: error = %v, want ErrNoTranscriptReader", err)
	}
	if _, err := svc.LastAssistantMessage(context.Background(), store.Session{Agent: "claude"}); !errors.Is(err, agent.ErrNoTranscript) {
		t.Fatalf("no conversation: error = %v, want ErrNoTranscript", err)
	}
	if _, err := svc.LastAssistantMessage(context.Background(), store.Session{Agent: "unheard-of"}); err == nil {
		t.Fatal("an agent with no adapter was read")
	}
}

// The transcript is found under the session's own CLAUDE_CONFIG_DIR, which a
// session env value overrides.
func TestLastAssistantMessageReadsTheSessionsTranscript(t *testing.T) {
	root := t.TempDir()
	const id = "7b0d5f10-6a38-4d52-8d6e-0a1d1d5b3c01"
	dir := filepath.Join(root, "projects", "-work-proj")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	session := store.Session{Agent: "claude", CWD: "/work/proj", ConversationID: id, Env: map[string]string{"CLAUDE_CONFIG_DIR": root}}
	got, err := readMessageService().LastAssistantMessage(context.Background(), session)
	if err != nil || got != "done" {
		t.Fatalf("LastAssistantMessage = (%q, %v), want (done, nil)", got, err)
	}
}
