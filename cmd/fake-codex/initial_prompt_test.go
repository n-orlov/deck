package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/agent"
)

const initialPromptText = "-fix \"it's\"  $HOME;\nsecond line"

// hookNames reduces recorded payloads to the events fired and the prompt each
// UserPromptSubmit carried.
func hookNames(events []map[string]any) []string {
	names := make([]string, 0, len(events))
	for _, payload := range events {
		name, _ := payload["hook_event_name"].(string)
		if prompt, ok := payload["prompt"].(string); ok {
			name += ":" + prompt
		}
		names = append(names, name)
	}
	return names
}

// The prompt after `--` is the first prompt: it fires what the "prompt" pane
// command fires (SessionStart, then UserPromptSubmit carrying the text verbatim),
// and a later typed prompt does not start the session again.
func TestInitialPromptFiresTheHooksATypedFirstPromptFires(t *testing.T) {
	run := func(t *testing.T, args []string, input string) []string {
		t.Helper()
		directory := t.TempDir()
		recordPath := filepath.Join(directory, "record.jsonl")
		argv := []string{dangerouslyBypassHookTrustFlag}
		for _, override := range allFiveEventOverrides(t, recordPath) {
			argv = append(argv, "-c", override)
		}
		getenv := func(key string) string {
			switch key {
			case commandsEnvironment:
				return "1"
			case "CODEX_HOME":
				return directory
			}
			return ""
		}
		var stdout, stderr bytes.Buffer
		if _, err := runWithIO(append(argv, args...), strings.NewReader(input), &stdout, &stderr, getenv); err != nil {
			t.Fatalf("runWithIO: %v, stderr %q", err, stderr.String())
		}
		return hookNames(recordedEvents(t, recordPath))
	}

	typed := run(t, nil, `{"command":"prompt","text":`+quoted(initialPromptText)+"}\n")
	argv := run(t, []string{"--", initialPromptText}, "")
	want := []string{"SessionStart", "UserPromptSubmit:" + initialPromptText}
	if strings.Join(typed, "|") != strings.Join(want, "|") {
		t.Fatalf("typed first prompt fired %q, want %q", typed, want)
	}
	if strings.Join(argv, "|") != strings.Join(typed, "|") {
		t.Fatalf("argv first prompt fired %q, a typed one fired %q", argv, typed)
	}

	both := run(t, []string{"--", initialPromptText}, `{"command":"prompt","text":"again"}`+"\n")
	if got := strings.Join(both, "|"); got != strings.Join(want, "|")+"|UserPromptSubmit:again" {
		t.Fatalf("a second typed prompt fired %q, want one SessionStart only", both)
	}
}

// With no pane command loop the prompt still fires its hooks, and a launch with
// no prompt fires none.
func TestInitialPromptWithoutACommandLoopStillFiresAndNoPromptFiresNothing(t *testing.T) {
	directory := t.TempDir()
	recordPath := filepath.Join(directory, "record.jsonl")
	args := []string{dangerouslyBypassHookTrustFlag}
	for _, override := range allFiveEventOverrides(t, recordPath) {
		args = append(args, "-c", override)
	}
	getenv := func(key string) string {
		if key == "CODEX_HOME" {
			return directory
		}
		return ""
	}
	var stdout, stderr bytes.Buffer
	if _, err := runWithIO(args, strings.NewReader(""), &stdout, &stderr, getenv); err != nil {
		t.Fatal(err)
	}
	if got := recordedEvents(t, recordPath); len(got) != 0 {
		t.Fatalf("a launch with no prompt fired %v", got)
	}
	if _, err := runWithIO(append(args, "hello there"), strings.NewReader(""), &stdout, &stderr, getenv); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(hookNames(recordedEvents(t, recordPath)), "|"); got != "SessionStart|UserPromptSubmit:hello there" {
		t.Fatalf("fired %q", got)
	}
}

func quoted(text string) string {
	encoded, _ := json.Marshal(text)
	return string(encoded)
}

