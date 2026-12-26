package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/skill"
)

// R518.4: install-skill reads an existing SKILL.md only when it is a regular
// file of at most 1 MiB. Anything else is exit 1 at once, and is not written,
// also with --force.
func TestInstallSkillDoesNotReadOrWriteAnythingButASmallRegularFile(t *testing.T) {
	// A stale, unmodified copy larger than 1 MiB: one an unbounded read would
	// take and replace.
	front := strings.TrimSuffix(skill.Stamped("v0.0.1"), skill.Body())
	old := strings.Repeat("An older body.\n", 1<<17)
	oversized := strings.Replace(front, skill.Hash(), skill.HashOf(old), 1) + old
	plants := map[string]func(t *testing.T, path string){
		"link to /dev/zero": func(t *testing.T, path string) { symlink(t, "/dev/zero", path) },
		"fifo with no writer": func(t *testing.T, path string) {
			if err := syscall.Mkfifo(path, 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"oversized file": func(t *testing.T, path string) { writeSkill(t, path, oversized) },
	}
	for name, plant := range plants {
		t.Run(name, func(t *testing.T) {
			// A panic, so that an endless read does not go on eating memory.
			watchdog := time.AfterFunc(10*time.Second, func() { panic(t.Name() + ": install-skill did not return") })
			defer watchdog.Stop()
			e, repo := newSkillEnv(t), t.TempDir()
			global := filepath.Join(e.home, ".claude", "skills", "deck", "SKILL.md")
			project := filepath.Join(repo, ".claude", "skills", "deck", "SKILL.md")
			for path, args := range map[string][]string{
				global:  {"--agent", "claude"},
				project: {"--agent", "claude", "--project", repo},
			} {
				e.mkdir(t, filepath.Dir(path))
				plant(t, path)
				before := lstatFile(t, path)
				for _, extra := range [][]string{nil, {"--force"}, {"--check"}} {
					all := append(append([]string{}, args...), extra...)
					code, stdout, stderr := e.run(t, all...)
					if code != 1 || stdout != "" || !strings.Contains(stderr, "cannot read "+path) {
						t.Errorf("%v: exit=%d stdout=%q stderr=%q, want 1 and cannot read", all, code, stdout, stderr)
					}
					after := lstatFile(t, path)
					if !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
						t.Errorf("%v: %s was written", all, path)
					}
					if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
						t.Errorf("%v: %d entries beside it, want the one planted", all, len(entries))
					}
				}
			}
		})
	}
}

func lstatFile(t *testing.T, path string) fs.FileInfo {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info
}
