package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/skill"
)

// skillEnv is a temporary deck environment whose agent homes are controlled by
// the test: every agent override is cleared, then the homes asked for are made.
type skillEnv struct {
	env  []string
	home string
}

func newSkillEnv(t *testing.T) skillEnv {
	t.Helper()
	clearDeckProfile(t)
	env := tempDeckEnv(t)
	makeProfile(t, env, "default")
	for _, key := range []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME", "COPILOT_HOME"} {
		t.Setenv(key, "")
	}
	home := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "HOME="); ok {
			home = v
		}
	}
	return skillEnv{env: env, home: home}
}

func (e skillEnv) mkdir(t *testing.T, elems ...string) string {
	t.Helper()
	dir := filepath.Join(elems...)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func (e skillEnv) run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	return runWithEnv(t, e.env, append([]string{"-ctl", "install-skill"}, args...)...)
}

func parseSkillResults(t *testing.T, stdout string) map[string]ctlSkillResult {
	t.Helper()
	var list []ctlSkillResult
	if err := json.Unmarshal([]byte(stdout), &list); err != nil {
		t.Fatalf("stdout is not a JSON array of results: %v\n%s", err, stdout)
	}
	byAgent := map[string]ctlSkillResult{}
	for _, r := range list {
		byAgent[r.Agent] = r
	}
	if len(byAgent) != len(list) {
		t.Fatalf("an agent is reported twice: %s", stdout)
	}
	return byAgent
}

func assertSkillFile(t *testing.T, path string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("no skill at %s: %v", path, err)
	}
	if string(got) != skill.Stamped(buildVersion()) {
		t.Errorf("%s is not the stamped bundled skill", path)
	}
}

func assertNoFile(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err == nil {
		t.Errorf("%s exists, want nothing there", path)
	}
}

// R455: with no --agent the skill goes into the Claude and Codex homes that
// exist, and Pi and Copilot, whose homes do not, are skipped-no-home.
func TestInstallSkillDefaultInstallsIntoExistingHomesAndSkipsTheRest(t *testing.T) {
	e := newSkillEnv(t)
	e.mkdir(t, e.home, ".claude")
	e.mkdir(t, e.home, ".codex")
	code, stdout, stderr := e.run(t, "--json")
	if code != 0 || stderr != "" {
		t.Fatalf("exit=%d stderr=%q", code, stderr)
	}
	got := parseSkillResults(t, stdout)
	want := map[string]string{"claude": "installed", "codex": "installed", "pi": "skipped-no-home", "copilot": "skipped-no-home"}
	for agent, action := range want {
		if got[agent].Action != action {
			t.Errorf("%s: action %q, want %q", agent, got[agent].Action, action)
		}
	}
	assertSkillFile(t, filepath.Join(e.home, ".claude", "skills", "deck", "SKILL.md"))
	assertSkillFile(t, filepath.Join(e.home, ".codex", "skills", "deck", "SKILL.md"))
	assertNoFile(t, filepath.Join(e.home, ".pi"))
	assertNoFile(t, filepath.Join(e.home, ".copilot"))
}

// R455: Pi's home is ~/.pi/agent, so an existing ~/.pi alone is not a Pi home.
func TestInstallSkillPiHomeIsDotPiAgent(t *testing.T) {
	e := newSkillEnv(t)
	e.mkdir(t, e.home, ".pi")
	_, stdout, _ := e.run(t, "--json")
	if got := parseSkillResults(t, stdout)["pi"].Action; got != "skipped-no-home" {
		t.Errorf("~/.pi without agent/: action %q, want skipped-no-home", got)
	}
	e.mkdir(t, e.home, ".pi", "agent")
	_, stdout, _ = e.run(t, "--json")
	r := parseSkillResults(t, stdout)["pi"]
	if r.Action != "installed" || r.Path != filepath.Join(e.home, ".pi", "agent", "skills", "deck", "SKILL.md") {
		t.Errorf("pi result %+v", r)
	}
	assertSkillFile(t, r.Path)
}

