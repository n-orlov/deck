package main

import (
	"os"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/skill"
)

// R502.3: a plain install-skill refuses, and leaves byte for byte, a copy whose
// frontmatter has an added key or a changed description.
func TestInstallSkillRefusesEditedFrontmatter(t *testing.T) {
	current := skill.Stamped(buildVersion())
	edits := map[string][2]string{
		"added key":           {"name: deck\n", "name: deck\nallowed-tools: Bash\n"},
		"changed description": {"description: Start,", "description: Never start,"},
	}
	for name, edit := range edits {
		for release, installed := range map[string]string{"current": current, "older body": oldStampedSkill()} {
			t.Run(name+", "+release, func(t *testing.T) {
				content := strings.Replace(installed, edit[0], edit[1], 1)
				if content == installed {
					t.Fatal("the edit did not apply")
				}
				e, path := installedClaudeSkill(t)
				writeSkill(t, path, content)
				code, stdout, _ := e.run(t, "--agent", "claude")
				if code != 8 || skillAction(stdout) != "refused-modified" {
					t.Fatalf("exit=%d stdout=%q", code, stdout)
				}
				assertFileIs(t, path, content)
			})
		}
	}
}

// R502.3: an unedited copy as v0.2.31 installed it is still updated.
func TestInstallSkillUpdatesAnUneditedV0231Copy(t *testing.T) {
	old, err := os.ReadFile("../../internal/skill/testdata/installed-v0.2.31.md")
	if err != nil {
		t.Fatal(err)
	}
	e, path := installedClaudeSkill(t)
	writeSkill(t, path, string(old))
	code, stdout, _ := e.run(t, "--agent", "claude")
	if code != 0 || skillAction(stdout) != "updated" {
		t.Fatalf("exit=%d stdout=%q", code, stdout)
	}
	assertSkillFile(t, path)
}
