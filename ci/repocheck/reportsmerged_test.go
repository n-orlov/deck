// reportsmerged_test.go (task 012, R479): the reports are built from the
// UNSTASHED MERGED results, never from anything else. Two covering nodes:
//
//   - TestJenkinsfileReportsReadTheUnstashedMergedResults pins the Jenkinsfile
//     chain: Merge + Quality stashes 'merged', post { always } unstashes it on
//     the reports node (twoTries('reports'), tolerating its absence on a red
//     build), and the JUnit result, ci/jenkins-report.sh (the Allure report
//     with the previous build's history via copyArtifacts, and the CI
//     summary's inputs) and the README badges all read what that unstash
//     brought.
//   - TestSummaryCountsReadTheMergedUnion and
//     TestSummaryNeverCountsRawPerPassJUnit run the real ci/summary.sh -- the
//     source of the CI summary's counts and of ci-summary/counts.txt, which
//     the build-page summary line and the tests/coverage badges read. The
//     merged union under junit-merged/ is the only JUnit source: stale raw
//     per-pass files beside it never change the counts, and a directory with
//     ONLY raw per-pass files (no merged union) counts nothing. The second
//     test fails at the parent, whose pre-sharding fallback
//     (`[ -d "$junit_dir" ] || junit_dir=$outdir`) counted the raw top-level
//     junit-go.xml / junit-features.xml -- one pass's (one shard's) partial
//     results -- as the whole suite whenever junit-merged/ was absent.
package repocheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestJenkinsfileReportsReadTheUnstashedMergedResults: the reports chain in
// post { always } reads the merged results the Merge + Quality stage stashed
// and the reports node unstashes -- in that order, on the reports node, with
// the unstash's absence tolerated so a red build still gets its reports.
func TestJenkinsfileReportsReadTheUnstashedMergedResults(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile")
	merge, ok := jenkinsStage(jf, "Merge + Quality")
	if !ok {
		t.Fatal("the Jenkinsfile has no Merge + Quality stage")
	}
	if !strings.Contains(merge, "stash name: 'merged', includes: 'ci-results/**'") {
		t.Fatal("Merge + Quality does not stash the merged results as 'merged': the reports' unstash has no source")
	}
	_, post, ok := strings.Cut(jf, "\n  post {")
	if !ok {
		t.Fatal("Jenkinsfile has no pipeline-level post { } block")
	}
	always, _, ok := strings.Cut(post, "\n    success {")
	if !ok {
		t.Fatal("post { always } is not followed by post { success }")
	}
	// The chain, in order, inside the reports node: unstash first, then the
	// JUnit result, the report script (Allure + CI summary) and the badges
	// that read its counts.
	chain := []string{
		"twoTries('reports')",
		"unstash 'merged'",
		"junit testResults: 'ci-results/junit-merged/*.xml'",
		`ci/jenkins-report.sh "$DECK_CI_OUT"`,
		"addEmbeddableBadgeConfiguration(id: 'tests'",
		"fileExists('ci-summary/counts.txt')",
	}
	prev := -1
	for _, want := range chain {
		i := strings.Index(always, want)
		if i < 0 {
			t.Fatalf("post { always } lacks %q: the reports do not read the unstashed merged results", want)
		}
		if i <= prev {
			t.Errorf("%q appears out of order in post { always }: the reports must unstash 'merged' before anything reads it", want)
		}
		prev = i
	}
	// The unstash tolerates absence (a red build that never merged has no
	// 'merged' stash): it is wrapped in try/catch, not bare.
	if !regexp.MustCompile(`try \{\s*unstash 'merged'\s*\} catch`).MatchString(always) {
		t.Error("unstash 'merged' is not wrapped in try/catch: a red build without merged results must still get its reports")
	}
	// The Allure history comes from the branch's previous build via
	// copyArtifacts and is handed to the report script.
	for _, want := range []string{
		"copyArtifacts projectName: env.JOB_NAME, selector: lastCompleted(), filter: 'allure-history/**'",
		"target: 'previous', optional: true",
		`ci/jenkins-report.sh "$DECK_CI_OUT" previous/allure-history`,
	} {
		if !strings.Contains(always, want) {
			t.Errorf("post { always } lacks %q: the Allure report carries the branch's previous build history", want)
		}
	}
}

// runSummary runs the real ci/summary.sh over outdir and returns its
// Markdown report (the CI summary's counts and the badge counts' source).
func runSummary(t *testing.T, outdir string) string {
	t.Helper()
	root, err := repositoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", filepath.Join(root, "ci", "summary.sh"), outdir)
	cmd.Dir = t.TempDir()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ci/summary.sh: %v\n%s", err, out)
	}
	return string(out)
}

func writeFixtureFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The merged union of two shards' results, as ci/merge.sh writes it and
// `unstash 'merged'` brings it: 4 passed + 1 failed unit test (one of the
// passes a flaky test folded by ci/junitflaky, its earlier failure a hidden
// <rerunFailure>) and 2 passed scenarios -- 6 pass, 1 fail in total.
const mergedGoJUnit = `<?xml version="1.0" encoding="UTF-8"?>
<testsuites>
  <testsuite name="github.com/n-orlov/deck/internal/alpha" tests="2" failures="0" time="1.5">
    <testcase classname="github.com/n-orlov/deck/internal/alpha" name="TestOne" time="0.5"></testcase>
    <testcase classname="github.com/n-orlov/deck/internal/alpha" name="TestTwo" time="1.0"></testcase>
  </testsuite>
  <testsuite name="github.com/n-orlov/deck/internal/beta" tests="3" failures="1" time="2.0">
    <testcase classname="github.com/n-orlov/deck/internal/beta" name="TestPass" time="0.5"></testcase>
    <testcase classname="github.com/n-orlov/deck/internal/beta" name="TestFail" time="0.5"><failure message="boom">boom</failure></testcase>
    <testcase classname="github.com/n-orlov/deck/internal/beta" name="TestFlaky" time="1.0"><rerunFailure message="first try">first try</rerunFailure></testcase>
  </testsuite>
</testsuites>
`

const mergedFeaturesJUnit = `<?xml version="1.0" encoding="UTF-8"?>
<testsuites>
  <testsuite name="Feature: alpha" tests="2" failures="0" time="3.0">
    <testcase classname="alpha" name="scenario one" time="1.5"></testcase>
    <testcase classname="alpha" name="scenario two" time="1.5"></testcase>
  </testsuite>
</testsuites>
`

// Raw per-pass files with DIFFERENT counts: one shard's partial view, never
// the suite. A report that counts these instead of the merged union reports
// a part as the whole.
const rawGoJUnit = `<?xml version="1.0" encoding="UTF-8"?>
<testsuites>
  <testsuite name="github.com/n-orlov/deck/internal/alpha" tests="1" failures="0" time="0.5">
    <testcase classname="github.com/n-orlov/deck/internal/alpha" name="TestOne" time="0.5"></testcase>
  </testsuite>
</testsuites>
`

const rawFeaturesJUnit = `<?xml version="1.0" encoding="UTF-8"?>
<testsuites>
  <testsuite name="Feature: alpha" tests="1" failures="1" time="1.5">
    <testcase classname="alpha" name="scenario one" time="1.5"><failure message="boom">boom</failure></testcase>
  </testsuite>
</testsuites>
`

// TestSummaryCountsReadTheMergedUnion: with the merged union present, the
// counts are the union's -- the stale raw per-pass files beside it (a
// different, partial view) never change them, and the flaky list and coverage
// table come from the same merged directory.
func TestSummaryCountsReadTheMergedUnion(t *testing.T) {
	outdir := t.TempDir()
	writeFixtureFile(t, filepath.Join(outdir, "junit-merged", "junit-go.xml"), mergedGoJUnit)
	writeFixtureFile(t, filepath.Join(outdir, "junit-merged", "junit-features.xml"), mergedFeaturesJUnit)
	writeFixtureFile(t, filepath.Join(outdir, "junit-go.xml"), rawGoJUnit)
	writeFixtureFile(t, filepath.Join(outdir, "junit-features.xml"), rawFeaturesJUnit)
	writeFixtureFile(t, filepath.Join(outdir, "flaky-go.txt"), "github.com/n-orlov/deck/internal/beta.TestFlaky\n")
	writeFixtureFile(t, filepath.Join(outdir, "coverage-summary.txt"),
		"package                                                       unit   features/ (black-box)\nTOTAL                                                        85.0%              42.0%\n")
	report := runSummary(t, outdir)
	for _, want := range []string{
		"| pass | 6 |",
		"| fail | 1 |",
		"| skip | 0 |",
		"| flaky | 1 |",
		"github.com/n-orlov/deck/internal/beta.TestFlaky",
		"85.0%",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("the summary lacks %q: the counts must be the merged union's (6 pass, 1 fail, 1 flaky), never the raw per-pass files'\n%s", want, report)
		}
	}
}

// TestSummaryNeverCountsRawPerPassJUnit: a results directory with ONLY raw
// per-pass JUnit (no junit-merged/ union) counts nothing -- the merged union
// is the only JUnit source the reports read (R479). Fails at the parent,
// whose fallback counted these raw files (2 pass, 1 fail) as the suite.
func TestSummaryNeverCountsRawPerPassJUnit(t *testing.T) {
	outdir := t.TempDir()
	writeFixtureFile(t, filepath.Join(outdir, "junit-go.xml"), rawGoJUnit)
	writeFixtureFile(t, filepath.Join(outdir, "junit-features.xml"), rawFeaturesJUnit)
	report := runSummary(t, outdir)
	for _, want := range []string{
		"| pass | 0 |",
		"| fail | 0 |",
		"| skip | 0 |",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("the summary lacks %q: raw per-pass JUnit without a merged union must count nothing, never a shard's partial results as the suite\n%s", want, report)
		}
	}
}