// R455: $CLAUDE_CONFIG_DIR, $CODEX_HOME and $COPILOT_HOME are honoured, and the
// default homes are left alone when the override is set.
func TestInstallSkillHonoursEnvironmentOverrides(t *testing.T) {
	e := newSkillEnv(t)
	e.mkdir(t, e.home, ".claude")
	claude := e.mkdir(t, t.TempDir(), "claude-cfg")
	codex := e.mkdir(t, t.TempDir(), "codex-cfg")
	copilot := e.mkdir(t, t.TempDir(), "copilot-cfg")
	t.Setenv("CLAUDE_CONFIG_DIR", claude)
	t.Setenv("CODEX_HOME", codex)
	t.Setenv("COPILOT_HOME", copilot)
	code, stdout, stderr := e.run(t, "--json")
	if code != 0 || stderr != "" {
		t.Fatalf("exit=%d stderr=%q", code, stderr)
	}
	got := parseSkillResults(t, stdout)
	for agent, home := range map[string]string{"claude": claude, "codex": codex, "copilot": copilot} {
		path := filepath.Join(home, "skills", "deck", "SKILL.md")
		if got[agent].Path != path || got[agent].Action != "installed" {
			t.Errorf("%s: %+v, want installed at %s", agent, got[agent], path)
		}
		assertSkillFile(t, path)
	}
	assertNoFile(t, filepath.Join(e.home, ".claude", "skills"))
	if got["pi"].Action != "skipped-no-home" {
		t.Errorf("pi: %+v", got["pi"])
	}
}

// R455: a named --agent whose home is missing is exit 1 (and the others named
// are still installed); --agent shell, and any unknown kind, is exit 2.
func TestInstallSkillNamedAgentWithoutHomeAndShellExitCodes(t *testing.T) {
	e := newSkillEnv(t)
	e.mkdir(t, e.home, ".claude")
	code, stdout, stderr := e.run(t, "--agent", "claude", "--agent", "copilot", "--json")
	if code != 1 || !strings.Contains(stderr, "copilot") {
		t.Errorf("exit=%d stderr=%q, want 1 naming copilot", code, stderr)
	}
	got := parseSkillResults(t, stdout)
	if got["claude"].Action != "installed" || got["copilot"].Action != "skipped-no-home" || len(got) != 2 {
		t.Errorf("results %v", got)
	}
	assertSkillFile(t, filepath.Join(e.home, ".claude", "skills", "deck", "SKILL.md"))
	for _, kind := range []string{"shell", "vim"} {
		code, stdout, _ := e.run(t, "--agent", kind)
		if code != 2 || stdout != "" {
			t.Errorf("--agent %s: exit=%d stdout=%q, want 2 and nothing on stdout", kind, code, stdout)
		}
	}
	if code, _, _ := e.run(t, "--agent"); code != 2 {
		t.Errorf("--agent with no value: exit=%d, want 2", code)
	}
}

// R455: --project DIR writes the four project files under DIR and nothing into
// the agent homes.
func TestInstallSkillProjectDirWritesFourFilesAndNothingIntoHomes(t *testing.T) {
	e := newSkillEnv(t)
	for _, h := range []string{".claude", ".codex", ".copilot"} {
		e.mkdir(t, e.home, h)
	}
	e.mkdir(t, e.home, ".pi", "agent")
	dir := t.TempDir()
	code, stdout, stderr := e.run(t, "--project", dir, "--json")
	if code != 0 || stderr != "" {
		t.Fatalf("exit=%d stderr=%q", code, stderr)
	}
	got := parseSkillResults(t, stdout)
	for agent, rel := range map[string]string{
		"claude": ".claude/skills/deck/SKILL.md", "codex": ".codex/skills/deck/SKILL.md",
		"pi": ".pi/skills/deck/SKILL.md", "copilot": ".github/skills/deck/SKILL.md",
	} {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if got[agent].Path != path || got[agent].Action != "installed" {
			t.Errorf("%s: %+v, want installed at %s", agent, got[agent], path)
		}
		assertSkillFile(t, path)
	}
	assertNoFile(t, filepath.Join(dir, ".agents"))
	for _, h := range []string{".claude", ".codex", ".copilot", ".pi/agent"} {
		if entries, _ := os.ReadDir(filepath.Join(e.home, filepath.FromSlash(h))); len(entries) != 0 {
			t.Errorf("home %s holds %d entries, want it untouched", h, len(entries))
		}
	}
	// --agent selects among the project targets.
	only := t.TempDir()
	if code, _, _ := e.run(t, "--project", only, "--agent", "pi"); code != 0 {
		t.Fatalf("--project --agent pi: exit %d", code)
	}
	assertSkillFile(t, filepath.Join(only, ".pi", "skills", "deck", "SKILL.md"))
	assertNoFile(t, filepath.Join(only, ".claude"))
}

// R455: --project with no DIR outside a git repository is exit 2 and writes
// nothing; a DIR that is not a directory is exit 2 too.
func TestInstallSkillProjectOutsideRepositoryIsUsageError(t *testing.T) {
	e := newSkillEnv(t)
	outside := t.TempDir()
	t.Chdir(outside)
	code, stdout, stderr := e.run(t, "--project")
	if code != 2 || stdout != "" || !strings.Contains(stderr, "git repository") {
		t.Errorf("exit=%d stdout=%q stderr=%q, want 2, nothing on stdout, a note about the repository", code, stdout, stderr)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("the directory holds %d entries, want none", len(entries))
	}
	if code, _, _ := e.run(t, "--project", filepath.Join(outside, "missing")); code != 2 {
		t.Errorf("--project of a missing DIR: exit=%d, want 2", code)
	}
}

