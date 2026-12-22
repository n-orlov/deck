package skill

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// link makes name a symlink to target, creating name's parent directory.
func link(t *testing.T, target, name string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, name); err != nil {
		t.Fatal(err)
	}
}

func repoDir(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o750); err != nil {
		t.Fatal(err)
	}
	return repo
}

// R502.4: a stale project copy behind a symlink at any of the three directory
// levels is left alone and reported with the link's path.
func TestAutoUpdateRefusesAProjectCopyBehindASymlinkedDirectory(t *testing.T) {
	for _, level := range []string{".claude", ".claude/skills", ".claude/skills/deck"} {
		t.Run(level, func(t *testing.T) {
			repo, outside := repoDir(t), t.TempDir()
			rest, err := filepath.Rel(level, ".claude/skills/deck/SKILL.md")
			if err != nil {
				t.Fatal(err)
			}
			victim := filepath.Join(outside, rest)
			put(t, victim, staleCopy())
			planted := filepath.Join(repo, filepath.FromSlash(level))
			link(t, outside, planted)
			put(t, ProjectPath(repo, "codex"), staleCopy())

			got := AutoUpdate(AutoUpdateOptions{Version: "v2", User: t.TempDir(), Getenv: noEnv, Cwd: repo})

			if len(got.Failed) != 1 || got.Failed[0].Path != ProjectPath(repo, "claude") ||
				!strings.Contains(got.Failed[0].Err.Error(), planted+" is a symlink") {
				t.Errorf("failed = %+v, want the claude copy refused naming %s", got.Failed, planted)
			}
			if len(got.Updated) != 1 || got.Updated[0] != ProjectPath(repo, "codex") {
				t.Errorf("updated = %v, want only the codex copy, whose path holds no link", got.Updated)
			}
			if b, _ := os.ReadFile(victim); string(b) != staleCopy() {
				t.Errorf("the file at the link's target was written:\n%s", b)
			}
			if entries, _ := os.ReadDir(filepath.Dir(victim)); len(entries) != 1 {
				t.Errorf("the link's target holds %d entries, want the one copy", len(entries))
			}
		})
	}
}

// R502.4: a link with nothing to rewrite behind it is no failure.
func TestAutoUpdateSaysNothingAboutASymlinkWithNoStaleCopyBehindIt(t *testing.T) {
	repo, outside := repoDir(t), t.TempDir()
	link(t, outside, filepath.Join(repo, ".claude"))
	put(t, filepath.Join(outside, "skills", "deck", "SKILL.md"), Stamped("v1"))
	link(t, filepath.Join(outside, "nowhere"), filepath.Join(repo, ".codex"))

	got := AutoUpdate(AutoUpdateOptions{Version: "v2", User: t.TempDir(), Getenv: noEnv, Cwd: repo})

	if !got.Empty() {
		t.Errorf("result = %+v, want nothing", got)
	}
}

// R502.4: a user-global copy under a symlinked home directory, or a symlinked
// agent home, is still rewritten, also when the home is itself a repository and
// the same path is a project target.
func TestAutoUpdateStillRewritesAUserGlobalCopyThroughSymlinks(t *testing.T) {
	realHome, dotfiles := repoDir(t), t.TempDir()
	home := filepath.Join(t.TempDir(), "home")
	link(t, realHome, home)
	link(t, dotfiles, filepath.Join(realHome, ".claude"))
	put(t, filepath.Join(dotfiles, "skills", "deck", "SKILL.md"), staleCopy())
	put(t, GlobalPath(Home("codex", realHome, noEnv)), staleCopy())

	got := AutoUpdate(AutoUpdateOptions{Version: "v2", User: home, Getenv: noEnv, Cwd: home})

	if len(got.Failed) != 0 || len(got.Updated) != 2 {
		t.Fatalf("result = %+v, want both user-global copies rewritten", got)
	}
	for _, path := range []string{
		filepath.Join(dotfiles, "skills", "deck", "SKILL.md"),
		filepath.Join(realHome, ".codex", "skills", "deck", "SKILL.md"),
	} {
		if b, _ := os.ReadFile(path); string(b) != Stamped("v2") {
			t.Errorf("%s was not rewritten:\n%s", path, b)
		}
	}
}
