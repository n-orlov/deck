package agent

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const readConversation = "7b0d5f10-6a38-4d52-8d6e-0a1d1d5b3c01"

// readInput installs body as the transcript of readConversation under a fresh
// Claude config root and returns the input that locates it (cwd /work/proj).
func readInput(t *testing.T, body []byte) TranscriptInput {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "projects", "-work-proj")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, readConversation+".jsonl"), body, 0o600); err != nil { //nolint:gosec // G703: a fixture written under t.TempDir
		t.Fatal(err)
	}
	return TranscriptInput{CWD: "/work/proj", ConversationID: readConversation, Env: map[string]string{claudeConfigDirKey: root}}
}

func assistantLine(text string) string {
	return `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"` + text + `"}]}}` + "\n"
}

// TestClaudeLastAssistantMessage reads a transcript of several turns, tool
// calls, a sub-agent's reply and a partly written last line: the answer is the
// last complete assistant message of the conversation's own turn.
func TestClaudeLastAssistantMessage(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("testdata", "read", "claude", "several-turns.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if body[len(body)-1] == '\n' {
		t.Fatal("the fixture must end in a partly written line")
	}
	got, err := Claude{}.LastAssistantMessage(readInput(t, body))
	if err != nil {
		t.Fatal(err)
	}
	if want := "TestParse is fixed.\nTestRender still fails."; got != want {
		t.Fatalf("LastAssistantMessage = %q, want %q", got, want)
	}
}

func TestClaudeLastAssistantMessageShapes(t *testing.T) {
	user := `{"type":"user","message":{"role":"user","content":"hi"}}` + "\n"
	toolOnly := `{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"t","name":"Bash","input":{}}]}}` + "\n"
	huge := `{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"` + strings.Repeat("x", 600<<10) + `"}]}}` + "\n"
	for name, tc := range map[string]struct {
		body string
		want string
		err  error
	}{
		"a plain string content":               {user + `{"type":"assistant","message":{"role":"assistant","content":"plain answer"}}` + "\n", "plain answer", nil},
		"the last complete message wins":       {assistantLine("one") + user + assistantLine("two") + `{"type":"assistant","mess`, "two", nil},
		"a tool call after the reply":          {assistantLine("the reply") + toolOnly, "the reply", nil},
		"a reply behind a huge tool result":    {assistantLine("far back") + huge + toolOnly + huge, "far back", nil},
		"no assistant message yet":             {`{"type":"custom-title","customTitle":"x"}` + "\n" + user, "", ErrNoAssistantMessage},
		"only tool calls and a partial line":   {user + toolOnly + `{"type":"assistant","message":{"role":"assis`, "", ErrNoAssistantMessage},
		"an empty transcript":                  {"", "", ErrNoAssistantMessage},
		"a blank text is no message":           {assistantLine("   "), "", ErrNoAssistantMessage},
		"a user entry is not an assistant one": {`{"type":"user","message":{"role":"assistant","content":"x"}}` + "\n", "", ErrNoAssistantMessage},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Claude{}.LastAssistantMessage(readInput(t, []byte(tc.body)))
			if !errors.Is(err, tc.err) || got != tc.want {
				t.Fatalf("LastAssistantMessage = (%q, %v), want (%q, %v)", got, err, tc.want, tc.err)
			}
		})
	}
}

func TestClaudeLastAssistantMessageWithoutATranscript(t *testing.T) {
	in := readInput(t, nil)
	in.ConversationID = "00000000-0000-4000-8000-000000000000"
	if _, err := (Claude{}).LastAssistantMessage(in); !errors.Is(err, ErrNoTranscript) {
		t.Fatalf("a missing transcript: error = %v, want ErrNoTranscript", err)
	}
	if _, err := (Claude{}).LastAssistantMessage(TranscriptInput{}); !errors.Is(err, ErrNoTranscript) {
		t.Fatalf("no conversation: error = %v, want ErrNoTranscript", err)
	}
}

// Claude is a TranscriptReader: the service finds its reader by this interface.
var _ TranscriptReader = Claude{}