// rolloutEntry is the part of a rollout line these tests read.
type rolloutEntry struct {
	Type    string `json:"type"`
	Payload struct {
		Type    string `json:"type"`
		Role    string `json:"role"`
		Message string `json:"message"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"payload"`
}

// rolloutLines runs the fake with args and returns the lines of the one rollout
// it wrote.
func rolloutLines(t *testing.T, args []string) []string {
	t.Helper()
	codexHome := t.TempDir()
	getenv := func(key string) string {
		if key == "CODEX_HOME" {
			return codexHome
		}
		return ""
	}
	var stdout, stderr bytes.Buffer
	if _, err := runWithIO(args, strings.NewReader(""), &stdout, &stderr, getenv); err != nil {
		t.Fatalf("runWithIO: %v, stderr %q", err, stderr.String())
	}
	files, err := filepath.Glob(filepath.Join(codexHome, "sessions", "*", "*", "*", "rollout-*.jsonl"))
	if err != nil || len(files) != 1 {
		t.Fatalf("rollout files = %v (err %v), want one", files, err)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimRight(string(data), "\n"), "\n")
}

func decodeRolloutLine(t *testing.T, line string) rolloutEntry {
	t.Helper()
	var entry rolloutEntry
	if err := json.Unmarshal([]byte(line), &entry); err != nil {
		t.Fatalf("rollout line %q: %v", line, err)
	}
	return entry
}

// Each submitted prompt, the one on the launch argv included, is recorded in the
// rollout as codex records it: an event_msg line of type user_message.
func TestInitialPromptIsRecordedInTheRollout(t *testing.T) {
	lines := rolloutLines(t, []string{"--", initialPromptText})
	if len(lines) != 4 {
		t.Fatalf("rollout has %d lines, want session_meta, the user_message and the two reply lines: %q", len(lines), lines)
	}
	entry := decodeRolloutLine(t, lines[1])
	if entry.Type != "event_msg" || entry.Payload.Type != "user_message" || entry.Payload.Message != initialPromptText {
		t.Fatalf("second rollout line = %+v, want an event_msg user_message holding %q", entry, initialPromptText)
	}
}

// The fake answers each prompt in its rollout in codex's own format: a
// response_item assistant message of output_text, then the event_msg
// agent_message carrying the same text, after the prompt it answers.
func TestReplyIsRecordedInTheRolloutInCodexFormat(t *testing.T) {
	lines := rolloutLines(t, []string{"--", initialPromptText})
	want := "fake-codex reply to: " + initialPromptText
	item := decodeRolloutLine(t, lines[2])
	if item.Type != "response_item" || item.Payload.Type != "message" || item.Payload.Role != "assistant" ||
		len(item.Payload.Content) != 1 || item.Payload.Content[0].Type != "output_text" || item.Payload.Content[0].Text != want {
		t.Fatalf("third rollout line = %+v, want a response_item assistant message of output_text %q", item, want)
	}
	event := decodeRolloutLine(t, lines[3])
	if event.Type != "event_msg" || event.Payload.Type != "agent_message" || event.Payload.Message != want {
		t.Fatalf("fourth rollout line = %+v, want an event_msg agent_message holding %q", event, want)
	}
}

// The codex adapter reads the fake's last reply back out of its rollout, so the
// fake's format is the one the reader understands.
func TestAdapterReadsTheFakesLastReply(t *testing.T) {
	codexHome := t.TempDir()
	getenv := func(key string) string {
		switch key {
		case commandsEnvironment:
			return "1"
		case "CODEX_HOME":
			return codexHome
		}
		return ""
	}
	input := `{"command":"prompt","text":"first"}` + "\n" + `{"command":"prompt","text":"second"}` + "\n"
	var stdout bytes.Buffer
	if _, err := runWithIO(nil, strings.NewReader(input), &stdout, io.Discard, getenv); err != nil {
		t.Fatalf("runWithIO: %v", err)
	}
	id := sessionIDFromOutput(t, stdout.String())
	got, err := agent.NewCodex().LastAssistantMessage(agent.TranscriptInput{ConversationID: id, Env: map[string]string{"CODEX_HOME": codexHome}})
	if err != nil || got != "fake-codex reply to: second" {
		t.Fatalf("LastAssistantMessage = %q, %v; want the reply to the second prompt", got, err)
	}
}
