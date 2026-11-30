package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/skill"
)

// TestSkillAutoUpdaterStampsTheRunningVersionAtTheRealTargets pins what main
// wires into the TUI (R457): the user's home and the cwd's git root, stamped
// with this binary's version.
func TestSkillAutoUpdaterStampsTheRunningVersionAtTheRealTargets(t *testing.T) {
	home, repo := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o750); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	front := strings.TrimSuffix(skill.Stamped("v0.0.1"), skill.Body())
	stale := strings.Replace(front, skill.Hash(), skill.HashOf("old\n"), 1) + "old\n"
	path := skill.ProjectPath(repo, "claude")
	if err := skill.WriteFile(path, stale); err != nil {
		t.Fatal(err)
	}

	got := skillAutoUpdater()

	// t.TempDir may sit behind a symlink the cwd resolves; compare by file.
	if len(got.Updated) != 1 || len(got.Failed) != 0 {
		t.Fatalf("result = %+v, want the one project copy rewritten", got)
	}
	if b, _ := os.ReadFile(path); string(b) != skill.Stamped(buildVersion()) {
		t.Errorf("the project copy is not stamped with this binary's version:\n%s", b)
	}
}
