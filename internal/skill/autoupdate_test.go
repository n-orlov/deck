package skill

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func noEnv(string) string { return "" }

func staleCopy() string {
	front := strings.TrimSuffix(Stamped("v0.0.1"), Body())
	old := "An older body.\n"
	return strings.Replace(front, Hash(), HashOf(old), 1) + old
}

func put(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAutoUpdateOnlyRewritesUnmodifiedStaleCopies(t *testing.T) {
	user, repo := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o750); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(repo, "a", "b")
	if err := os.MkdirAll(sub, 0o750); err != nil {
		t.Fatal(err)
	}
	global := GlobalPath(Home("claude", user, noEnv))
	project := ProjectPath(repo, "pi")
	current := Stamped("v0.0.1")
	edited := current + "mine\n"
	put(t, global, staleCopy())
	put(t, project, edited)
	put(t, ProjectPath(repo, "codex"), current)

	got := AutoUpdate(AutoUpdateOptions{Version: "v2", User: user, Getenv: noEnv, Cwd: sub})

	if len(got.Updated) != 1 || got.Updated[0] != global || len(got.Failed) != 0 {
		t.Fatalf("result = %+v, want only the user-global copy rewritten", got)
	}
	if b, _ := os.ReadFile(global); string(b) != Stamped("v2") {
		t.Errorf("the stale copy is not the bundled skill stamped v2:\n%s", b)
	}
	if b, _ := os.ReadFile(project); string(b) != edited {
		t.Error("a modified project copy was touched")
	}
	if b, _ := os.ReadFile(ProjectPath(repo, "codex")); string(b) != current {
		t.Error("a copy whose body is current was rewritten")
	}
	if _, err := os.Stat(ProjectPath(repo, "claude")); !os.IsNotExist(err) {
		t.Error("an absent copy was created")
	}
}

func TestAutoUpdateOutsideARepositoryLooksOnlyAtTheUserGlobalTargets(t *testing.T) {
	user, cwd := t.TempDir(), t.TempDir()
	put(t, filepath.Join(cwd, ".claude", "skills", "deck", "SKILL.md"), staleCopy())

	got := AutoUpdate(AutoUpdateOptions{Version: "v2", User: user, Getenv: noEnv, Cwd: cwd})

	if !got.Empty() {
		t.Errorf("result = %+v, want nothing outside a git repository", got)
	}
	if b, _ := os.ReadFile(filepath.Join(cwd, ".claude", "skills", "deck", "SKILL.md")); string(b) != staleCopy() {
		t.Error("a copy outside the git root was rewritten")
	}
}

func TestAutoUpdateCountsASharedPathOnce(t *testing.T) {
	user := t.TempDir()
	if err := os.Mkdir(filepath.Join(user, ".git"), 0o750); err != nil {
		t.Fatal(err)
	}
	put(t, GlobalPath(Home("claude", user, noEnv)), staleCopy())

	got := AutoUpdate(AutoUpdateOptions{Version: "v2", User: user, Getenv: noEnv, Cwd: user})

	if len(got.Updated) != 1 {
		t.Errorf("updated = %v, want the one file once", got.Updated)
	}
}