// R455: bare --project from a directory two levels inside a repository writes
// the four files under the repository's root, nothing under the nested
// directory and nothing into the homes.
func TestInstallSkillBareProjectUsesTheGitRootFromANestedDirectory(t *testing.T) {
	e := newSkillEnv(t)
	for _, h := range []string{".claude", ".codex", ".copilot"} {
		e.mkdir(t, e.home, h)
	}
	root := t.TempDir()
	e.mkdir(t, root, ".git")
	nested := e.mkdir(t, root, "a", "b")
	t.Chdir(nested)
	code, stdout, stderr := e.run(t, "--project", "--json")
	if code != 0 || stderr != "" {
		t.Fatalf("exit=%d stderr=%q", code, stderr)
	}
	// The root is compared after symlink resolution: the working directory a
	// process reports may be the resolved form of the temp directory.
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	for agent, rel := range map[string]string{
		"claude": ".claude/skills/deck/SKILL.md", "codex": ".codex/skills/deck/SKILL.md",
		"pi": ".pi/skills/deck/SKILL.md", "copilot": ".github/skills/deck/SKILL.md",
	} {
		r := parseSkillResults(t, stdout)[agent]
		if r.Action != "installed" {
			t.Errorf("%s: %+v", agent, r)
		}
		resolved, _ := filepath.EvalSymlinks(r.Path)
		if want := filepath.Join(realRoot, filepath.FromSlash(rel)); resolved != want {
			t.Errorf("%s: path %s resolves to %s, want %s", agent, r.Path, resolved, want)
		}
		assertSkillFile(t, filepath.Join(root, filepath.FromSlash(rel)))
	}
	assertNoFile(t, filepath.Join(root, ".agents"))
	entries, _ := os.ReadDir(nested)
	if len(entries) != 0 {
		t.Errorf("the nested directory holds %d entries, want none", len(entries))
	}
	for _, h := range []string{".claude", ".codex", ".copilot"} {
		if entries, _ := os.ReadDir(filepath.Join(e.home, h)); len(entries) != 0 {
			t.Errorf("home %s holds %d entries, want it untouched", h, len(entries))
		}
	}
}

// R455: a repository root may be a worktree, whose `.git` is a file.
func TestSkillGitRootAcceptsADotGitFile(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: elsewhere\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(root, "x")
	if err := os.Mkdir(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, ok := skill.GitRoot(nested); !ok || got != root {
		t.Errorf("GitRoot = %q, %v, want %q", got, ok, root)
	}
}

// R455: the human report is one line per target, an existing identical copy is
// unchanged, and a different one is left untouched.
func TestInstallSkillHumanReportAndExistingCopies(t *testing.T) {
	e := newSkillEnv(t)
	e.mkdir(t, e.home, ".claude")
	code, stdout, _ := e.run(t, "--agent", "claude")
	path := filepath.Join(e.home, ".claude", "skills", "deck", "SKILL.md")
	if code != 0 || stdout != "installed\tclaude\t"+path+"\n" {
		t.Fatalf("exit=%d stdout=%q", code, stdout)
	}
	if _, stdout, _ = e.run(t, "--agent", "claude"); stdout != "unchanged\tclaude\t"+path+"\n" {
		t.Errorf("second run: %q", stdout)
	}
	if err := os.WriteFile(path, []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, stdout, _ = e.run(t, "--agent", "claude")
	if code != 8 || stdout != "refused-modified\tclaude\t"+path+"\n" {
		t.Errorf("modified copy: exit=%d stdout=%q", code, stdout)
	}
	if got, _ := os.ReadFile(path); string(got) != "mine\n" {
		t.Errorf("the modified copy was rewritten: %q", got)
	}
}

// R455: --print installs nothing even beside --agent and --project.
func TestInstallSkillPrintInstallsNothing(t *testing.T) {
	e := newSkillEnv(t)
	e.mkdir(t, e.home, ".claude")
	dir := t.TempDir()
	code, stdout, _ := e.run(t, "--print", "--agent", "claude", "--project", dir)
	if code != 0 || stdout != skill.Stamped(buildVersion()) {
		t.Fatalf("exit=%d, stdout is not the stamped skill", code)
	}
	assertNoFile(t, filepath.Join(dir, ".claude"))
	assertNoFile(t, filepath.Join(e.home, ".claude", "skills"))
}
