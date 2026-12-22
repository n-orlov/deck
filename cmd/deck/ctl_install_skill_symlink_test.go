package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// treeOf is every path under dir, with the content of each file.
func treeOf(t *testing.T, dir string) []string {
	t.Helper()
	var tree []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		entry := strings.TrimPrefix(path, dir)
		if d.Type().IsRegular() {
			b, err := os.ReadFile(path) //nolint:gosec // G304: a file under the test's temporary directory
			if err != nil {
				return err
			}
			entry += "=" + string(b)
		}
		tree = append(tree, entry)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func symlink(t *testing.T, target, name string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, name); err != nil {
		t.Fatal(err)
	}
}

// refusedThroughALink runs install-skill and wants exit 1, a message naming
// planted, no result, and neither outside nor repo changed.
func refusedThroughALink(t *testing.T, e skillEnv, planted, repo, outside string, args ...string) {
	t.Helper()
	wantOutside, wantRepo := treeOf(t, outside), treeOf(t, repo)
	code, stdout, stderr := e.run(t, args...)
	if code != 1 || !strings.Contains(stderr, planted+" is a symlink") || !strings.Contains(stderr, "nothing written") {
		t.Errorf("%v: exit=%d stderr=%q, want 1 naming %s", args, code, stderr, planted)
	}
	if want := map[bool]string{true: "[]\n"}[slices.Contains(args, "--json")]; stdout != want {
		t.Errorf("%v: stdout=%q, want %q", args, stdout, want)
	}
	if got := treeOf(t, outside); !slices.Equal(got, wantOutside) {
		t.Errorf("%v: the link's target changed: %q, want %q", args, got, wantOutside)
	}
	if got := treeOf(t, repo); !slices.Equal(got, wantRepo) {
		t.Errorf("%v: the repository changed: %q, want %q", args, got, wantRepo)
	}
}

// R502.4: a symlink at any directory level between the repository root and
// SKILL.md refuses the whole --project install, for every agent directory.
func TestInstallSkillProjectRefusesASymlinkedDirectoryAtEveryLevel(t *testing.T) {
	dirs := map[string]string{"claude": ".claude", "codex": ".codex", "pi": ".pi", "copilot": ".github"}
	for agent, dir := range dirs {
		for _, level := range []string{dir, dir + "/skills", dir + "/skills/deck"} {
			t.Run(level, func(t *testing.T) {
				e := newSkillEnv(t)
				repo, outside := t.TempDir(), t.TempDir()
				planted := filepath.Join(repo, filepath.FromSlash(level))
				symlink(t, outside, planted)

				refusedThroughALink(t, e, planted, repo, outside, "--project", repo)
				refusedThroughALink(t, e, planted, repo, outside, "--project", repo, "--agent", agent, "--force", "--json")
				refusedThroughALink(t, e, planted, repo, outside, "--project", repo, "--check")

				// A stale copy already behind the link is not replaced either.
				rest, err := filepath.Rel(level, dir+"/skills/deck/SKILL.md")
				if err != nil {
					t.Fatal(err)
				}
				e.mkdir(t, filepath.Dir(filepath.Join(outside, rest)))
				writeSkill(t, filepath.Join(outside, rest), oldStampedSkill())
				refusedThroughALink(t, e, planted, repo, outside, "--project", repo, "--agent", agent)
			})
		}
	}
}

// R502.4: the bare --project of a repository that holds a dangling link is
// refused too, and --agent still installs a target with no link on its path.
func TestInstallSkillProjectDanglingLinkAndUnaffectedAgent(t *testing.T) {
	e := newSkillEnv(t)
	repo, outside := t.TempDir(), t.TempDir()
	e.mkdir(t, repo, ".git")
	planted := filepath.Join(repo, ".codex")
	symlink(t, filepath.Join(outside, "missing"), planted)
	t.Chdir(repo)

	refusedThroughALink(t, e, planted, repo, outside, "--project")
	if code, _, stderr := e.run(t, "--project", "--agent", "claude"); code != 0 {
		t.Fatalf("--agent claude: exit=%d %s", code, stderr)
	}
	assertSkillFile(t, filepath.Join(repo, ".claude", "skills", "deck", "SKILL.md"))
}

// R502.4: a repository named through a symlink is the user's own path.
func TestInstallSkillProjectDirMayItselfBeASymlink(t *testing.T) {
	e := newSkillEnv(t)
	repo := t.TempDir()
	named := filepath.Join(t.TempDir(), "repo")
	symlink(t, repo, named)
	if code, _, stderr := e.run(t, "--project", named, "--agent", "claude"); code != 0 {
		t.Fatalf("exit=%d %s", code, stderr)
	}
	assertSkillFile(t, filepath.Join(repo, ".claude", "skills", "deck", "SKILL.md"))
}

// R502.4: a user-global copy under a symlinked home directory, or a symlinked
// agent home or skills directory, installs as before.
func TestInstallSkillUserGlobalThroughSymlinkedHomeStillInstalls(t *testing.T) {
	e := newSkillEnv(t)
	realHome, dotfiles, skills := t.TempDir(), t.TempDir(), t.TempDir()
	home := filepath.Join(t.TempDir(), "home")
	symlink(t, realHome, home)
	symlink(t, dotfiles, filepath.Join(realHome, ".claude"))
	symlink(t, skills, filepath.Join(realHome, ".codex", "skills"))
	e.env = append(e.env, "HOME="+home)

	code, stdout, stderr := e.run(t, "--json")

	if code != 0 || stderr != "" {
		t.Fatalf("exit=%d stderr=%q", code, stderr)
	}
	got := parseSkillResults(t, stdout)
	for _, agent := range []string{"claude", "codex"} {
		if got[agent].Action != "installed" {
			t.Errorf("%s: %+v, want installed", agent, got[agent])
		}
	}
	assertSkillFile(t, filepath.Join(dotfiles, "skills", "deck", "SKILL.md"))
	assertSkillFile(t, filepath.Join(skills, "deck", "SKILL.md"))
}
