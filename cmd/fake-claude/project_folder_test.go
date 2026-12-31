package main

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// R553: the fake writes to the folder Claude Code would: every character of the
// working directory outside [A-Za-z0-9] is "-", and a link is resolved, as a
// process started there sees the directory it resolves to.
func TestTranscriptPathWritesToClaudesFolder(t *testing.T) {
	const home = "/home/u"
	at := func(cwd string) string {
		t.Helper()
		path, err := transcriptPath(testGetenv(home), func() (string, error) { return cwd, nil }, firstUUID)
		if err != nil {
			t.Fatal(err)
		}
		return path
	}
	want := filepath.Join(home, ".claude", "projects", "-work-my-app-v2-x", firstUUID+".jsonl")
	if got := at("/work/my.app_v2 x"); got != want {
		t.Errorf("transcriptPath = %q, want %q", got, want)
	}

	base := t.TempDir()
	target := filepath.Join(base, "real")
	link := filepath.Join(base, "link")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	folder := regexp.MustCompile(`[^A-Za-z0-9]`).ReplaceAllString(resolved, "-")
	if got, want := at(link), filepath.Join(home, ".claude", "projects", folder, firstUUID+".jsonl"); got != want {
		t.Errorf("transcriptPath through a link = %q, want %q", got, want)
	}
}
