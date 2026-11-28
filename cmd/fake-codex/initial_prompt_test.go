package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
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

// Each submitted prompt, the one on the launch argv included, is recorded in the
// rollout as codex records it: an event_msg line of type user_message.
func TestInitialPromptIsRecordedInTheRollout(t *testing.T) {
	codexHome := t.TempDir()
	getenv := func(key string) string {
		if key == "CODEX_HOME" {
			return codexHome
		}
		return ""
	}
	var stdout, stderr bytes.Buffer
	if _, err := runWithIO([]string{"--", initialPromptText}, strings.NewReader(""), &stdout, &stderr, getenv); err != nil {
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
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("rollout has %d lines, want session_meta then one user_message: %q", len(lines), lines)
	}
	var entry struct {
		Type    string `json:"type"`
		Payload struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"payload"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &entry); err != nil {
		t.Fatal(err)
	}
	if entry.Type != "event_msg" || entry.Payload.Type != "user_message" || entry.Payload.Message != initialPromptText {
		t.Fatalf("second rollout line = %+v, want an event_msg user_message holding %q", entry, initialPromptText)
	}
}
