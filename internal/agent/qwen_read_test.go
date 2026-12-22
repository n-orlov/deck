package agent

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// qwenReadInput installs body as the transcript of qwenTestID under a fresh
// home and returns the input that locates it.
func qwenReadInput(t *testing.T, body []byte) TranscriptInput {
	t.Helper()
	home := t.TempDir()
	path := writeQwenTranscript(t, filepath.Join(home, ".qwen"), "-work-my-app-v2")
	if err := os.WriteFile(path, body, 0o600); err != nil { //nolint:gosec // G703: a fixture written under t.TempDir
		t.Fatal(err)
	}
	return TranscriptInput{Home: home, CWD: "/work/my_app.v2", ConversationID: qwenTestID}
}

// The fixture holds, after the reply, reasoning, a tool call with its result, a
// system line and a partly written line: none of them is in the answer.
func TestQwenLastAssistantMessage(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("testdata", "read", "qwen", "several-turns.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if body[len(body)-1] == '\n' {
		t.Fatal("the fixture must end in a partly written line")
	}
	got, err := Qwen{}.LastAssistantMessage(qwenReadInput(t, body))
	if err != nil {
		t.Fatal(err)
	}
	if want := "TestParse is fixed.\nTestRender still fails."; got != want {
		t.Fatalf("LastAssistantMessage = %q, want %q", got, want)
	}
}

func TestQwenLastAssistantMessageWithoutOne(t *testing.T) {
	for name, body := range map[string]string{
		"empty":          "",
		"prompt only":    `{"type":"user","message":{"role":"user","parts":[{"text":"hi"}]}}` + "\n",
		"reasoning only": `{"type":"assistant","message":{"role":"model","parts":[{"text":"hm","thought":true}]}}` + "\n",
		"system only":    `{"type":"system","message":{"role":"user","parts":[{"text":"context"}]}}` + "\n",
		"blank text":     `{"type":"assistant","message":{"role":"model","parts":[{"text":"  "}]}}` + "\n",
	} {
		if got, err := (Qwen{}).LastAssistantMessage(qwenReadInput(t, []byte(body))); !errors.Is(err, ErrNoAssistantMessage) {
			t.Errorf("%s: %q, %v; want ErrNoAssistantMessage", name, got, err)
		}
	}
}

func TestQwenLastAssistantMessageOfAMissingTranscript(t *testing.T) {
	in := TranscriptInput{Home: t.TempDir(), CWD: "/w", ConversationID: qwenTestID}
	if got, err := (Qwen{}).LastAssistantMessage(in); got != "" || !errors.Is(err, ErrNoTranscript) {
		t.Fatalf("LastAssistantMessage = %q, %v; want ErrNoTranscript", got, err)
	}
}
