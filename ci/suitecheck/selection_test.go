// Shard-selection tests (task 003, R472): they run the repository's real
// ci/suite.sh, unmodified, against the deterministic fixture in
// testdata/selectfixture/ (an all-passing unit/ package and a features/
// stand-in whose TestFeatures honours DECK_GODOG_PATHS, DECK_GODOG_JUNIT
// and DECK_GODOG_ALLURE exactly like the real Godog entry point, and
// records what it executed and what environment it saw).
//
// Each test fails at the parent commit (9e134273209): the pre-task script
// ignores DECK_CI_FEATURES_PATHS entirely (so a "skipped" features pass
// still runs and writes its artifacts, and a narrowed selection executes
// every fixture file), and reads DECK_CI_GO_PACKAGES=none as a literal
// package name (so the unit pass fails and still writes flaky-go.txt and
// covdata-unit/). See /run/ralphd/artifacts/003/parent-commit-run.log.
// The stale-input tests (TestSuiteScript*IgnoresSeeded*JUnit) fail at the
// task-003 retry's parent commit (7bae8188ded) instead: its features merge
// and Allure conversions read a seeded JUnit of a skipped pass without
// checking whether that pass ran.
package suitecheck

import (
	"encoding/xml"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// selectFixtureRun is one ci/suite.sh run against a fresh copy of
// testdata/selectfixture/.
type selectFixtureRun struct {
	module string
	outdir string
	probes string
	out    []byte
	err    error
}

// runSelectFixture copies the selectfixture module plus the real
// ci/suite.sh, ci/junitflaky and ci/junit2allure into a temp dir and runs
// the script there with the caller's DECK_* stripped, then extraEnv
// appended (the selection under test, and any seeded leak).
func runSelectFixture(t *testing.T, extraEnv ...string) selectFixtureRun {
	t.Helper()
	return runSelectFixtureSeeded(t, nil, extraEnv...)
}

// runSelectFixtureSeeded is runSelectFixture with files planted in the
// output directory BEFORE the script runs -- the stale-artifact shape the
// task-003 retry pins: a skipped pass must neither merge nor convert a
// JUnit file of its own left behind in the output directory by an earlier
// run (or copied in from another shard).
func runSelectFixtureSeeded(t *testing.T, seed map[string]string, extraEnv ...string) selectFixtureRun {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Fatalf("go toolchain not on PATH: %v", err)
	}
	root, err := repositoryRoot()
	if err != nil {
		t.Fatalf("repositoryRoot: %v", err)
	}
	fixture := filepath.Join(root, "ci", "suitecheck", "testdata", "selectfixture")
	module := t.TempDir()
	copyFile(t, filepath.Join(fixture, "go.mod.fixture"), filepath.Join(module, "go.mod"), 0o644)
	for _, rel := range []string{
		"unit/unit_test.go",
		"unit/covered.go",
		"features/fixture_test.go",
		"features/alpha.feature",
		"features/beta.feature",
		"features/gamma.feature",
	} {
		copyFile(t, filepath.Join(fixture, filepath.FromSlash(rel)), filepath.Join(module, filepath.FromSlash(rel)), 0o644)
	}
	copyFile(t, filepath.Join(root, "ci", "suite.sh"), filepath.Join(module, "ci", "suite.sh"), 0o755)
	copyFile(t, filepath.Join(root, "ci", "junitflaky", "main.go"), filepath.Join(module, "ci", "junitflaky", "main.go"), 0o644)
	copyFile(t, filepath.Join(root, "ci", "junit2allure", "main.go"), filepath.Join(module, "ci", "junit2allure", "main.go"), 0o644)

	for _, src := range []string{"junit.go", "main.go", "part.go", "plan.go"} {
		copyFile(t, filepath.Join(root, "ci", "shardplan", src), filepath.Join(module, "ci", "shardplan", src), 0o644)
	}

	run := selectFixtureRun{
		module: module,
		outdir: filepath.Join(module, "out"),
		probes: filepath.Join(module, "probes"),
	}
	if err := os.MkdirAll(run.probes, 0o755); err != nil {
		t.Fatalf("mkdir probes: %v", err)
	}
	for rel, content := range seed {
		path := filepath.Join(run.outdir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir seed dir for %s: %v", rel, err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("seed %s: %v", rel, err)
		}
	}

	env := make([]string, 0, len(os.Environ())+6+len(extraEnv))
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "DECK_") || strings.HasPrefix(kv, "GOWORK=") || strings.HasPrefix(kv, "GOCOVERDIR=") || strings.HasPrefix(kv, "EXTRA_PROBE_DIR=") || strings.HasPrefix(kv, "SELECT_PROBE_DIR=") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env,
		"GOWORK=off",
		"DECK_CI_OUT="+run.outdir,
		// Not a DECK_* name, so the scrub must leave it alone -- it is how
		// the fixture's own test processes report what they executed and
		// what environment they saw back to this test.
		"SELECT_PROBE_DIR="+run.probes,
	)
	env = append(env, extraEnv...)

	cmd := exec.Command("sh", filepath.Join(module, "ci", "suite.sh"))
	cmd.Dir = module
	cmd.Env = env
	run.out, run.err = cmd.CombinedOutput()
	t.Logf("ci/suite.sh output:\n%s", run.out)
	return run
}

