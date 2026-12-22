package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/skill"
)

// oldStampedSkill is a copy an older deck wrote: its own body, stamped with the
// sha256 of that body.
func oldStampedSkill() string {
	body := "\n# deck (an older body)\n\nUse deck -ctl list.\n"
	return "---\n" + skill.Frontmatter() + "metadata:\n  deck_version: v0.0.1\n  deck_hash: " +
		skill.HashOf(body) + "\n---\n" + body
}

// topLevelStampedSkill is oldStampedSkill with its deck_hash moved out of the
// metadata block to the top level of the frontmatter: the hash still matches the
// body, but it is not where deck stamps, so the copy counts as modified.
func topLevelStampedSkill() string {
	body := "\n# deck (an older body)\n\nUse deck -ctl list.\n"
	return "---\n" + skill.Frontmatter() + "deck_hash: " + skill.HashOf(body) +
		"\nmetadata:\n  deck_version: v0.0.1\n---\n" + body
}

// skillAt installs the skill for claude and returns its path and the env.
func installedClaudeSkill(t *testing.T) (skillEnv, string) {
	t.Helper()
	e := newSkillEnv(t)
	e.mkdir(t, e.home, ".claude")
	if code, _, stderr := e.run(t, "--agent", "claude"); code != 0 {
		t.Fatalf("install: exit=%d %s", code, stderr)
	}
	return e, filepath.Join(e.home, ".claude", "skills", "deck", "SKILL.md")
}

func writeSkill(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil { //nolint:gosec // G703: a path under the test's temporary home
		t.Fatal(err)
	}
}

func assertFileIs(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Errorf("%s = %q (%v), want %q", path, got, err, want)
	}
}

func skillAction(stdout string) string {
	return strings.SplitN(stdout, "\t", 2)[0]
}

// R456: re-running over an identical copy reports unchanged and leaves the file
// byte-identical (even its mtime is not touched).
func TestInstallSkillIdenticalCopyIsUnchangedAndNotRewritten(t *testing.T) {
	e, path := installedClaudeSkill(t)
	before, _ := os.Stat(path)
	code, stdout, _ := e.run(t, "--agent", "claude")
	if code != 0 || skillAction(stdout) != "unchanged" {
		t.Fatalf("exit=%d stdout=%q", code, stdout)
	}
	assertSkillFile(t, path)
	if after, _ := os.Stat(path); !after.ModTime().Equal(before.ModTime()) {
		t.Errorf("an identical copy was rewritten")
	}
}

// R456: a copy stamped by an older body, whose body hash equals its own
// deck_hash, is replaced and reported updated.
func TestInstallSkillOlderStampedCopyIsUpdated(t *testing.T) {
	e, path := installedClaudeSkill(t)
	old := oldStampedSkill()
	if !skill.Unmodified(old) {
		t.Fatal("the fixture is not an unmodified older copy")
	}
	writeSkill(t, path, old)
	code, stdout, _ := e.run(t, "--agent", "claude")
	if code != 0 || skillAction(stdout) != "updated" {
		t.Fatalf("exit=%d stdout=%q", code, stdout)
	}
	assertSkillFile(t, path)
}

// R456: a hand-edited copy is refused-modified with exit 8 and untouched, and
// --force replaces it. The edit is to the body of a stamped copy, to a copy with
// no stamp, and to the stamp's own hash.
func TestInstallSkillModifiedCopyIsRefusedUntilForce(t *testing.T) {
	edits := map[string]string{
		"edited body":   strings.Replace(oldStampedSkill(), "older body", "my body", 1),
		"no stamp":      "# my own deck skill\n",
		"current+extra": skill.Stamped(buildVersion()) + "\nmy note\n",
		"stamp moved":   topLevelStampedSkill(),
	}
	for name, content := range edits {
		t.Run(name, func(t *testing.T) {
			e, path := installedClaudeSkill(t)
			writeSkill(t, path, content)
			code, stdout, _ := e.run(t, "--agent", "claude")
			if code != 8 || skillAction(stdout) != "refused-modified" {
				t.Fatalf("exit=%d stdout=%q", code, stdout)
			}
			assertFileIs(t, path, content)
			code, stdout, _ = e.run(t, "--agent", "claude", "--force")
			if code != 0 || skillAction(stdout) != "updated" {
				t.Fatalf("--force: exit=%d stdout=%q", code, stdout)
			}
			assertSkillFile(t, path)
		})
	}
}

