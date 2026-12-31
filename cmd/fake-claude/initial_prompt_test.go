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

// The prompt a launch carries after `--` is the first prompt: it fires the
// UserPromptSubmit hook a typed first prompt fires, with the text verbatim, and
// lands in the transcript.
func TestInitialPromptFiresUserPromptSubmit(t *testing.T) {
	home := t.TempDir()
	record := filepath.Join(t.TempDir(), "hook.json")
	settings := `{"hooks":{"UserPromptSubmit":[{"hooks":[{"type":"command","command":"cat > ` + record + `"}]}]}}`
	var stdout, stderr bytes.Buffer
	args := []string{"--session-id", firstUUID, "--settings", settings, "--", initialPromptText}
	code, err := runWithIO(args, strings.NewReader(""), &stdout, &stderr, testGetenv(home), testGetwd(t))
	if err != nil || code != 0 {
		t.Fatalf("runWithIO = (%d, %v), stderr %q", code, err, stderr.String())
	}
	recorded, err := os.ReadFile(record)
	if err != nil {
		t.Fatalf("the UserPromptSubmit hook did not fire: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(recorded, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["prompt"] != initialPromptText || payload["hook_event_name"] != "UserPromptSubmit" || payload["session_id"] != firstUUID {
		t.Fatalf("hook payload = %v, want prompt %q, event UserPromptSubmit, session %s", payload, initialPromptText, firstUUID)
	}
	if !strings.Contains(stdout.String(), "fake-claude hook fired: UserPromptSubmit") {
		t.Fatalf("output %q does not announce the hook", stdout.String())
	}
	transcript := filepath.Join(home, ".claude", "projects", agent.ClaudeProjectDir(cwdOf(t)), firstUUID+".jsonl")
	body, err := os.ReadFile(transcript)
	if err != nil {
		t.Fatalf("transcript: %v", err)
	}
	if !strings.Contains(string(body), `"message":"-fix \"it's\"  $HOME;\nsecond line"`) {
		t.Fatalf("transcript %q does not hold the prompt", body)
	}
}

// A launch with no prompt fires nothing at start: a typed prompt is what fires it.
func TestNoInitialPromptFiresNoHook(t *testing.T) {
	record := filepath.Join(t.TempDir(), "hook.json")
	settings := `{"hooks":{"UserPromptSubmit":[{"hooks":[{"type":"command","command":"cat > ` + record + `"}]}]}}`
	var stdout, stderr bytes.Buffer
	args := []string{"--session-id", firstUUID, "--settings", settings}
	if code, err := runWithIO(args, strings.NewReader(""), &stdout, &stderr, testGetenv(t.TempDir()), testGetwd(t)); err != nil || code != 0 {
		t.Fatalf("runWithIO = (%d, %v)", code, err)
	}
	if _, err := os.Stat(record); err == nil {
		t.Fatal("a hook fired with no prompt")
	}
}

// The lines of a bracketed paste are one prompt, submitted by the Enter after
// the end marker, and an Enter after that is a second submit.
func TestPasteDecoderJoinsPastedLinesIntoOnePrompt(t *testing.T) {
	var d pasteDecoder
	for _, text := range []string{"\x1b[200~first", "second"} {
		if got := d.line(text); !got.pending {
			t.Fatalf("line %q inside a paste: %+v, want it pending", text, got)
		}
	}
	got := d.line("third\x1b[201~")
	if got.pending || got.text != "first\nsecond\nthird" || got.extraSubmit {
		t.Fatalf("end of the paste: %+v, want one prompt %q", got, "first\nsecond\nthird")
	}
	if got := d.line(""); !got.extraSubmit {
		t.Fatalf("an empty Enter after a pasted prompt: %+v, want an extra submit", got)
	}
	if got := d.line(""); got.extraSubmit {
		t.Fatalf("a second empty Enter: %+v, want it plain", got)
	}
	if got := d.line("typed"); got.pending || got.text != "typed" || got.extraSubmit {
		t.Fatalf("a typed line: %+v, want it passed through", got)
	}
}

func TestPasteDecoderTakesAOneLinePaste(t *testing.T) {
	var d pasteDecoder
	if got := d.line("\x1b[200~hello\x1b[201~"); got.pending || got.text != "hello" {
		t.Fatalf("one-line paste: %+v", got)
	}
}