func assertPresent(t *testing.T, path string, dir bool) {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Errorf("expected %s to exist: %v", path, err)
		return
	}
	if dir && !fi.IsDir() {
		t.Errorf("expected %s to be a directory", path)
	}
	if !dir && fi.IsDir() {
		t.Errorf("expected %s to be a file, got a directory", path)
	}
}

func assertAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); err == nil {
		t.Errorf("expected %s to be absent (a skipped pass must write none of its artifacts)", path)
	} else if !os.IsNotExist(err) {
		t.Errorf("stat %s: %v", path, err)
	}
}

func readProbe(t *testing.T, run selectFixtureRun, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(run.probes, name))
	if err != nil {
		t.Fatalf("fixture never wrote probe %s (did that pass even run?): %v", name, err)
	}
	return string(raw)
}

// allureGroups counts the *-result.json files in the run's allure-results
// directory by parentSuite label.
func allureGroups(t *testing.T, outdir string) map[string]int {
	t.Helper()
	groups := map[string]int{}
	for _, r := range readAllureResults(t, filepath.Join(outdir, "allure-results")) {
		groups[r.group()]++
	}
	return groups
}

// TestSuiteScriptUnitOnlyShardWritesNoFeaturesArtifacts: with the features
// pass selected out, the unit pass's own artifacts are written exactly as
// today and nothing of the features pass -- no JUnit, no covdata dir, no
// flaky list, no legacy profile, no features Allure entries -- nor the
// cross-pass coverage-merged.out exists.
func TestSuiteScriptUnitOnlyShardWritesNoFeaturesArtifacts(t *testing.T) {
	run := runSelectFixture(t, "DECK_CI_GO_PACKAGES=./unit/", "DECK_CI_FEATURES_PATHS=none")
	if run.err != nil {
		t.Fatalf("unit-only ci/suite.sh exited non-zero: %v\n%s", run.err, run.out)
	}
	out := run.outdir
	assertPresent(t, filepath.Join(out, "junit-go.xml"), false)
	assertPresent(t, filepath.Join(out, "covdata-unit"), true)
	assertPresent(t, filepath.Join(out, "flaky-go.txt"), false)
	assertPresent(t, filepath.Join(out, "coverage-unit.out"), false)
	assertPresent(t, filepath.Join(out, "junit-merged", "junit-go.xml"), false)

	assertAbsent(t, filepath.Join(out, "junit-features.xml"))
	assertAbsent(t, filepath.Join(out, "covdata-features"))
	assertAbsent(t, filepath.Join(out, "flaky-features.txt"))
	assertAbsent(t, filepath.Join(out, "coverage-features.out"))
	assertAbsent(t, filepath.Join(out, "junit-merged", "junit-features.xml"))
	assertAbsent(t, filepath.Join(out, "features-run1.log"))
	assertAbsent(t, filepath.Join(out, "coverage-merged.out"))
	assertAbsent(t, filepath.Join(out, "coverage-summary.txt"))

	groups := allureGroups(t, out)
	if groups["features"] != 0 {
		t.Errorf("unit-only run wrote %d features Allure results, want none", groups["features"])
	}
	if groups["unit"] == 0 {
		t.Errorf("unit-only run wrote no unit Allure results (groups=%v)", groups)
	}
}

