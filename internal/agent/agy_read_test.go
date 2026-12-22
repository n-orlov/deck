package agent

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// agyReadInput installs body as the transcript of agyTestID under a fresh home,
// at the path spelled out here, and returns the input that locates it.
func agyReadInput(t *testing.T, body []byte) (TranscriptInput, string) {
	t.Helper()
	home := t.TempDir()
	logs := filepath.Join(home, ".gemini", "antigravity-cli", "brain", agyTestID, ".system_generated", "logs")
	if err := os.MkdirAll(logs, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(logs, "transcript_full.jsonl")
	if err := os.WriteFile(path, body, 0o600); err != nil { //nolint:gosec // G703: a fixture written under t.TempDir
		t.Fatal(err)
	}
	return TranscriptInput{Home: home, ConversationID: agyTestID}, path
}

func TestAgyTranscriptPath(t *testing.T) {
	in, want := agyReadInput(t, nil)
	if got, ok := (Agy{}).TranscriptPaths(in); !ok || got != want {
		t.Fatalf("TranscriptPaths = %q, %v; want %q", got, ok, want)
	}
}

// Every refused id would name a file that exists, so only the refusal keeps it
// from being located.
func TestAgyTranscriptRefusesAnIDThatIsNotOnePathComponent(t *testing.T) {
	home := t.TempDir()
	brain := filepath.Join(home, ".gemini", "antigravity-cli", "brain")
	for _, id := range []string{"", ".", "..", "a/b", `a\b`, "../other", "a*", "a?", "a[b]"} {
		logs := filepath.Join(brain, id, ".system_generated", "logs")
		if err := os.MkdirAll(logs, 0o700); err != nil {
			t.Fatal(err)
		}
		planted := filepath.Join(logs, "transcript_full.jsonl")
		if err := os.WriteFile(planted, []byte(`{"type":"PLANNER_RESPONSE","content":"planted"}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		in := TranscriptInput{Home: home, ConversationID: id}
		if got, ok := (Agy{}).TranscriptPaths(in); ok || got != "" {
			t.Errorf("id %q: located %q", id, got)
		}
		if got, err := (Agy{}).LastAssistantMessage(in); got != "" || !errors.Is(err, ErrNoTranscript) {
			t.Errorf("id %q: read %q, %v; want ErrNoTranscript", id, got, err)
		}
	}
}

func TestAgyMissingTranscriptIsNotLocated(t *testing.T) {
	in := TranscriptInput{Home: t.TempDir(), ConversationID: agyTestID}
	if got, ok := (Agy{}).TranscriptPaths(in); ok || got != "" {
		t.Fatalf("TranscriptPaths = %q, %v; want not located", got, ok)
	}
	if got, err := (Agy{}).LastAssistantMessage(in); got != "" || !errors.Is(err, ErrNoTranscript) {
		t.Fatalf("LastAssistantMessage = %q, %v; want ErrNoTranscript", got, err)
	}
}

// The fixture holds, after the reply, tool-call responses with no content, a
// tool result, a system message and a partly written line.
func TestAgyLastAssistantMessage(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("testdata", "read", "agy", "several-turns.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if body[len(body)-1] == '\n' {
		t.Fatal("the fixture must end in a partly written line")
	}
	in, _ := agyReadInput(t, body)
	got, err := Agy{}.LastAssistantMessage(in)
	if err != nil {
		t.Fatal(err)
	}
	if want := "TestParse is fixed.\nTestRender still fails."; got != want {
		t.Fatalf("LastAssistantMessage = %q, want %q", got, want)
	}
}

func TestAgyLastAssistantMessageWithoutOne(t *testing.T) {
	for name, body := range map[string]string{
		"empty":          "",
		"prompt only":    `{"type":"USER_INPUT","content":"<USER_REQUEST>\nhi\n</USER_REQUEST>"}` + "\n",
		"tool call only": `{"type":"PLANNER_RESPONSE","tool_calls":[{"name":"run_command"}]}` + "\n",
		"blank content":  `{"type":"PLANNER_RESPONSE","content":"  "}` + "\n",
		"system only":    `{"type":"SYSTEM_MESSAGE","content":"context"}` + "\n",
	} {
		in, _ := agyReadInput(t, []byte(body))
		if got, err := (Agy{}).LastAssistantMessage(in); !errors.Is(err, ErrNoAssistantMessage) {
			t.Errorf("%s: %q, %v; want ErrNoAssistantMessage", name, got, err)
		}
	}
}

func TestAgyUserTextIsWhatIsInsideTheRequest(t *testing.T) {
	const metadata = "\n<ADDITIONAL_METADATA>\nThe current local time is noon.\n</ADDITIONAL_METADATA>\n<USER_SETTINGS_CHANGE>\nmodel\n</USER_SETTINGS_CHANGE>"
	for name, tc := range map[string]struct{ content, want string }{
		"metadata after it":   {"<USER_REQUEST>\nReply with exactly: pong\n</USER_REQUEST>" + metadata, "Reply with exactly: pong"},
		"several lines":       {"<USER_REQUEST>\none\n\ntwo\n</USER_REQUEST>" + metadata, "one\n\ntwo"},
		"typed closing tag":   {"<USER_REQUEST>\nwhat is </USER_REQUEST> for?\n</USER_REQUEST>" + metadata, "what is </USER_REQUEST> for?"},
		"no request":          {strings.TrimPrefix(metadata, "\n"), ""},
		"unclosed request":    {"<USER_REQUEST>\nhalf", ""},
		"closing tag only":    {"half\n</USER_REQUEST>" + metadata, ""},
		"nothing in it":       {"<USER_REQUEST>\n</USER_REQUEST>" + metadata, ""},
		"metadata before too": {metadata + "\n<USER_REQUEST>\nhi\n</USER_REQUEST>", "hi"},
	} {
		if got := (Agy{}).UserText(tc.content); got != tc.want {
			t.Errorf("%s: UserText = %q, want %q", name, got, tc.want)
		}
	}
}
