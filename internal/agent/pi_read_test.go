package agent

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const piReadConversation = "b1e00000-0000-4000-8000-00000000b1e0"

// piReadInput installs body as the session jsonl of piReadConversation under a
// fresh home and returns the input that locates it.
func piReadInput(t *testing.T, body []byte) TranscriptInput {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, ".pi", "agent", "sessions", piEncodeCwd("/work/proj"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "2026-11-01T10-00-00-000Z_"+piReadConversation+".jsonl"), body, 0o600); err != nil { //nolint:gosec // G703: a fixture written under t.TempDir
		t.Fatal(err)
	}
	return TranscriptInput{Home: home, CWD: "/work/proj", ConversationID: piReadConversation}
}

// TestPiLastAssistantMessage reads a transcript of several turns, tool calls
// and a partly written last line: the answer is the last complete assistant
// message that has text.
func TestPiLastAssistantMessage(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("testdata", "read", "pi", "several-turns.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if body[len(body)-1] == '\n' {
		t.Fatal("the fixture must end in a partly written line")
	}
	got, err := Pi{}.LastAssistantMessage(piReadInput(t, body))
	if err != nil {
		t.Fatal(err)
	}
	if want := "TestParse is fixed.\nTestRender still fails."; got != want {
		t.Fatalf("LastAssistantMessage = %q, want %q", got, want)
	}
}

func TestPiLastAssistantMessageShapes(t *testing.T) {
	user := `{"type":"message","id":"u","message":{"role":"user","content":[{"type":"text","text":"hi"}]}}` + "\n"
	reply := func(text string) string {
		return `{"type":"message","id":"a","message":{"role":"assistant","content":[{"type":"text","text":"` + text + `"}],"stopReason":"stop"}}` + "\n"
	}
	toolOnly := `{"type":"message","id":"a","message":{"role":"assistant","content":[{"type":"toolCall","id":"t","name":"bash","arguments":{}}],"stopReason":"toolUse"}}` + "\n"
	failed := `{"type":"message","id":"a","message":{"role":"assistant","content":[],"stopReason":"error","errorMessage":"denied"}}` + "\n"
	result := `{"type":"message","id":"r","message":{"role":"toolResult","content":[{"type":"text","text":"output"}]}}` + "\n"
	huge := `{"type":"message","id":"r","message":{"role":"toolResult","content":[{"type":"text","text":"` + strings.Repeat("x", 600<<10) + `"}]}}` + "\n"
	header := `{"type":"session","version":3,"id":"s","cwd":"/work/proj"}` + "\n"
	for name, tc := range map[string]struct {
		body string
		want string
		err  error
	}{
		"the last complete message wins": {reply("one") + user + reply("two") + `{"type":"message","mess`, "two", nil},
		"a tool call after the reply":    {user + reply("the reply") + toolOnly + result, "the reply", nil},
		"a failed turn after the reply":  {reply("earlier") + user + failed, "earlier", nil},
		"a reply behind a huge result":   {reply("far back") + huge + toolOnly + huge, "far back", nil},
		"no assistant message yet":       {header + user, "", ErrNoAssistantMessage},
		"only tool calls and a partial":  {user + toolOnly + `{"type":"message","id":"a","mess`, "", ErrNoAssistantMessage},
		"a header only":                  {header, "", ErrNoAssistantMessage},
		"an empty transcript":            {"", "", ErrNoAssistantMessage},
		"a blank text is no message":     {reply("   "), "", ErrNoAssistantMessage},
		"a tool result is not a reply":   {result, "", ErrNoAssistantMessage},
		"the deck fake's prompt line":    {`{"message":"a prompt"}` + "\n", "", ErrNoAssistantMessage},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Pi{}.LastAssistantMessage(piReadInput(t, []byte(tc.body)))
			if !errors.Is(err, tc.err) || got != tc.want {
				t.Fatalf("LastAssistantMessage = (%q, %v), want (%q, %v)", got, err, tc.want, tc.err)
			}
		})
	}
}

func TestPiLastAssistantMessageWithoutATranscript(t *testing.T) {
	in := TranscriptInput{Home: t.TempDir(), CWD: "/work/proj", ConversationID: piReadConversation}
	if _, err := (Pi{}).LastAssistantMessage(in); !errors.Is(err, ErrNoTranscript) {
		t.Fatalf("err = %v, want ErrNoTranscript", err)
	}
}

// The service finds the reader through the TranscriptReader interface.
var _ TranscriptReader = Pi{}