// TestSuiteScriptFeaturesOnlyShardWritesNoUnitArtifacts: with the unit pass
// selected out (DECK_CI_GO_PACKAGES=none), the features pass's own
// artifacts are written exactly as today and nothing of the unit pass nor
// the cross-pass coverage-merged.out exists.
func TestSuiteScriptFeaturesOnlyShardWritesNoUnitArtifacts(t *testing.T) {
	run := runSelectFixture(t, "DECK_CI_GO_PACKAGES=none")
	if run.err != nil {
		t.Fatalf("features-only ci/suite.sh exited non-zero: %v\n%s", run.err, run.out)
	}
	out := run.outdir
	assertPresent(t, filepath.Join(out, "junit-features.xml"), false)
	assertPresent(t, filepath.Join(out, "covdata-features"), true)
	assertPresent(t, filepath.Join(out, "flaky-features.txt"), false)
	assertPresent(t, filepath.Join(out, "coverage-features.out"), false)
	assertPresent(t, filepath.Join(out, "junit-merged", "junit-features.xml"), false)

	assertAbsent(t, filepath.Join(out, "junit-go.xml"))
	assertAbsent(t, filepath.Join(out, "covdata-unit"))
	assertAbsent(t, filepath.Join(out, "flaky-go.txt"))
	assertAbsent(t, filepath.Join(out, "coverage-unit.out"))
	assertAbsent(t, filepath.Join(out, "rerun-report-go.txt"))
	assertAbsent(t, filepath.Join(out, "junit-merged", "junit-go.xml"))
	assertAbsent(t, filepath.Join(out, "coverage-merged.out"))
	assertAbsent(t, filepath.Join(out, "coverage-summary.txt"))

	groups := allureGroups(t, out)
	if groups["unit"] != 0 {
		t.Errorf("features-only run wrote %d unit Allure results, want none", groups["unit"])
	}
	if groups["features"] == 0 {
		t.Errorf("features-only run wrote no features Allure results (groups=%v)", groups)
	}
}

// TestSuiteScriptNarrowedFeaturesRunExecutesOnlyTheNamedFiles: a
// comma-separated DECK_CI_FEATURES_PATHS reaches the features pass as
// DECK_GODOG_PATHS verbatim, and only the named .feature files are
// executed -- in the probe, in the Godog JUnit and in the native Allure
// results alike.
func TestSuiteScriptNarrowedFeaturesRunExecutesOnlyTheNamedFiles(t *testing.T) {
	const selection = "alpha.feature,gamma.feature"
	run := runSelectFixture(t, "DECK_CI_GO_PACKAGES=none", "DECK_CI_FEATURES_PATHS="+selection)
	if run.err != nil {
		t.Fatalf("narrowed ci/suite.sh exited non-zero: %v\n%s", run.err, run.out)
	}
	if got := readProbe(t, run, "features-paths-env"); got != selection {
		t.Errorf("features pass saw DECK_GODOG_PATHS=%q, want the selection %q", got, selection)
	}
	if got := readProbe(t, run, "features-executed"); got != "alpha.feature\ngamma.feature" {
		t.Errorf("features pass executed %q, want only alpha.feature and gamma.feature", got)
	}

	raw, err := os.ReadFile(filepath.Join(run.outdir, "junit-features.xml"))
	if err != nil {
		t.Fatalf("junit-features.xml: %v", err)
	}
	var junit fixtureJUnitSuites
	if err := xml.Unmarshal(raw, &junit); err != nil {
		t.Fatalf("parse junit-features.xml: %v\n%s", err, raw)
	}
	var names []string
	for _, suite := range junit.Suites {
		for _, c := range suite.Cases {
			names = append(names, c.Name)
		}
	}
	if strings.Join(names, ",") != "alpha.feature,gamma.feature" {
		t.Errorf("junit-features.xml testcases = %v, want only the two selected files", names)
	}

	for _, r := range readAllureResults(t, filepath.Join(run.outdir, "allure-results")) {
		if r.HistoryID != "SelectFixture:alpha.feature" && r.HistoryID != "SelectFixture:gamma.feature" {
			t.Errorf("Allure result %q is not one of the selected files", r.HistoryID)
		}
	}
}

