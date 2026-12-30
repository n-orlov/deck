package repocheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// docsonly_test.go pins the docs-only rule: a push to main that changes only
// PRDs since the last fully tested commit skips the heavy stages, and nothing
// else does.

// TestDocsOnlyScript runs the real ci/docs-only.sh against commits of a
// scratch repository.
func TestDocsOnlyScript(t *testing.T) {
	root, err := repositoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(root, "ci", "docs-only.sh")
	repo := t.TempDir()
	env := append(os.Environ(), "HOME="+t.TempDir(), "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Env = repo, env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name, text string) {
		t.Helper()
		path := filepath.Join(repo, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	commit := func() string {
		t.Helper()
		git("add", "-A")
		git("commit", "--quiet", "--allow-empty", "-m", "c")
		return git("rev-parse", "HEAD")
	}
	git("init", "--quiet", "-b", "main")
	write("main.go", "package main\n")
	write("notes.md", "a note long enough for git to see a rename\n")
	write("prds/a.md", "a\n")
	base := commit()

	for name, c := range map[string]struct {
		change func()
		tested string
		want   bool
	}{
		"a PRD added":                 {func() { write("prds/b.md", "b\n") }, base, true},
		"a PRD in a directory":        {func() { write("prds/x/b.md", "b\n") }, base, true},
		"a PRD edited over 2 commits": {func() { write("prds/a.md", "1\n"); commit(); write("prds/a.md", "2\n") }, base, true},
		"a PRD deleted":               {func() { git("rm", "--quiet", "prds/a.md") }, base, true},
		"a trailing newline":          {func() { write("prds/b.md", "b\n") }, base + "\n", true},
		"code":                        {func() { write("main.go", "package x\n") }, base, false},
		"code in an earlier commit":   {func() { write("main.go", "package x\n"); commit(); write("prds/b.md", "b\n") }, base, false},
		"code and a PRD":              {func() { write("main.go", "package x\n"); write("prds/b.md", "b\n") }, base, false},
		"docs":                        {func() { write("docs/ci.md", "d\n") }, base, false},
		"Go code under prds":          {func() { write("prds/x_test.go", "package prds\n") }, base, false},
		"another prds directory":      {func() { write("cmd/prds/a.md", "a\n") }, base, false},
		"a file moved into prds":      {func() { git("mv", "notes.md", "prds/notes.md") }, base, false},
		"nothing":                     {func() {}, base, false},
		"no tested commit":            {func() { write("prds/b.md", "b\n") }, "", false},
		"a branch name":               {func() { write("prds/b.md", "b\n") }, "main", false},
		"a short sha":                 {func() { write("prds/b.md", "b\n") }, base[:12], false},
		"an unknown commit":           {func() { write("prds/b.md", "b\n") }, strings.Repeat("a", 40), false},
	} {
		t.Run(name, func(t *testing.T) {
			git("checkout", "--quiet", "-B", "work", base)
			c.change()
			commit()
			checkDocsOnly(t, script, repo, env, c.tested, c.want)
		})
	}

	t.Run("a tested commit off this history", func(t *testing.T) {
		git("checkout", "--quiet", "-B", "side", base)
		write("prds/side.md", "s\n")
		side := commit()
		git("checkout", "--quiet", "-B", "work", base)
		write("prds/b.md", "b\n")
		commit()
		checkDocsOnly(t, script, repo, env, side, false)
	})
	t.Run("no file", func(t *testing.T) {
		cmd := exec.Command(script, filepath.Join(t.TempDir(), "missing"))
		cmd.Dir, cmd.Env = repo, env
		if out, err := cmd.CombinedOutput(); err == nil {
			t.Errorf("a missing tested commit counts as docs-only:\n%s", out)
		}
	})
}

// checkDocsOnly runs the script in repo with tested as the previous build's
// commit and compares its verdict.
func checkDocsOnly(t *testing.T, script, repo string, env []string, tested string, want bool) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "tested-commit.txt")
	if err := os.WriteFile(file, []byte(tested), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(script, file)
	cmd.Dir, cmd.Env = repo, env
	out, err := cmd.CombinedOutput()
	if got := err == nil; got != want {
		t.Errorf("docs-only = %v, want %v\n%s", got, want, out)
	}
}

// TestJenkinsfileDocsOnlyNeverSkips pins the pipeline's side: which builds can
// never skip, and that a build which skipped is no release candidate.
func TestJenkinsfileDocsOnlyNeverSkips(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile")
	has := func(where, body string, wants ...string) {
		t.Helper()
		for _, w := range wants {
			if !strings.Contains(body, w) {
				t.Errorf("%s lacks %q", where, w)
			}
		}
	}
	prep, _ := jenkinsStage(jf, "Prepare")
	has("Prepare (nightly and EXTENDED builds never skip)", prep, "env.DOCS_ONLY_BASE = nightly ? '' : docsOnlyBase()")

	base, ok := groovyFunc(jf, "docsOnlyBase")
	if !ok {
		t.Fatal("the Jenkinsfile has no docsOnlyBase helper")
	}
	has("docsOnlyBase", base,
		"if (env.BRANCH_NAME != 'main' || !onlyStages().isEmpty() || !startedByPush()) {",
		"if (previous == null || previous.result != 'SUCCESS') {",
		"specific('' + previous.number)",
		"ci/docs-only.sh docs-only/tested-commit.txt")

	push, ok := groovyFunc(jf, "startedByPush")
	if !ok {
		t.Fatal("the Jenkinsfile has no startedByPush helper")
	}
	has("startedByPush", push,
		"kind != 'jenkins.branch.BranchEventCause' && kind != 'jenkins.branch.BranchIndexingCause'",
		"return causes.size() > 0")
	if strings.Contains(push, "UserIdCause") || strings.Contains(push, "TimerTrigger") {
		t.Error("startedByPush accepts a build a person or the timer started")
	}

	scope, _ := groovyFunc(jf, "outOfScope")
	has("outOfScope", scope, "if (docsOnly()) {")
	merge, _ := jenkinsStage(jf, "Merge + Quality")
	has("Merge + Quality", merge, "} else if (docsOnly()) {")

	_, success, ok := strings.Cut(jf, "\n    success {")
	if !ok {
		t.Fatal("the Jenkinsfile has no post { success } block")
	}
	success, _, _ = strings.Cut(success, "\n    cleanup {")
	has("post { success }", success, "(docsOnly() ? env.DOCS_ONLY_BASE : env.DECK_CI_SHA)")
	_, guarded, ok := strings.Cut(success, "if (!docsOnly()) {")
	if !ok || strings.Count(success, "writeFile file: 'ci-results/release-candidate.json'") != 1 ||
		!strings.Contains(guarded, "writeFile file: 'ci-results/release-candidate.json'") {
		t.Error("a docs-only build can write ci-results/release-candidate.json")
	}
}
