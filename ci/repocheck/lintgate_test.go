// lintgate_test.go is task 028's probe (R188): golangci-lint is a gate,
// not an advisory. It fails the moment the Lint stage stops running the
// linter before the suite, the two entry points (ci/lint.sh and
// ci/quality.sh) stop sharing one invocation, the quality gate is
// switched off, or gofmt/go vet/go mod tidy turn up in a second place.
package repocheck

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// shellLines returns the executable lines of a shell script: comments and
// blank lines dropped.
func shellLines(script string) []string {
	var out []string
	for _, l := range strings.Split(script, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			out = append(out, l)
		}
	}
	return out
}

func anyLineContains(lines []string, sub string) bool {
	for _, l := range lines {
		if strings.Contains(l, sub) {
			return true
		}
	}
	return false
}

// TestLintLaneRunsGolangciLintAndTheMergeGatesIt (rewritten for task 006,
// R474; formerly TestLintJobRunsGolangciLintBeforeTheSuite; the Gate pin
// rewritten again for task 007's fixed stage view -- covering node: the Gate
// map's unconditional Lint declaration): the Jenkinsfile's
// Lint lane runs ci/lint.sh as a self-contained branch of the one parallel
// map, ci/lint.sh runs the shared golangci-lint invocation, and a red lint
// fails the build twice over: its own catchError, and the merged quality
// gate in Merge + Quality, which re-runs the same golangci invocation.
func TestLintLaneRunsGolangciLintAndTheMergeGatesIt(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile")
	lint, ok := jenkinsStage(jf, "Lint")
	if !ok {
		t.Fatal("the Jenkinsfile has no Lint stage")
	}
	if !strings.Contains(lint, "ci/run.sh ci/lint.sh") {
		t.Error("the Lint stage does not run ci/run.sh ci/lint.sh")
	}
	gate, ok := jenkinsStage(jf, "Gate")
	if !ok || !strings.Contains(gate, "branches['Lint'] = whyLint ? skippedBranch('Lint', whyLint) : lintBranch()") {
		t.Error("Lint is not a declared branch of the Gate parallel map")
	}
	if !strings.Contains(lint, "catchError(buildResult: 'FAILURE'") {
		t.Error("a red Lint lane no longer fails the build")
	}
	merge, ok := jenkinsStage(jf, "Merge + Quality")
	if !ok || !strings.Contains(merge, `ci/run.sh ci/quality.sh "$DECK_CI_OUT"`) {
		t.Error("Merge + Quality does not run the quality gates (which re-run golangci-lint) on the merged union")
	}

	lintSh := shellLines(readRepoFile(t, "ci", "lint.sh"))
	if !anyLineContains(lintSh, "ci/golangci.sh") {
		t.Error("ci/lint.sh does not run ci/golangci.sh, so golangci-lint never gates the Lint stage")
	}
	if !strings.Contains(strings.Join(shellLines(readRepoFile(t, "ci", "golangci.sh")), "\n"), "golangci-lint run ./...") {
		t.Error("ci/golangci.sh does not run `golangci-lint run ./...` over the whole tree")
	}
}

// TestQualityGateRunsTheSameGolangciInvocation: ci/quality.json switches the
// golangci gate on, and ci/qualitycheck runs the very script ci/lint.sh
// runs, so the two entry points cannot drift apart.
func TestQualityGateRunsTheSameGolangciInvocation(t *testing.T) {
	var cfg struct {
		Golangci struct {
			Enabled bool `json:"enabled"`
		} `json:"golangci"`
	}
	if err := json.Unmarshal([]byte(readRepoFile(t, "ci", "quality.json")), &cfg); err != nil {
		t.Fatalf("parse ci/quality.json: %v", err)
	}
	if !cfg.Golangci.Enabled {
		t.Error("ci/quality.json has no enabled golangci gate")
	}
	if !strings.Contains(readRepoFile(t, "ci", "qualitycheck", "golangci.go"), `"ci", "golangci.sh"`) {
		t.Error("ci/qualitycheck's golangci gate does not run ci/golangci.sh")
	}
	if !anyLineContains(shellLines(readRepoFile(t, "ci", "lint.sh")), "ci/golangci.sh") {
		t.Error("ci/lint.sh does not run ci/golangci.sh")
	}
}

// TestFormattingVetAndTidyChecksLiveOnlyInLintSh: R188 "one place".
func TestFormattingVetAndTidyChecksLiveOnlyInLintSh(t *testing.T) {
	if !anyLineContains(shellLines(readRepoFile(t, "ci", "lint.sh")), "go vet ./...") {
		t.Fatal("ci/lint.sh no longer runs go vet ./...")
	}
	for _, rel := range [][]string{{"ci", "quality.sh"}, {"ci", "suite.sh"}, {"ci", "golangci.sh"}} {
		lines := shellLines(readRepoFile(t, rel...))
		for _, banned := range []string{"gofmt", "go vet", "go mod tidy"} {
			if anyLineContains(lines, banned) {
				t.Errorf("%s runs %q, which belongs only in ci/lint.sh", filepath.Join(rel...), banned)
			}
		}
	}
	for _, l := range jenkinsfileLines(readRepoFile(t, "Jenkinsfile")) {
		for _, banned := range []string{"gofmt", "go vet", "go mod tidy"} {
			if strings.Contains(l, banned) {
				t.Errorf("the Jenkinsfile runs %q directly (%q), a second place besides ci/lint.sh", banned, l)
			}
		}
	}
}
