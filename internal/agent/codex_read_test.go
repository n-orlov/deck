package agent

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const codexReadConversation = "019a0000-0000-7000-8000-00000000c0de"

// codexReadInput installs body as the rollout of codexReadConversation under a
// fresh Codex home, dated the way Codex dates it, and returns the input that
// locates it.
func codexReadInput(t *testing.T, body []byte) TranscriptInput {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, "sessions", "2026", "11", "01")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	name := "rollout-2026-11-01T10-00-00-" + codexReadConversation + ".jsonl"
	if err := os.WriteFile(filepath.Join(dir, name), body, 0o600); err != nil { //nolint:gosec // G703: a fixture written under t.TempDir
		t.Fatal(err)
	}
	return TranscriptInput{CWD: "/work/proj", ConversationID: codexReadConversation, Env: map[string]string{"CODEX_HOME": home}}
}

// TestCodexLastAssistantMessage reads a rollout of several turns, reasoning and
// tool calls, a user message echoed as a response item and a partly written
// last line: the answer is the last complete assistant message.
func TestCodexLastAssistantMessage(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("testdata", "read", "codex", "several-turns.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if body[len(body)-1] == '\n' {
		t.Fatal("the fixture must end in a partly written line")
	}
	got, err := Codex{}.LastAssistantMessage(codexReadInput(t, body))
	if err != nil {
		t.Fatal(err)
	}
	if want := "TestParse is fixed.\nTestRender still fails."; got != want {
		t.Fatalf("LastAssistantMessage = %q, want %q", got, want)
	}
}

func TestCodexLastAssistantMessageShapes(t *testing.T) {
	user := `{"type":"event_msg","payload":{"type":"user_message","message":"hi"}}` + "\n"
	tool := `{"type":"response_item","payload":{"type":"function_call","name":"shell","call_id":"c"}}` + "\n"
	reasoning := `{"type":"response_item","payload":{"type":"reasoning","summary":[]}}` + "\n"
	itemOnly := `{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"from item"}]}}` + "\n"
	eventOnly := `{"type":"event_msg","payload":{"type":"agent_message","message":"from event"}}` + "\n"
	userItem := `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"asked"}]}}` + "\n"
	huge := `{"type":"response_item","payload":{"type":"function_call_output","call_id":"c","output":"` + strings.Repeat("x", 600<<10) + `"}}` + "\n"
	for name, tc := range map[string]struct {
		body string
		want string
		err  error
	}{
		"response item only":       {body: user + itemOnly, want: "from item"},
		"event message only":       {body: user + eventOnly, want: "from event"},
		"behind tools":             {body: user + itemOnly + tool + reasoning, want: "from item"},
		"behind a huge tool out":   {body: user + itemOnly + huge, want: "from item"},
		"prompt only":              {body: user + userItem + tool, err: ErrNoAssistantMessage},
		"empty rollout":            {body: "", err: ErrNoAssistantMessage},
		"only a partial line":      {body: user + `{"type":"event_msg","payload":{"type":"agent_mess`, err: ErrNoAssistantMessage},
		"blank assistant text":     {body: user + `{"type":"event_msg","payload":{"type":"agent_message","message":"  "}}` + "\n", err: ErrNoAssistantMessage},
		"the user's own item text": {body: user + userItem, err: ErrNoAssistantMessage},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Codex{}.LastAssistantMessage(codexReadInput(t, []byte(tc.body)))
			if !errors.Is(err, tc.err) || got != tc.want {
				t.Fatalf("LastAssistantMessage = %q, %v; want %q, %v", got, err, tc.want, tc.err)
			}
		})
	}
}

func TestCodexLastAssistantMessageNoRollout(t *testing.T) {
	in := TranscriptInput{ConversationID: codexReadConversation, Env: map[string]string{"CODEX_HOME": t.TempDir()}}
	if _, err := (Codex{}).LastAssistantMessage(in); !errors.Is(err, ErrNoTranscript) {
		t.Fatalf("err = %v, want ErrNoTranscript", err)
	}
}
