package agent

import (
	"os"
	"path/filepath"
	"testing"
)

// TestClaudeHoldsConversation: the transcript is looked for under the config
// directory the agent would use (R572).
func TestClaudeHoldsConversation(t *testing.T) {
	const id = "6a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
	home, cwd := t.TempDir(), t.TempDir()
	put := func(root string) {
		t.Helper()
		dir := filepath.Join(root, "projects", ClaudeProjectDir(cwd))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	other := t.TempDir()
	put(other)
	put(filepath.Join(cwd, "relative"))
	for _, tc := range []struct {
		name, home, configDir, id string
		want                      bool
	}{
		{"nothing under home", home, "", id, false},
		{"config dir", home, other, id, true},
		{"config dir relative to the cwd", home, "relative", id, true},
		{"config dir without it", home, t.TempDir(), id, false},
		{"no home", "", "", id, false},
		{"unsafe id", home, other, "../x", false},
	} {
		in := TranscriptInput{Home: tc.home, CWD: cwd, ConversationID: tc.id, Env: map[string]string{claudeConfigDirKey: tc.configDir}}
		if got := (Claude{}).HoldsConversation(in); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
	put(filepath.Join(home, ".claude"))
	if !(Claude{}).HoldsConversation(TranscriptInput{Home: home, CWD: cwd, ConversationID: id}) {
		t.Error("a transcript under $HOME/.claude is not found")
	}
}