// R456: --check exits 8 for a stale copy and for a modified copy, 0 when current,
// and writes nothing in those three cases.
func TestInstallSkillCheckReportsWithoutWriting(t *testing.T) {
	cases := []struct {
		name, content, action string
		code                  int
	}{
		{"current", skill.Stamped(buildVersion()), "unchanged", 0},
		{"stale", oldStampedSkill(), "stale", 8},
		{"modified", "# mine\n", "refused-modified", 8},
		{"stamp moved", topLevelStampedSkill(), "refused-modified", 8},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e, path := installedClaudeSkill(t)
			writeSkill(t, path, c.content)
			before, _ := os.Stat(path)
			code, stdout, _ := e.run(t, "--agent", "claude", "--check")
			if code != c.code || skillAction(stdout) != c.action {
				t.Fatalf("exit=%d stdout=%q, want exit %d %s", code, stdout, c.code, c.action)
			}
			assertFileIs(t, path, c.content)
			if after, _ := os.Stat(path); !after.ModTime().Equal(before.ModTime()) {
				t.Errorf("--check touched the file")
			}
			entries, _ := os.ReadDir(filepath.Dir(path))
			if len(entries) != 1 {
				t.Errorf("--check left %d entries beside SKILL.md", len(entries)-1)
			}
		})
	}
}

// R456: --check creates nothing for an absent copy, even with --force.
func TestInstallSkillCheckCreatesNothing(t *testing.T) {
	e := newSkillEnv(t)
	e.mkdir(t, e.home, ".claude")
	for _, args := range [][]string{{"--check"}, {"--check", "--force"}} {
		code, stdout, _ := e.run(t, append([]string{"--agent", "claude"}, args...)...)
		if code != 0 || skillAction(stdout) != "absent" {
			t.Errorf("%v: exit=%d stdout=%q", args, code, stdout)
		}
		assertNoFile(t, filepath.Join(e.home, ".claude", "skills"))
	}
}

// R456: --force over a stale copy and over an identical one.
func TestInstallSkillForceKeepsCurrentCopyUnchanged(t *testing.T) {
	e, path := installedClaudeSkill(t)
	if code, stdout, _ := e.run(t, "--agent", "claude", "--force"); code != 0 || skillAction(stdout) != "unchanged" {
		t.Errorf("exit=%d stdout=%q", code, stdout)
	}
	writeSkill(t, path, oldStampedSkill())
	if code, stdout, _ := e.run(t, "--agent", "claude", "--force", "--json"); code != 0 || !strings.Contains(stdout, `"action":"updated"`) {
		t.Errorf("exit=%d stdout=%q", code, stdout)
	}
}

// R456: a stamp that names the bundled body but an older deck version is stale,
// and the update refreshes the stamp.
func TestInstallSkillSameBodyOlderVersionIsUpdated(t *testing.T) {
	e, path := installedClaudeSkill(t)
	writeSkill(t, path, strings.Replace(skill.Stamped(buildVersion()), "deck_version: "+buildVersion(), "deck_version: v0.0.1", 1))
	code, stdout, _ := e.run(t, "--agent", "claude")
	if code != 0 || skillAction(stdout) != "updated" {
		t.Fatalf("exit=%d stdout=%q", code, stdout)
	}
	assertSkillFile(t, path)
}

// R456: the new options are known to the parser.
func TestInstallSkillParsesForceAndCheck(t *testing.T) {
	a, err := parseCtlInstallSkillArgs([]string{"--force", "--check"})
	if err != nil || !a.force || !a.check {
		t.Errorf("%+v %v", a, err)
	}
}

// R456: the exit never depends on the order of the targets: a failure (a named
// agent without a home, exit 1) outranks a stale copy (exit 8), whichever agent
// is named first.
func TestInstallSkillExitIsIndependentOfAgentOrder(t *testing.T) {
	for _, order := range [][]string{{"claude", "copilot"}, {"copilot", "claude"}} {
		for _, mode := range [][]string{{"--check"}, {}} {
			e, path := installedClaudeSkill(t)
			writeSkill(t, path, oldStampedSkill())
			args := append([]string{"--agent", order[0], "--agent", order[1]}, mode...)
			if code, stdout, _ := e.run(t, args...); code != 1 {
				t.Errorf("%v: exit=%d stdout=%q, want 1", args, code, stdout)
			}
		}
	}
}
