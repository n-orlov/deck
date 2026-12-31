package agent

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"testing"
)

const projectTestID = "7f1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"

// claudeFolder is Claude Code's own rule, spelled here apart from the product's.
func claudeFolder(cwd string) string {
	return regexp.MustCompile(`[^A-Za-z0-9]`).ReplaceAllString(cwd, "-")
}

// punctuatedCWDs are working directories Claude Code keeps in a folder that
// differs from the path with only its separators replaced (R553).
var punctuatedCWDs = []struct{ name, cwd, folder string }{
	{"dot", "/work/my.app", "-work-my-app"},
	{"underscore", "/work/my_app", "-work-my-app"},
	{"space", "/work/my app", "-work-my-app"},
	{"hidden directory", "/home/u/.claude", "-home-u--claude"},
}

// writeProjectTranscript writes a transcript with a chosen title and a reply
// into the project folder under the config root.
func writeProjectTranscript(t *testing.T, root, folder, title, reply string) string {
	t.Helper()
	dir := filepath.Join(root, "projects", folder)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, projectTestID+".jsonl")
	body := `{"type":"custom-title","customTitle":"` + title + `"}` + "\n" +
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"` + reply + `"}]}}` + "\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// wantClaudeTranscript checks that the lookup, the relaunch check, the name
// reading and the reply reading of a row in cwd all reach the transcript want.
func wantClaudeTranscript(t *testing.T, home, cwd, want, title, reply string) {
	t.Helper()
	claude := NewClaude()
	in := TranscriptInput{Home: home, CWD: cwd, ConversationID: projectTestID}
	if got, ok := claude.TranscriptPaths(in); !ok || got != want {
		t.Errorf("TranscriptPaths(%q) = %q, %v; want %q, true", cwd, got, ok, want)
	}
	if !claude.RelaunchTranscriptExists(in) {
		t.Errorf("RelaunchTranscriptExists(%q) = false, want true", cwd)
	}
	if claude.RelaunchFresh(in) {
		t.Errorf("RelaunchFresh(%q) = true, want false: the transcript is there", cwd)
	}
	name, explicit, ok := claude.ReadName(NameProbeInput{Home: home, CWD: cwd, ConversationID: projectTestID})
	if !ok || !explicit || name != title {
		t.Errorf("ReadName(%q) = %q, %v, %v; want %q, true, true", cwd, name, explicit, ok, title)
	}
	if got, err := claude.LastAssistantMessage(in); err != nil || got != reply {
		t.Errorf("LastAssistantMessage(%q) = %q, %v; want %q", cwd, got, err, reply)
	}
}

// R553: every character of the working directory outside [A-Za-z0-9] is "-" in
// the folder, for the transcript lookup, the relaunch check and the name
// reading alike.
func TestClaudeTranscriptFolderReplacesEveryPunctuation(t *testing.T) {
	for _, tc := range punctuatedCWDs {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			want := writeProjectTranscript(t, filepath.Join(home, ".claude"), tc.folder, "Kept name", "the reply")
			wantClaudeTranscript(t, home, tc.cwd, want, "Kept name", "the reply")
		})
	}
}

// R553: the name is read from the same folder under CLAUDE_CONFIG_DIR, while a
// relaunch of such a row does not look for the transcript at all.
func TestClaudeNameReadInConfigDirUsesTheSameFolder(t *testing.T) {
	root := t.TempDir()
	writeProjectTranscript(t, root, "-work-my-app", "Elsewhere", "the reply")
	env := map[string]string{"CLAUDE_CONFIG_DIR": root}
	name, _, ok := NewClaude().ReadName(NameProbeInput{Home: t.TempDir(), CWD: "/work/my.app", ConversationID: projectTestID, Env: env})
	if !ok || name != "Elsewhere" {
		t.Errorf("ReadName = %q, %v; want %q, true", name, ok, "Elsewhere")
	}
	in := TranscriptInput{Home: t.TempDir(), CWD: "/work/my.app", ConversationID: projectTestID, Env: env}
	if claude := NewClaude(); claude.RelaunchFresh(in) || claude.RelaunchTranscriptExists(in) {
		t.Error("a row with CLAUDE_CONFIG_DIR must resume without looking for its transcript")
	}
}

// R553: a working directory reached through a link is looked up in its own
// folder first, then in the folder of the directory it resolves to.
func TestClaudeTranscriptThroughALinkedWorkingDirectory(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "real.dir")
	link := filepath.Join(base, "the_link")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(link)
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	root := filepath.Join(home, ".claude")

	if !NewClaude().RelaunchFresh(TranscriptInput{Home: home, CWD: link, ConversationID: projectTestID}) {
		t.Error("RelaunchFresh = false, want true with no transcript in either folder")
	}
	behind := writeProjectTranscript(t, root, claudeFolder(resolved), "Behind the link", "from the target")
	wantClaudeTranscript(t, home, link, behind, "Behind the link", "from the target")

	own := writeProjectTranscript(t, root, claudeFolder(link), "Under the link", "from the link")
	wantClaudeTranscript(t, home, link, own, "Under the link", "from the link")
}

// R553: a working directory with none of the characters that changed keeps the
// folder it always had, and is looked for in that one place.
func TestClaudeTranscriptPlainWorkingDirectoryIsUnchanged(t *testing.T) {
	root := filepath.Join("/home/u", ".claude")
	got := claudeTranscriptCandidates(root, "/work/plain/dir2", projectTestID)
	want := []string{"/home/u/.claude/projects/-work-plain-dir2/" + projectTestID + ".jsonl"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("candidates = %q, want %q", got, want)
	}
}
