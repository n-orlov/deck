package agent

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const copilotReadConversation = "c0de0000-0000-4000-8000-00000000c0de"

// copilotReadInput installs body as the events.jsonl of copilotReadConversation
// under a fresh Copilot home and returns the input that locates it.
func copilotReadInput(t *testing.T, body []byte) TranscriptInput {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, "session-state", copilotReadConversation)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), body, 0o600); err != nil { //nolint:gosec // G703: a fixture written under t.TempDir
		t.Fatal(err)
	}
	return TranscriptInput{CWD: "/work/proj", ConversationID: copilotReadConversation, Env: map[string]string{"COPILOT_HOME": home}}
}

// TestCopilotLastAssistantMessage reads a transcript of several turns, tool
// calls, a sub-agent's reply and a partly written last line: the answer is the
// last complete assistant message of the conversation's own turn.
func TestCopilotLastAssistantMessage(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("testdata", "read", "copilot", "several-turns.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if body[len(body)-1] == '\n' {
		t.Fatal("the fixture must end in a partly written line")
	}
	got, err := Copilot{}.LastAssistantMessage(copilotReadInput(t, body))
	if err != nil {
		t.Fatal(err)
	}
	if want := "TestParse is fixed.\nTestRender still fails."; got != want {
		t.Fatalf("LastAssistantMessage = %q, want %q", got, want)
	}
}

func TestCopilotLastAssistantMessageShapes(t *testing.T) {
	user := `{"type":"user.message","data":{"content":"hi"}}` + "\n"
	reply := func(text string) string {
		return `{"type":"assistant.message","data":{"messageId":"m","content":"` + text + `","toolRequests":[]}}` + "\n"
	}
	toolOnly := `{"type":"assistant.message","data":{"messageId":"m","content":"","toolRequests":[{"toolCallId":"t","name":"bash"}]}}` + "\n"
	subAgent := `{"type":"assistant.message","data":{"content":"inner","parentToolCallId":"t"}}` + "\n"
	huge := `{"type":"tool.execution_complete","data":{"toolCallId":"t","result":{"content":"` + strings.Repeat("x", 600<<10) + `"}}}` + "\n"
	for name, tc := range map[string]struct {
		body string
		want string
		err  error
	}{
		"the last complete message wins": {reply("one") + user + reply("two") + `{"type":"assistant.mess`, "two", nil},
		"a tool call after the reply":    {user + reply("the reply") + toolOnly, "the reply", nil},
		"a sub-agent after the reply":    {reply("outer") + subAgent, "outer", nil},
		"a reply behind a huge result":   {reply("far back") + huge + toolOnly + huge, "far back", nil},
		"no assistant message yet":       {`{"type":"session.start","data":{}}` + "\n" + user, "", ErrNoAssistantMessage},
		"only tool calls and a partial":  {user + toolOnly + `{"type":"assistant.message","dat`, "", ErrNoAssistantMessage},
		"an empty transcript":            {"", "", ErrNoAssistantMessage},
		"a blank text is no message":     {reply("   "), "", ErrNoAssistantMessage},
		"a user event is not a reply":    {`{"type":"user.message","data":{"content":"x"}}` + "\n", "", ErrNoAssistantMessage},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Copilot{}.LastAssistantMessage(copilotReadInput(t, []byte(tc.body)))
			if !errors.Is(err, tc.err) || got != tc.want {
				t.Fatalf("LastAssistantMessage = (%q, %v), want (%q, %v)", got, err, tc.want, tc.err)
			}
		})
	}
}

func TestCopilotLastAssistantMessageWithoutATranscript(t *testing.T) {
	in := TranscriptInput{ConversationID: copilotReadConversation, Env: map[string]string{"COPILOT_HOME": t.TempDir()}}
	if _, err := (Copilot{}).LastAssistantMessage(in); !errors.Is(err, ErrNoTranscript) {
		t.Fatalf("err = %v, want ErrNoTranscript", err)
	}
}

// The service finds the reader through the TranscriptReader interface.
var _ TranscriptReader = Copilot{}