// TestSuiteScriptScrubsSeededDeckLeakAlongsideSelection: a DECK_* leak
// seeded next to a selection never reaches the child processes, while the
// captured selection itself does -- including a leaked DECK_GODOG_PATHS,
// which must be scrubbed and replaced by the script's own per-invocation
// value, never inherited.
func TestSuiteScriptScrubsSeededDeckLeakAlongsideSelection(t *testing.T) {
	t.Run("unit-only", func(t *testing.T) {
		run := runSelectFixture(t,
			"DECK_CI_GO_PACKAGES=./unit/",
			"DECK_CI_FEATURES_PATHS=none",
			"DECK_SEED_PROBE=leaked-value",
			"DECK_HOME=/nonexistent-leak",
		)
		if run.err != nil {
			t.Fatalf("unit-only ci/suite.sh exited non-zero: %v\n%s", run.err, run.out)
		}
		if got := readProbe(t, run, "unit-deck-seed"); got != "" {
			t.Errorf("DECK_SEED_PROBE leaked into the unit pass's go test process: saw %q, want \"\" (unset)", got)
		}
		assertAbsent(t, filepath.Join(run.outdir, "flaky-features.txt"))
	})
	t.Run("features-only", func(t *testing.T) {
		run := runSelectFixture(t,
			"DECK_CI_GO_PACKAGES=none",
			"DECK_CI_FEATURES_PATHS=alpha.feature",
			"DECK_SEED_PROBE=leaked-value",
			"DECK_GODOG_PATHS=leaked.feature",
		)
		if run.err != nil {
			t.Fatalf("features-only ci/suite.sh exited non-zero: %v\n%s", run.err, run.out)
		}
		if got := readProbe(t, run, "features-deck-seed"); got != "" {
			t.Errorf("DECK_SEED_PROBE leaked into the features pass's go test process: saw %q, want \"\" (unset)", got)
		}
		if got := readProbe(t, run, "features-paths-env"); got != "alpha.feature" {
			t.Errorf("features pass saw DECK_GODOG_PATHS=%q, want the captured selection \"alpha.feature\" (the leaked value must be scrubbed, the selection must reach the child)", got)
		}
		if got := readProbe(t, run, "features-executed"); got != "alpha.feature" {
			t.Errorf("features pass executed %q, want only the selected alpha.feature", got)
		}
	})
}

// TestSuiteScriptRejectsSelectingOutBothPasses: selecting out both passes
// is a misconfiguration, not an empty green run -- the script says so and
// exits non-zero without writing either pass's artifacts.
func TestSuiteScriptRejectsSelectingOutBothPasses(t *testing.T) {
	run := runSelectFixture(t, "DECK_CI_GO_PACKAGES=none", "DECK_CI_FEATURES_PATHS=none")
	if run.err == nil {
		t.Fatalf("ci/suite.sh exited 0 with both passes selected out:\n%s", run.out)
	}
	if !strings.Contains(string(run.out), "both passes selected out") {
		t.Errorf("exit message does not name the misconfiguration:\n%s", run.out)
	}
	assertAbsent(t, filepath.Join(run.outdir, "junit-go.xml"))
	assertAbsent(t, filepath.Join(run.outdir, "junit-features.xml"))
	assertAbsent(t, filepath.Join(run.outdir, "flaky-go.txt"))
	assertAbsent(t, filepath.Join(run.outdir, "flaky-features.txt"))
	assertAbsent(t, filepath.Join(run.outdir, "coverage-merged.out"))
}

// seededFeaturesJUnit is a real, well-formed Godog-style JUnit file of the
// shape features/TestFeatures writes through DECK_GODOG_JUNIT -- the same
// shape the task-003 verifier copied into an otherwise empty output
// directory before a unit-only run.
const seededFeaturesJUnit = `<?xml version="1.0" encoding="UTF-8"?>
<testsuites tests="1" failures="0" errors="0" time="0">
	<testsuite name="SelectFixture" tests="1" failures="0" errors="0" time="0">
		<testcase name="alpha.feature" status="passed" time="0"></testcase>
	</testsuite>
</testsuites>
`

// seededAbortedJUnit is the synthetic failed/aborted TestFeatures marker
// ci/suite.sh itself writes (write_aborted_testfeatures_junit) when a
// features pass dies without per-scenario evidence.
const seededAbortedJUnit = `<?xml version="1.0" encoding="UTF-8"?>
<testsuites tests="1" failures="1" errors="0" time="0">
	<testsuite name="features-aborted" tests="1" failures="1" errors="0" time="0">
		<testcase classname="features" name="TestFeatures">
			<failure message="aborted" type="aborted">aborted</failure>
		</testcase>
	</testsuite>
</testsuites>
`

// seededUnitJUnit is a well-formed unit-pass JUnit file of the shape
// gotestsum writes for an ordinary Go package.
const seededUnitJUnit = `<?xml version="1.0" encoding="UTF-8"?>
<testsuites tests="1" failures="0" errors="0" time="0">
	<testsuite name="unit" tests="1" failures="0" errors="0" time="0">
		<testcase classname="unit" name="TestPasses" time="0"></testcase>
	</testsuite>
</testsuites>
`

