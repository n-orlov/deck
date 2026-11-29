package agent

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func closedDone() <-chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}

// A transcript read stopped by its caller reports the stop, never a reply or a
// "no assistant message" it only reached because it quit early; every adapter's
// scan of a window that does hold a reply gives up when stopped.
func TestTranscriptScansStopWhenDoneIsClosed(t *testing.T) {
	scans := map[string]struct {
		scan func([]byte, <-chan struct{}) (string, bool)
		line string
	}{
		"claude":  {claudeLastAssistantText, `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"hi"}]}}`},
		"codex":   {codexLastAssistantText, `{"type":"event_msg","payload":{"type":"agent_message","message":"hi"}}`},
		"copilot": {copilotLastAssistantText, `{"type":"assistant.message","data":{"content":"hi"}}`},
		"pi":      {piLastAssistantText, `{"type":"message","message":{"role":"assistant","content":"hi"}}`},
	}
	for name, tc := range scans {
		t.Run(name, func(t *testing.T) {
			data := []byte(tc.line + "\n")
			if text, ok := tc.scan(data, nil); !ok || text != "hi" {
				t.Fatalf("unstopped scan: got %q, %v; want hi", text, ok)
			}
			if text, ok := tc.scan(data, closedDone()); ok || text != "" {
				t.Fatalf("stopped scan: got %q, %v; want nothing", text, ok)
			}
		})
	}
}

func TestClaudeLastAssistantMessageStoppedByDone(t *testing.T) {
	home := t.TempDir()
	const id = "7b0d5f10-6a38-4d52-8d6e-0a1d1d5b3c09"
	dir := filepath.Join(home, ".claude", "projects", "-work-proj")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	body := `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"hi"}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	in := TranscriptInput{Home: home, CWD: "/work/proj", ConversationID: id}
	if text, err := NewClaude().LastAssistantMessage(in); err != nil || text != "hi" {
		t.Fatalf("unstopped read: %q, %v", text, err)
	}
	in.Done = closedDone()
	if text, err := NewClaude().LastAssistantMessage(in); !errors.Is(err, ErrTranscriptReadStopped) || text != "" {
		t.Fatalf("stopped read: %q, %v; want ErrTranscriptReadStopped", text, err)
	}
}

// A window being read stops between chunks, not after the whole file.
func TestReadAllUntilStopsBetweenChunks(t *testing.T) {
	data := bytes.Repeat([]byte("x"), 5<<20)
	if got, err := readAllUntil(bytes.NewReader(data), nil); err != nil || len(got) != len(data) {
		t.Fatalf("unstopped: %d bytes, %v", len(got), err)
	}
	if got, err := readAllUntil(strings.NewReader(string(data)), closedDone()); !errors.Is(err, ErrTranscriptReadStopped) || got != nil {
		t.Fatalf("stopped: %d bytes, %v", len(got), err)
	}
}
