package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/agent"
)

func replyHome(t *testing.T) (home string, env func(string) string) {
	t.Helper()
	home = t.TempDir()
	return home, func(key string) string {
		if key == commandsEnvironment {
			return "1"
		}
		return testGetenv(home)(key)
	}
}

// replyLines returns the assistant entries of the fake's transcript.
func replyLines(t *testing.T, home string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, rec := range transcriptRecords(t, home, cwdOf(t)) {
		if rec["type"] == "assistant" {
			out = append(out, rec)
		}
	}
	return out
}

// TestClaudeReplyIsAnAssistantEntry pins the shape of the fake's reply to a
// launch prompt: Claude's own assistant line, an Anthropic message whose content
// is a list of typed blocks, keyed to the conversation.
func TestClaudeReplyIsAnAssistantEntry(t *testing.T) {
	home, env := replyHome(t)
	args := []string{"--session-id", firstUUID, "--", "summarise the repo"}
	if code, err := runWithIO(args, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{}, env, testGetwd(t)); err != nil || code != 0 {
		t.Fatalf("runWithIO = (%d, %v)", code, err)
	}
	replies := replyLines(t, home)
	if len(replies) != 1 {
		t.Fatalf("assistant entries = %v, want exactly one", replies)
	}
	entry := replies[0]
	message, _ := entry["message"].(map[string]any)
	content, _ := message["content"].([]any)
	if entry["sessionId"] != firstUUID || entry["isSidechain"] != false || entry["uuid"] == "" || entry["timestamp"] == "" {
		t.Fatalf("entry %v lacks Claude's envelope (sessionId, isSidechain, uuid, timestamp)", entry)
	}
	if message["role"] != "assistant" || message["type"] != "message" || message["stop_reason"] != "end_turn" || len(content) != 1 {
		t.Fatalf("message %v is not an assistant message with one content block", message)
	}
	block, _ := content[0].(map[string]any)
	if block["type"] != "text" || block["text"] != replyText("summarise the repo") {
		t.Fatalf("content block %v, want the text block %q", block, replyText("summarise the repo"))
	}
}

// A prompt typed into the pane is answered too, in order, one reply each, and
// the adapter's parser reads the last one back.
func TestClaudeTypedPromptsAreAnswered(t *testing.T) {
	home, env := replyHome(t)
	args := []string{"--session-id", firstUUID}
	if code, err := runWithIO(args, strings.NewReader("one\ntwo\n"), &bytes.Buffer{}, &bytes.Buffer{}, env, testGetwd(t)); err != nil || code != 0 {
		t.Fatalf("runWithIO = (%d, %v)", code, err)
	}
	if replies := replyLines(t, home); len(replies) != 2 {
		t.Fatalf("assistant entries = %v, want one per prompt", replies)
	}
	got, err := agent.Claude{}.LastAssistantMessage(agent.TranscriptInput{Home: home, CWD: cwdOf(t), ConversationID: firstUUID})
	if err != nil || got != replyText("two") {
		t.Fatalf("the adapter read (%q, %v), want the reply to the last prompt %q", got, err, replyText("two"))
	}
}

// An Enter typed after a pasted prompt is a prompt that gets no reply, and a
// launch with no prompt writes none.
func TestClaudeRepliesOnlyToPrompts(t *testing.T) {
	home, env := replyHome(t)
	paste := pasteStartMarker + "multi\nline" + pasteEndMarker + "\n\n"
	if code, err := runWithIO([]string{"--session-id", firstUUID}, strings.NewReader(paste), &bytes.Buffer{}, &bytes.Buffer{}, env, testGetwd(t)); err != nil || code != 0 {
		t.Fatalf("runWithIO = (%d, %v)", code, err)
	}
	replies := replyLines(t, home)
	if len(replies) != 1 {
		t.Fatalf("assistant entries = %v, want one (the extra submit is no prompt to answer)", replies)
	}
	raw, _ := json.Marshal(replies[0])
	if !strings.Contains(string(raw), `fake-claude reply to: multi\nline`) {
		t.Fatalf("reply %s does not answer the pasted prompt", raw)
	}
}
