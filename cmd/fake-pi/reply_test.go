package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/agent"
)

// launchWithPrompt runs the fake with a session id and a launch prompt under a
// fresh HOME and working directory and returns the transcript's lines.
func launchWithPrompt(t *testing.T, home, cwd, prompt string) (lines []string, out string) {
	t.Helper()
	getenv := func(key string) string {
		if key == "HOME" {
			return home
		}
		return ""
	}
	getwd := func() (string, error) { return cwd, nil }
	var stdout strings.Builder
	if _, err := runWithIO([]string{"--session-id", "conv-reply", prompt}, strings.NewReader(""), &stdout, getenv, getwd); err != nil {
		t.Fatalf("runWithIO: %v", err)
	}
	files, err := filepath.Glob(filepath.Join(home, ".pi", "agent", "sessions", "*", "*_conv-reply.jsonl"))
	if err != nil || len(files) != 1 {
		t.Fatalf("want one transcript, found %v (%v)", files, err)
	}
	body, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(body)), "\n"), stdout.String()
}

// The fake writes its reply to the launch prompt in Pi's own assistant-message
// format, so deck's Pi adapter reads it back as the conversation's last
// assistant message.
func TestTheLaunchPromptIsAnsweredInPisAssistantMessageFormat(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	lines, _ := launchWithPrompt(t, home, cwd, "summarise the repo")
	if len(lines) != 3 {
		t.Fatalf("transcript holds %d lines, want the header, the prompt and the reply: %q", len(lines), lines)
	}

	var entry struct {
		Type     string  `json:"type"`
		ID       string  `json:"id"`
		ParentID *string `json:"parentId"`
		Message  struct {
			Role    string `json:"role"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			StopReason string `json:"stopReason"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(lines[2]), &entry); err != nil {
		t.Fatalf("reply line %q: %v", lines[2], err)
	}
	if entry.Type != "message" || entry.ID == "" || entry.Message.Role != "assistant" || entry.Message.StopReason != "stop" {
		t.Fatalf("reply entry = %+v, want a `message` entry with an id, role assistant and stopReason stop", entry)
	}
	if len(entry.Message.Content) != 1 || entry.Message.Content[0].Type != "text" || entry.Message.Content[0].Text != "fake-pi reply to: summarise the repo" {
		t.Fatalf("reply content = %+v, want one text block answering the prompt", entry.Message.Content)
	}

	got, err := agent.Pi{}.LastAssistantMessage(agent.TranscriptInput{Home: home, CWD: cwd, ConversationID: "conv-reply"})
	if err != nil || got != "fake-pi reply to: summarise the repo" {
		t.Fatalf("Pi adapter read (%q, %v), want the fake's reply", got, err)
	}
}

// A launch with no prompt writes the header only: no reply exists to read.
func TestALaunchWithoutAPromptWritesNoReply(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	lines, _ := launchWithPrompt(t, home, cwd, "")
	if len(lines) != 1 || !strings.Contains(lines[0], `"type":"session"`) {
		t.Fatalf("transcript = %q, want the session header only", lines)
	}
	if _, err := (agent.Pi{}).LastAssistantMessage(agent.TranscriptInput{Home: home, CWD: cwd, ConversationID: "conv-reply"}); err == nil {
		t.Fatal("a transcript with no reply read as holding an assistant message")
	}
}

// A resume replays the last prompt, never the reply entry that follows it.
func TestResumeReplaysThePromptNotTheReplyEntry(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	launchWithPrompt(t, home, cwd, "first prompt")
	_, out := launchWithPrompt(t, home, cwd, "")
	if want := "fake-pi replay: first prompt\n"; !strings.Contains(out, want) {
		t.Fatalf("resume printed %q, want it to contain %q", out, want)
	}
}
