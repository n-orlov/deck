package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/agent"
)

const initialPromptText = "-fix \"it's\"  $HOME;\nsecond line"

// adapterMessageArgs is the tail agent.Pi's Launch writes for message, after
// its own fixed elements: the positional prompt, or the attached
// --deck-initial-message=<message> for one that begins with `-`.
func adapterMessageArgs(t *testing.T, message string) []string {
	t.Helper()
	bare, err := agent.Pi{}.Launch(agent.LaunchInput{ConversationID: "conv-1"})
	if err != nil {
		t.Fatal(err)
	}
	argv, err := agent.Pi{}.Launch(agent.LaunchInput{ConversationID: "conv-1", InitialMessage: message})
	if err != nil {
		t.Fatal(err)
	}
	return argv[len(bare):]
}

// The launch prompt deck's Pi adapter writes is the first prompt: it fires the
// UserPromptSubmit hook a typed first prompt fires, carrying the text verbatim,
// with or without the pane command loop, whether it is positional or (beginning
// with `-`) the extension flag; a launch with no prompt fires nothing.
func TestInitialPromptFiresTheHookATypedFirstPromptFires(t *testing.T) {
	launch := func(t *testing.T, commands bool, input string, args ...string) []map[string]any {
		t.Helper()
		directory := t.TempDir()
		record := filepath.Join(directory, "payloads")
		executable := hookScript(t, `cat >> '`+record+`'`)
		getenv := func(key string) string {
			switch key {
			case agent.PiHookExecutableEnv:
				return executable
			case commandsEnvironment:
				if commands {
					return "1"
				}
			case "HOME":
				return directory
			}
			return ""
		}
		getwd := func() (string, error) { return directory, nil }
		var out bytes.Buffer
		argv := append([]string{"--session-id", "conv-1", "-e", writeExtension(t)}, args...)
		if _, err := runWithIO(argv, strings.NewReader(input), &out, getenv, getwd); err != nil {
			t.Fatalf("runWithIO: %v", err)
		}
		body, err := os.ReadFile(record)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			t.Fatal(err)
		}
		var payloads []map[string]any
		for _, line := range strings.Split(strings.TrimSpace(string(body)), "\n") {
			var payload map[string]any
			if err := json.Unmarshal([]byte(line), &payload); err != nil {
				t.Fatalf("payload %q: %v", line, err)
			}
			payloads = append(payloads, payload)
		}
		return payloads
	}

	for _, prompt := range []string{initialPromptText, strings.TrimPrefix(initialPromptText, "-")} {
		typedLine, _ := json.Marshal(map[string]any{"command": "hook", "event": "UserPromptSubmit", "payload": map[string]any{"prompt": prompt}})
		typed := launch(t, true, string(typedLine)+"\n")
		if len(typed) != 1 {
			t.Fatalf("typed first prompt fired %v", typed)
		}
		args := adapterMessageArgs(t, prompt)
		for name, commands := range map[string]bool{"with the command loop": true, "without it": false} {
			t.Run(name, func(t *testing.T) {
				got := launch(t, commands, "", args...)
				if len(got) != 1 {
					t.Fatalf("argv %q fired %v, want one hook", args, got)
				}
				if got[0]["hook_event_name"] != "UserPromptSubmit" || got[0]["prompt"] != prompt || got[0]["session_id"] != "conv-1" {
					t.Fatalf("payload = %v, want UserPromptSubmit with the prompt and session conv-1", got[0])
				}
				if toJSON(t, got[0]) != toJSON(t, typed[0]) {
					t.Fatalf("argv prompt payload %v differs from the typed one %v", got[0], typed[0])
				}
			})
		}
	}
	if got := launch(t, true, ""); got != nil {
		t.Fatalf("a launch with no prompt fired %v", got)
	}
}

func toJSON(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

// As pi refuses a flag no extension registered, the fixture refuses the
// extension flag on a launch that loads no extension; with one loaded, the
// flag's value is the prompt, and a positional prompt beside it is refused.
func TestInitialMessageFlagNeedsTheExtension(t *testing.T) {
	flag := "--" + agent.PiInitialMessageFlag + "=" + initialPromptText
	if _, err := parse([]string{"--session-id", "conv-1", flag}); err == nil {
		t.Fatal("the extension flag was accepted with no extension loaded")
	}
	got, err := parse([]string{"--session-id", "conv-1", flag, "-e", "/x/deck-hook.js"})
	if err != nil || got.message != initialPromptText {
		t.Fatalf("parse = %+v, %v; want the flag's value as the prompt", got, err)
	}
	if _, err := parse([]string{"-e", "/x/deck-hook.js", flag, "more"}); err == nil {
		t.Fatal("a positional prompt beside the extension flag was accepted")
	}
}
