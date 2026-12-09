package features

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	killNamedSessionRe   = regexp.MustCompile(`deck client "[^"]+" kills session "([^"]+)"`)
	resumeNamedSessionRe = regexp.MustCompile(`deck client "[^"]+" presses r on session "([^"]+)"`)
)

// resumesWithoutStoppedRow returns every step that presses r on a session an
// earlier step killed through the client with no step in between waiting for
// that row to read stopped on screen. The database reads stopped before the
// client has reloaded its rows, and r on a row the client still shows running
// resumes nothing.
func resumesWithoutStoppedRow(steps []string) []string {
	var violations []string
	for i, step := range steps {
		kill := killNamedSessionRe.FindStringSubmatch(step)
		if kill == nil {
			continue
		}
		waited := fmt.Sprintf(`screen contains "%s stopped"`, kill[1])
		for _, later := range steps[i+1:] {
			if strings.Contains(later, waited) {
				break
			}
			if resume := resumeNamedSessionRe.FindStringSubmatch(later); resume != nil && resume[1] == kill[1] {
				violations = append(violations, later)
				break
			}
		}
	}
	return violations
}

// TestResumeAfterAKillWaitsForTheStoppedRow applies resumesWithoutStoppedRow
// to every scenario in the features directory, and checks the rule itself on
// scenarios of its own.
func TestResumeAfterAKillWaitsForTheStoppedRow(t *testing.T) {
	waitsFirst := []string{
		`When deck client "A" kills session "one"`,
		`And deck client "A" screen contains "one stopped"`,
		`When deck client "A" presses r on session "one"`,
	}
	if got := resumesWithoutStoppedRow(waitsFirst); len(got) != 0 {
		t.Errorf("a resume after the stopped row is on screen is flagged: %v", got)
	}
	hurries := []string{
		`When deck client "A" kills session "two"`,
		`Then the state database session "two" is "stopped" from "user" with killed_by_user=1`,
		`When deck client "A" presses r on session "two"`,
	}
	if got := resumesWithoutStoppedRow(hurries); len(got) != 1 {
		t.Errorf("a resume straight after the kill is not flagged: %v", got)
	}
	otherRow := []string{
		`When deck client "A" kills session "three"`,
		`And deck client "A" screen contains "four stopped"`,
		`When deck client "A" presses r on session "three"`,
	}
	if got := resumesWithoutStoppedRow(otherRow); len(got) != 1 {
		t.Errorf("another row's stopped wait excuses the resume: %v", got)
	}
	unrelatedResume := []string{
		`When deck client "A" kills session "five"`,
		`When deck client "A" presses r on session "six"`,
	}
	if got := resumesWithoutStoppedRow(unrelatedResume); len(got) != 0 {
		t.Errorf("a resume of a session nobody killed is flagged: %v", got)
	}

	paths, err := filepath.Glob("*.feature")
	if err != nil || len(paths) == 0 {
		t.Fatalf("no feature files: %v", err)
	}
	for _, path := range paths {
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		steps := map[string][]string{}
		block := ""
		for _, line := range strings.Split(string(source), "\n") {
			trimmed := strings.TrimSpace(line)
			if name, ok := featureBlockName(trimmed); ok {
				block = name
			} else if featureStepKeywordRe.MatchString(trimmed) {
				steps[block] = append(steps[block], trimmed)
			}
		}
		for scenario, list := range steps {
			for _, step := range resumesWithoutStoppedRow(list) {
				t.Errorf("%s: scenario %q: %s", path, scenario, step)
			}
		}
	}
}
