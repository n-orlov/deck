package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const initialPromptText = "-fix \"it's\"  $HOME;\nsecond line"

// -i/--interactive is the first prompt: it fires the hooks a typed first prompt
// fires, in the same order and with the same payload, with the text verbatim,
// and records the user message in events.jsonl.
func TestInteractivePromptFiresTheHooksATypedFirstPromptFires(t *testing.T) {
	typed := newHarness(t)
	typedPlugin := typed.installPlugin(t)
	typedGot := typed.run([]string{"--session-id", testSessionID, "--plugin-dir", typedPlugin}, strings.NewReader(`{"command":"prompt","text":`+quoted(initialPromptText)+"}\n"+`{"command":"exit"}`+"\n"), commandsEnv())
	if typedGot.code != 0 {
		t.Fatalf("typed run exit %d: %s", typedGot.code, typedGot.stderr)
	}

	for _, form := range []string{"--interactive=" + initialPromptText, "-i"} {
		t.Run(strings.SplitN(form, "=", 2)[0], func(t *testing.T) {
			h := newHarness(t)
			plugin := h.installPlugin(t)
			args := []string{"--session-id", testSessionID, "--plugin-dir", plugin}
			if form == "-i" {
				args = append(args, "-i", initialPromptText)
			} else {
				args = append(args, form)
			}
			got := h.run(args, strings.NewReader(`{"command":"exit"}`+"\n"), commandsEnv())
			if got.code != 0 {
				t.Fatalf("exit %d: %s", got.code, got.stderr)
			}
			want := []string{"userPromptSubmitted", "sessionStart", "agentStop", "sessionEnd"}
			if events := h.capturedEvents(t); !equal(events, want) {
				t.Fatalf("hook events = %v, want %v", events, want)
			}
			if events := typed.capturedEvents(t); !equal(events, want) {
				t.Fatalf("typed first prompt fired %v, want %v", events, want)
			}
			calls := h.captured(t)
			if calls[0].payload["prompt"] != initialPromptText || calls[1].payload["initialPrompt"] != initialPromptText || calls[1].payload["source"] != "new" {
				t.Errorf("payloads = %v / %v, want the prompt verbatim and source new", calls[0].payload, calls[1].payload)
			}
			body, err := os.ReadFile(filepath.Join(h.sessionDir(testSessionID), "events.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			if events := string(body); !strings.Contains(events, `"content":"-fix \"it's\"  $HOME;\nsecond line"`) {
				t.Errorf("events.jsonl %q does not hold the prompt", events)
			}
		})
	}
}

// No -i, no prompt: nothing fires until a typed one arrives.
func TestNoInteractivePromptFiresNoPromptHooks(t *testing.T) {
	h := newHarness(t)
	plugin := h.installPlugin(t)
	got := h.runCommands(t, plugin, `{"command":"exit"}`)
	if got.code != 0 {
		t.Fatalf("exit %d: %s", got.code, got.stderr)
	}
	for _, event := range h.capturedEvents(t) {
		if event == "userPromptSubmitted" || event == "sessionStart" {
			t.Fatalf("fired %s with no prompt", event)
		}
	}
}

// -i with no value is a usage error, in Copilot's own wording.
func TestInteractiveFlagNeedsAValue(t *testing.T) {
	h := newHarness(t)
	got := h.run([]string{"--session-id", testSessionID, "-i"}, strings.NewReader(""), nil)
	if got.code != 1 || !strings.Contains(got.stderr, "a value is required for '-i <VALUE>'") {
		t.Fatalf("exit %d, stderr %q", got.code, got.stderr)
	}
}

func quoted(text string) string {
	encoded, _ := json.Marshal(text)
	return string(encoded)
}
