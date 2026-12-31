package agent

import (
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func claudeNameFixture(name string) string {
	return filepath.Join("testdata", "names", "claude", name)
}

// rootedFixture copies a fixture into a fresh Claude projects root and returns
// the probe input whose hook transcript path names the copy, with the root as
// the session's CLAUDE_CONFIG_DIR: the hook's path is read only inside it.
func rootedFixture(t *testing.T, name string) NameProbeInput {
	t.Helper()
	src, err := os.ReadFile(claudeNameFixture(name))
	if err != nil {
		t.Fatal(err)
	}
	return rootedTranscript(t, src)
}

func rootedTranscript(t *testing.T, body []byte) NameProbeInput {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "projects", "-work-proj")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "t.jsonl")
	if err := os.WriteFile(path, body, 0o600); err != nil { //nolint:gosec // G703: a fixture written under t.TempDir
		t.Fatal(err)
	}
	return NameProbeInput{TranscriptPath: path, Env: map[string]string{claudeConfigDirKey: root}}
}

// TestClaudeReadNameTranscriptRecordShapes: each title record shape is
// understood, the last one wins, and a partial last line is tolerated.
func TestClaudeReadNameTranscriptRecordShapes(t *testing.T) {
	for _, tc := range []struct {
		fixture  string
		name     string
		explicit bool
		ok       bool
	}{
		{"ai-title.jsonl", "Fix the parser", false, true},
		{"custom-title.jsonl", "my review", true, true},
		{"agent-name.jsonl", "planner", true, true},
		{"last-wins.jsonl", "Chosen later", true, true},
		{"truncated-tail.jsonl", "Complete record", false, true},
		{"no-title.jsonl", "", false, false},
	} {
		t.Run(tc.fixture, func(t *testing.T) {
			name, explicit, ok := NewClaude().ReadName(rootedFixture(t, tc.fixture))
			if name != tc.name || explicit != tc.explicit || ok != tc.ok {
				t.Fatalf("ReadName = (%q, %v, %v), want (%q, %v, %v)", name, explicit, ok, tc.name, tc.explicit, tc.ok)
			}
		})
	}
}