// TestSuiteScriptUnitOnlyShardIgnoresSeededFeaturesJUnit: a unit-only run
// whose output directory already holds a features JUnit file (the raw
// Godog file, or the synthetic aborted marker) must not merge it into
// junit-merged/ nor convert it into features Allure entries -- the skipped
// pass contributes nothing, stale inputs or not. Fails at the parent
// commit (7bae8188ded): the features merge and the Allure conversion there
// read the seeded file without checking whether the features pass ran.
func TestSuiteScriptUnitOnlyShardIgnoresSeededFeaturesJUnit(t *testing.T) {
	for _, tc := range []struct {
		name string
		seed map[string]string
	}{
		{"raw-godog-junit", map[string]string{"junit-features.xml": seededFeaturesJUnit}},
		{"aborted-marker", map[string]string{"junit-features-aborted.xml": seededAbortedJUnit}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := runSelectFixtureSeeded(t, tc.seed,
				"DECK_CI_GO_PACKAGES=./unit/", "DECK_CI_FEATURES_PATHS=none")
			if run.err != nil {
				t.Fatalf("unit-only ci/suite.sh exited non-zero: %v\n%s", run.err, run.out)
			}
			out := run.outdir
			assertPresent(t, filepath.Join(out, "junit-go.xml"), false)
			assertPresent(t, filepath.Join(out, "junit-merged", "junit-go.xml"), false)
			assertAbsent(t, filepath.Join(out, "junit-merged", "junit-features.xml"))
			groups := allureGroups(t, out)
			if groups["features"] != 0 {
				t.Errorf("unit-only run converted a stale features JUnit into %d features Allure results, want none", groups["features"])
			}
			if groups["unit"] == 0 {
				t.Errorf("unit-only run wrote no unit Allure results (groups=%v)", groups)
			}
		})
	}
}

// TestSuiteScriptFeaturesOnlyShardIgnoresSeededUnitJUnit: the symmetric
// shape -- a features-only run whose output directory already holds a
// unit JUnit file (raw and already merged) must not convert it into unit
// Allure entries, and must leave the stale merged file untouched. Fails
// at the parent commit (7bae8188ded): the unit Allure conversion there
// reads junit-merged/junit-go.xml without checking whether the unit pass
// ran.
func TestSuiteScriptFeaturesOnlyShardIgnoresSeededUnitJUnit(t *testing.T) {
	run := runSelectFixtureSeeded(t, map[string]string{
		"junit-go.xml":              seededUnitJUnit,
		"junit-merged/junit-go.xml": seededUnitJUnit,
	}, "DECK_CI_GO_PACKAGES=none")
	if run.err != nil {
		t.Fatalf("features-only ci/suite.sh exited non-zero: %v\n%s", run.err, run.out)
	}
	out := run.outdir
	assertPresent(t, filepath.Join(out, "junit-features.xml"), false)
	assertPresent(t, filepath.Join(out, "junit-merged", "junit-features.xml"), false)
	groups := allureGroups(t, out)
	if groups["unit"] != 0 {
		t.Errorf("features-only run converted a stale unit JUnit into %d unit Allure results, want none", groups["unit"])
	}
	if groups["features"] == 0 {
		t.Errorf("features-only run wrote no features Allure results (groups=%v)", groups)
	}
	raw, err := os.ReadFile(filepath.Join(out, "junit-merged", "junit-go.xml"))
	if err != nil {
		t.Fatalf("seeded junit-merged/junit-go.xml vanished: %v", err)
	}
	if string(raw) != seededUnitJUnit {
		t.Errorf("features-only run rewrote the stale seeded junit-merged/junit-go.xml; a skipped pass must leave it untouched")
	}
}

// TestSuiteScriptRunsOnePackagePart: `<package>#<i>/<n>` (R471) runs that
// part's tests and no others. The fixture's single test is part 1 of 2, and
// part 2 is empty.
func TestSuiteScriptRunsOnePackagePart(t *testing.T) {
	const pkg = "deckci.fixture/select/unit"
	run := runSelectFixture(t, "DECK_CI_GO_PACKAGES="+pkg+"#1/2", "DECK_CI_FEATURES_PATHS=none")
	if run.err != nil {
		t.Fatalf("part 1/2 exited non-zero: %v\n%s", run.err, run.out)
	}
	readProbe(t, run, "unit-deck-seed")

	run = runSelectFixture(t, "DECK_CI_GO_PACKAGES="+pkg+"#2/2", "DECK_CI_FEATURES_PATHS=none")
	if _, err := os.Stat(filepath.Join(run.probes, "unit-deck-seed")); err == nil {
		t.Errorf("part 2/2 ran part 1's test:\n%s", run.out)
	}

	run = runSelectFixture(t, "DECK_CI_GO_PACKAGES="+pkg+"#3/2", "DECK_CI_FEATURES_PATHS=none")
	if run.err == nil {
		t.Errorf("a malformed part exited 0: its tests would silently not run\n%s", run.out)
	}
}