// TestClaudeReadNameReadsOnlyTheBoundedTail: a transcript far larger than the
// tail bound is read from its end (the last record wins) and no more than the
// bound is read.
func TestClaudeReadNameReadsOnlyTheBoundedTail(t *testing.T) {
	filler := `{"type":"user","message":"` + strings.Repeat("x", 1000) + `"}` + "\n"
	body := `{"type":"ai-title","aiTitle":"Ancient"}` + "\n" +
		strings.Repeat(filler, 2*claudeTailBytes/len(filler)) +
		`{"type":"ai-title","aiTitle":"Recent"}` + "\n"
	in := rootedTranscript(t, []byte(body))
	path := in.TranscriptPath
	var read int64
	restore := claudeOpen
	t.Cleanup(func() { claudeOpen = restore })
	claudeOpen = func(p string) (io.ReadSeekCloser, int64, error) {
		f, size, err := restore(p)
		return &countingReader{ReadSeekCloser: f, n: &read}, size, err
	}
	name, _, ok := NewClaude().ReadName(in)
	if !ok || name != "Recent" {
		t.Fatalf("ReadName = (%q, %v), want Recent", name, ok)
	}
	if read > claudeTailBytes {
		t.Fatalf("read %d bytes of a %d byte file, want at most %d", read, len(body), claudeTailBytes)
	}
	// With the recent record gone, the ancient one is out of the window.
	if err := os.WriteFile(path, []byte(strings.TrimSuffix(body, `{"type":"ai-title","aiTitle":"Recent"}`+"\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	if name, _, ok := NewClaude().ReadName(in); ok {
		t.Fatalf("ReadName found %q beyond the tail bound", name)
	}
}

type countingReader struct {
	io.ReadSeekCloser
	n *int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.ReadSeekCloser.Read(p)
	*c.n += int64(n)
	return n, err
}

// TestClaudeReadNamePaneTitleFallback: with no usable transcript the pane title
// is read, its glyph prefix stripped and the Claude Code placeholder ignored.
func TestClaudeReadNamePaneTitleFallback(t *testing.T) {
	for _, tc := range []struct {
		title string
		name  string
		ok    bool
	}{
		{"✳ Fix the parser", "Fix the parser", true},
		{"⠂ Fix the parser", "Fix the parser", true},
		{"⠋ Fix the lexer", "Fix the lexer", true},
		{"Fix the parser", "", false}, // no glyph: tmux's host-name default, not Claude's title
		{"myhost", "", false},
		{"✳ Claude Code", "", false},
		{"Claude Code", "", false},
		{"✳ ", "", false},
		{"", "", false},
	} {
		in := NameProbeInput{TranscriptPath: "/nonexistent/x.jsonl", PaneTitle: func() string { return tc.title }}
		name, explicit, ok := NewClaude().ReadName(in)
		if name != tc.name || ok != tc.ok || explicit {
			t.Errorf("pane title %q: ReadName = (%q, %v, %v), want (%q, false, %v)", tc.title, name, explicit, ok, tc.name, tc.ok)
		}
	}
	if _, _, ok := NewClaude().ReadName(NameProbeInput{}); ok {
		t.Fatal("ReadName answered with no transcript and no pane")
	}
}

// TestClaudeReadNameTranscriptBeatsPaneTitle: a usable transcript title is
// used and the pane title is never read.
func TestClaudeReadNameTranscriptBeatsPaneTitle(t *testing.T) {
	in := rootedFixture(t, "ai-title.jsonl")
	in.PaneTitle = func() string { t.Error("pane title read although the transcript answered"); return "x" }
	if name, _, ok := NewClaude().ReadName(in); !ok || name != "Fix the parser" {
		t.Fatalf("ReadName = (%q, %v)", name, ok)
	}
}

// TestClaudeReadNameDerivesTheTranscriptWhenNoHookPath: with no hook path the
// conversation's own transcript is read.
func TestClaudeReadNameDerivesTheTranscriptWhenNoHookPath(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".claude", "projects", "-work-proj")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(claudeNameFixture("custom-title.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, nameTestUUID+".jsonl"), src, 0o600); err != nil { //nolint:gosec // G703: a fixture written under t.TempDir
		t.Fatal(err)
	}
	name, explicit, ok := NewClaude().ReadName(NameProbeInput{Home: home, CWD: "/work/proj", ConversationID: nameTestUUID})
	if !ok || name != "my review" || !explicit {
		t.Fatalf("ReadName = (%q, %v, %v)", name, explicit, ok)
	}
}

// TestClaudeReadNameNeverOpensSessionsPidJSON: ~/.claude/sessions/<pid>.json
// (which holds an auto-title Claude rewrites) is never opened, even when it is
// present and would answer.
func TestClaudeReadNameNeverOpensSessionsPidJSON(t *testing.T) {
	home := t.TempDir()
	sessions := filepath.Join(home, ".claude", "sessions")
	if err := os.MkdirAll(sessions, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sessions, "4242.json"), []byte(`{"pid":4242,"name":"From sessions json"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var opened []string
	restore := claudeOpen
	t.Cleanup(func() { claudeOpen = restore })
	claudeOpen = func(p string) (io.ReadSeekCloser, int64, error) {
		opened = append(opened, p)
		return restore(p)
	}
	in := NameProbeInput{Home: home, CWD: "/work", ConversationID: nameTestUUID, PaneTitle: func() string { return "✳ From the pane" }}
	name, _, ok := NewClaude().ReadName(in)
	if !ok || name != "From the pane" {
		t.Fatalf("ReadName = (%q, %v), want the pane title", name, ok)
	}
	for _, p := range opened {
		if strings.Contains(p, string(filepath.Separator)+"sessions"+string(filepath.Separator)) || strings.HasSuffix(p, ".json") {
			t.Fatalf("ReadName opened %s", p)
		}
	}
}

// TestClaudeReadNameIsDispatchedThroughTheCaps: Claude claims AutoTitle and the
// hook, transcript and pane_title observation channels.
func TestClaudeReadNameIsDispatchedThroughTheCaps(t *testing.T) {
	caps := NewClaude().Capabilities().Name
	if !caps.AutoTitle || !caps.ClaimsRead() {
		t.Fatalf("Claude NameCaps = %#v", caps)
	}
	name, _, ok := ReadName(NewClaude(), rootedFixture(t, "ai-title.jsonl"))
	if !ok || name != "Fix the parser" {
		t.Fatalf("agent.ReadName = (%q, %v)", name, ok)
	}
}

// R537: the last custom-title or agent-name in the tail is the chosen name,
// however late an ai-title was written after it.
func TestClaudeReadNameChosenNameBeatsALaterAITitle(t *testing.T) {
	for record, want := range map[string]string{
		`{"type":"custom-title","customTitle":"mine"}`: "mine",
		`{"type":"agent-name","agentName":"planner"}`:  "planner",
	} {
		body := `{"type":"ai-title","aiTitle":"first guess"}` + "\n" + record + "\n" +
			`{"type":"ai-title","aiTitle":"later guess"}` + "\n"
		answered := false
		probe := rootedTranscript(t, []byte(body))
		probe.Answered = &answered
		name, explicit, ok := NewClaude().ReadName(probe)
		if name != want || !explicit || !ok || !answered {
			t.Fatalf("ReadName = (%q, %v, %v) answered=%v, want %q chosen", name, explicit, ok, answered, want)
		}
	}
}

// A transcript that cannot be read is no answer of Claude's own store, and a
// pane title does not make it one.
func TestClaudeReadNameLeavesAnUnreadTranscriptUnanswered(t *testing.T) {
	answered := false
	probe := rootedTranscript(t, nil)
	probe.TranscriptPath, probe.PaneTitle, probe.Answered = "", func() string { return "✳ pane" }, &answered
	if name, _, ok := NewClaude().ReadName(probe); name != "pane" || !ok || answered {
		t.Fatalf("ReadName = %q, %v, answered=%v", name, ok, answered)
	}
}

// ReadName says which record a chosen name came from: a rename is known by its
// custom-title and where that ended, and an agent-name that opens a read
// starting mid-file says where the record before it ended.
func TestClaudeReadNameTellsItsRecord(t *testing.T) {
	const turn = `{"type":"user"}` + "\n"
	const customTitle = `{"type":"custom-title","customTitle":"One"}` + "\n"
	const agentName = `{"type":"agent-name","agentName":"One"}` + "\n"
	sum := crc32.ChecksumIEEE([]byte("One"))
	at, next := int64(len(turn)), int64(len(turn+customTitle))
	end := next - 1
	crlf := func(body string) string { return strings.ReplaceAll(body, "\n", "\r\n") }
	// padded makes tail all that a read sees of the transcript.
	padded := func(tail string) string {
		pad := claudeTitleBytes - 1 - len(tail) - len(`{"pad":""}`+"\n")
		return tail + `{"pad":"` + strings.Repeat("p", pad) + `"}` + "\n"
	}
	for name, tc := range map[string]struct {
		body string
		want TitleRecord
	}{
		"the custom-title alone":            {turn + customTitle, TitleRecord{Offset: at, Sum: sum, End: end}},
		"the pair":                          {turn + customTitle + agentName, TitleRecord{Offset: at, Sum: sum, End: end}},
		"an agent-name alone":               {turn + agentName, TitleRecord{Offset: at, Sum: sum}},
		"an agent-name that opens the file": {agentName, TitleRecord{Sum: sum}},
		"the pair, cut in two":              {turn + customTitle + padded(agentName), TitleRecord{Offset: next, Sum: sum, After: end}},
		"the custom-title, its line open":   {strings.TrimSpace(turn + customTitle), TitleRecord{Offset: at, Sum: sum, End: end}},
		"the pair, a blank line between":    {turn + customTitle + "\r\n" + agentName, TitleRecord{Offset: at, Sum: sum, End: end}},
		"the pair in CRLF":                  {crlf(turn + customTitle + agentName), TitleRecord{Offset: at + 1, Sum: sum, End: end + 1}},
		"the CRLF pair, cut in two":         {crlf(turn+customTitle) + padded(agentName), TitleRecord{Offset: next + 2, Sum: sum, After: end + 1}},
		"cut in two at a blank line":        {turn + customTitle + padded("\n"+agentName), TitleRecord{Offset: next + 1, Sum: sum, After: end}},
		"an agent-name alone, at the cut":   {turn + padded(agentName), TitleRecord{Offset: at, Sum: sum, After: at - 1}},
		"a custom-title at the cut":         {turn + padded(customTitle), TitleRecord{Offset: at, Sum: sum, End: end}},
	} {
		t.Run(name, func(t *testing.T) {
			var got TitleRecord
			in := rootedTranscript(t, []byte(tc.body))
			in.Record = &got
			if title, explicit, ok := NewClaude().ReadName(in); title != "One" || !explicit || !ok {
				t.Fatalf("ReadName = (%q, %v, %v)", title, explicit, ok)
			}
			if got.File == "" {
				t.Fatal("the record names no file")
			}
			got.File = ""
			if got != tc.want {
				t.Fatalf("record = %+v, want %+v", got, tc.want)
			}
		})
	}
}
