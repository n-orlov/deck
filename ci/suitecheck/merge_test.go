// Merge tests (task 004, R473): they run the repository's real ci/merge.sh,
// ci/junitflaky and ci/junit2allure, unmodified, against the deterministic
// fixture in testdata/mergefixture/ (two complementary product packages a and
// b with real, countable statements, plus the statement-free internal stubs
// ci/covgate's zero-statement list names).
//
// Each test fails at the parent commit (29b7a5b6f78): ci/merge.sh does not
// exist there, so the merge invocation exits non-zero and writes no merged
// artifact. The coverage tests additionally prove the union semantics with
// the real ci/covgate: two complementary shards pass the gate, and dropping
// one leaves its package at 0% and fails the gate naming it.
package suitecheck

import (
	"encoding/xml"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// mergeEnv builds a child environment with the caller's DECK_* (and the
// GOWORK/GOCOVERDIR a fixture run must not inherit) stripped, GOWORK=off, and
// extra appended -- the same hygiene ci/suite.sh's own tests use.
func mergeEnv(extra ...string) []string {
	env := make([]string, 0, len(os.Environ())+4+len(extra))
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "DECK_") || strings.HasPrefix(kv, "GOWORK=") || strings.HasPrefix(kv, "GOCOVERDIR=") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "GOWORK=off")
	return append(env, extra...)
}

// setupMergeFixture copies the mergefixture module plus the real ci/merge.sh,
// ci/suite.sh, ci/junitflaky and ci/junit2allure into a fresh temp dir, so the
// scripts' `go run ./ci/...` invocations resolve against the fixture module.
func setupMergeFixture(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Fatalf("go toolchain not on PATH: %v", err)
	}
	root, err := repositoryRoot()
	if err != nil {
		t.Fatalf("repositoryRoot: %v", err)
	}
	fixture := filepath.Join(root, "ci", "suitecheck", "testdata", "mergefixture")
	module := t.TempDir()
	copyFile(t, filepath.Join(fixture, "go.mod.fixture"), filepath.Join(module, "go.mod"), 0o644)
	for _, rel := range []string{
		"a/a.go", "a/a_test.go",
		"b/b.go", "b/b_test.go",
		"internal/search/doc.go", "internal/unit/doc.go", "internal/racebuild/racebuild.go",
	} {
		copyFile(t, filepath.Join(fixture, filepath.FromSlash(rel)), filepath.Join(module, filepath.FromSlash(rel)), 0o644)
	}
	copyFile(t, filepath.Join(root, "ci", "merge.sh"), filepath.Join(module, "ci", "merge.sh"), 0o755)
	copyFile(t, filepath.Join(root, "ci", "suite.sh"), filepath.Join(module, "ci", "suite.sh"), 0o755)
	copyFile(t, filepath.Join(root, "ci", "junitflaky", "main.go"), filepath.Join(module, "ci", "junitflaky", "main.go"), 0o644)
	copyFile(t, filepath.Join(root, "ci", "junit2allure", "main.go"), filepath.Join(module, "ci", "junit2allure", "main.go"), 0o644)
	return module
}

// seedCoverageShard runs `go test -cover -coverpkg=./... ./<pkg>/` in the
// fixture module, writing its covdata into <shard>/covdata-unit -- exactly the
// per-pass covdata a unit-only ci/suite.sh shard produces. MERGE_FLAKY_PROBE
// is unset, so the fixture's fail-once tests are no-op passes here.
func seedCoverageShard(t *testing.T, module, pkg, shard string) {
	t.Helper()
	covdir := filepath.Join(shard, "covdata-unit")
	if err := os.MkdirAll(covdir, 0o755); err != nil {
		t.Fatalf("mkdir covdata: %v", err)
	}
	cmd := exec.Command("go", "test", "-count=1", "-cover", "-coverpkg=./...", "./"+pkg+"/",
		"-args", "-test.gocoverdir="+covdir)
	cmd.Dir = module
	cmd.Env = mergeEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("seed coverage shard %s (./%s/): %v\n%s", shard, pkg, err, out)
	}
}

// runMerge runs the real ci/merge.sh with outdir and the given shard dirs.
func runMerge(t *testing.T, module, outdir string, shards ...string) ([]byte, error) {
	t.Helper()
	args := append([]string{filepath.Join(module, "ci", "merge.sh"), outdir}, shards...)
	cmd := exec.Command("sh", args...)
	cmd.Dir = module
	cmd.Env = mergeEnv()
	out, err := cmd.CombinedOutput()
	t.Logf("ci/merge.sh output:\n%s", out)
	return out, err
}

// cleanScoreRoot copies ONLY the fixture's source packages (no ci/ tools, no
// shard or output dirs) into a fresh module, so ci/covgate's on-disk package
// scan sees exactly a, b and the internal stubs -- not the copied ci/junitflaky
// and ci/junit2allure sources, which would otherwise score as uncovered
// packages. The merged profile's file paths resolve against this module.
func cleanScoreRoot(t *testing.T) string {
	t.Helper()
	root, err := repositoryRoot()
	if err != nil {
		t.Fatalf("repositoryRoot: %v", err)
	}
	fixture := filepath.Join(root, "ci", "suitecheck", "testdata", "mergefixture")
	score := t.TempDir()
	copyFile(t, filepath.Join(fixture, "go.mod.fixture"), filepath.Join(score, "go.mod"), 0o644)
	for _, rel := range []string{
		"a/a.go", "b/b.go",
		"internal/search/doc.go", "internal/unit/doc.go", "internal/racebuild/racebuild.go",
	} {
		copyFile(t, filepath.Join(fixture, filepath.FromSlash(rel)), filepath.Join(score, filepath.FromSlash(rel)), 0o644)
	}
	return score
}

// buildCovgate builds the real ci/covgate binary from the repository.
func buildCovgate(t *testing.T) string {
	t.Helper()
	root, err := repositoryRoot()
	if err != nil {
		t.Fatalf("repositoryRoot: %v", err)
	}
	bin := filepath.Join(t.TempDir(), "covgate")
	cmd := exec.Command("go", "build", "-o", bin, "./ci/covgate")
	cmd.Dir = root
	cmd.Env = mergeEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build ci/covgate: %v\n%s", err, out)
	}
	return bin
}

// runCovgate scores profile against the coverage floors with cwd=scoreRoot, so
// ci/covgate's findModule/sourcePackages resolve the fixture module.
func runCovgate(t *testing.T, bin, scoreRoot, profile string) (string, int) {
	t.Helper()
	cfg := filepath.Join(t.TempDir(), "quality.json")
	if err := os.WriteFile(cfg, []byte(`{
		"coverage": {"enabled": true, "total_floor": 85, "package_floor": 80, "fixture_floor": 50},
		"crap": {"enabled": false, "ceiling": 30, "fixture_ceiling": 30}
	}`), 0o644); err != nil {
		t.Fatalf("write covgate config: %v", err)
	}
	cmd := exec.Command(bin, "-config", cfg, "-profile", profile)
	cmd.Dir = scoreRoot
	cmd.Env = mergeEnv()
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			t.Fatalf("run covgate: %v", err)
		}
	}
	return string(out), code
}

// pkgCoverage tallies a package's covered/total statements from a legacy
// profile, matching blocks whose file path is under <module>/<pkg>/.
func pkgCoverage(t *testing.T, profile, pkg string) (covered, total int) {
	t.Helper()
	data, err := os.ReadFile(profile)
	if err != nil {
		t.Fatalf("read merged profile: %v", err)
	}
	prefix := "deckci.fixture/merge/" + pkg + "/"
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "mode:") {
			continue
		}
		colon := strings.LastIndex(line, ":")
		if colon < 0 || !strings.HasPrefix(line[:colon], prefix) {
			continue
		}
		fields := strings.Fields(line[colon+1:])
		if len(fields) != 3 {
			continue
		}
		n := atoi(t, fields[1])
		count := atoi(t, fields[2])
		total += n
		if count > 0 {
			covered += n
		}
	}
	return covered, total
}

func atoi(t *testing.T, s string) int {
	t.Helper()
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			t.Fatalf("bad integer %q in profile", s)
		}
		n = n*10 + int(c-'0')
	}
	return n
}

// TestMergeUnionsComplementaryShardsAndCovgatePasses is criterion (2): two
// shards covering complementary packages merge into a profile that covers
// both, and the real ci/covgate passes on it.
func TestMergeUnionsComplementaryShardsAndCovgatePasses(t *testing.T) {
	module := setupMergeFixture(t)
	shard1 := filepath.Join(module, "shard1")
	shard2 := filepath.Join(module, "shard2")
	seedCoverageShard(t, module, "a", shard1)
	seedCoverageShard(t, module, "b", shard2)
	outdir := filepath.Join(module, "out")
	if out, err := runMerge(t, module, outdir, shard1, shard2); err != nil {
		t.Fatalf("ci/merge.sh failed: %v\n%s", err, out)
	}
	profile := filepath.Join(outdir, "coverage-merged.out")
	for _, pkg := range []string{"a", "b"} {
		covered, total := pkgCoverage(t, profile, pkg)
		if total == 0 || covered != total {
			t.Errorf("merged profile package %s: %d/%d statements covered, want fully covered (the union must cover both shards' packages)", pkg, covered, total)
		}
	}
	report, code := runCovgate(t, buildCovgate(t), cleanScoreRoot(t), profile)
	if code != 0 {
		t.Fatalf("ci/covgate exit %d, want 0 on the two-shard union:\n%s", code, report)
	}
	if !strings.Contains(report, "coverage gate passed") {
		t.Errorf("covgate report lacks the pass verdict:\n%s", report)
	}
}

// TestMergeDroppedShardLeavesPackageAtZeroAndCovgateFails is criterion (3):
// merging only shard 1 leaves package b at 0%, and ci/covgate fails naming b
// -- a missing shard is never silently covered.
func TestMergeDroppedShardLeavesPackageAtZeroAndCovgateFails(t *testing.T) {
	module := setupMergeFixture(t)
	shard1 := filepath.Join(module, "shard1")
	shard2 := filepath.Join(module, "shard2")
	seedCoverageShard(t, module, "a", shard1)
	seedCoverageShard(t, module, "b", shard2)
	outdir := filepath.Join(module, "out")
	// Drop shard 2: merge only shard 1.
	if out, err := runMerge(t, module, outdir, shard1); err != nil {
		t.Fatalf("ci/merge.sh failed: %v\n%s", err, out)
	}
	profile := filepath.Join(outdir, "coverage-merged.out")
	covered, total := pkgCoverage(t, profile, "b")
	if total == 0 {
		t.Fatalf("merged profile has no blocks for b at all; the fixture's blank import must link b into shard 1's covdata so it reads 0%%, not absent")
	}
	if covered != 0 {
		t.Errorf("merged profile package b: %d/%d covered, want 0%% (shard 2 was dropped)", covered, total)
	}
	report, code := runCovgate(t, buildCovgate(t), cleanScoreRoot(t), profile)
	if code != 1 {
		t.Fatalf("ci/covgate exit %d, want 1 when shard 2 is dropped:\n%s", code, report)
	}
	if !strings.Contains(report, "b: 0.0% is below the package floor") {
		t.Errorf("covgate report must name b at 0%%:\n%s", report)
	}
}

// mergeJUnitCase is one <testcase> of the merged JUnit, with the rerun children
// ci/junitflaky folds a retried test's earlier failures into.
type mergeJUnitCase struct {
	Name         string    `xml:"name,attr"`
	Failure      *struct{} `xml:"failure"`
	Error        *struct{} `xml:"error"`
	RerunFailure []struct {
		Message string `xml:"message,attr"`
	} `xml:"rerunFailure"`
}

type mergeJUnitSuites struct {
	Suites []struct {
		Cases []mergeJUnitCase `xml:"testcase"`
	} `xml:"testsuite"`
}

// runFlakyShard runs the real ci/suite.sh as a unit-only shard over ./<pkg>/
// with MERGE_FLAKY_PROBE set, so the package's fail-once test fails and then
// passes on gotestsum's rerun -- producing a folded junit-merged/junit-go.xml
// and a flaky-go.txt entry, exactly as a real flaky shard does.
func runFlakyShard(t *testing.T, module, pkg, shard, probe string) {
	t.Helper()
	cmd := exec.Command("sh", filepath.Join(module, "ci", "suite.sh"), shard)
	cmd.Dir = module
	cmd.Env = mergeEnv(
		"DECK_CI_GO_PACKAGES=./"+pkg+"/",
		"DECK_CI_FEATURES_PATHS=none",
		"MERGE_FLAKY_PROBE="+probe,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ci/suite.sh flaky shard %s (./%s/): %v\n%s", shard, pkg, err, out)
	}
}

// flakyGoLines reads a flaky-go.txt into its non-empty lines.
func flakyGoLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var lines []string
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// namesFlakyTest reports whether a rerun-report line names exactly the given
// test at an identifier boundary -- never a bare substring: "TestFlakyOnceB"
// contains "TestFlakyOnce", so a strings.Contains check would let a merge
// that dropped shard 1's whole flaky list pass on shard 2's entry alone.
func namesFlakyTest(line, name string) bool {
	re := regexp.MustCompile(`(^|[^A-Za-z0-9_])` + regexp.QuoteMeta(name) + `([^A-Za-z0-9_]|$)`)
	return re.MatchString(line)
}

// TestMergeFoldsRetryAndConcatenatesFlakyLists is criterion (4): a test that
// failed in one shard and passed on its retry is one flaky-passing <testcase>
// in the merged JUnit, and both shards' flaky lists survive concatenation.
func TestMergeFoldsRetryAndConcatenatesFlakyLists(t *testing.T) {
	module := setupMergeFixture(t)
	shard1 := filepath.Join(module, "shard1")
	shard2 := filepath.Join(module, "shard2")
	probe := t.TempDir()
	runFlakyShard(t, module, "a", shard1, probe)
	runFlakyShard(t, module, "b", shard2, probe)

	// Each unit-only shard recorded exactly one flaky entry naming its OWN
	// fail-once test (checked at identifier boundaries, since TestFlakyOnceB
	// contains TestFlakyOnce as a substring). Sanity-check before merging, so
	// a fold failure is attributable to the merge, not the shard.
	for _, s := range []struct{ dir, want, other string }{
		{shard1, "TestFlakyOnce", "TestFlakyOnceB"},
		{shard2, "TestFlakyOnceB", "TestFlakyOnce"},
	} {
		lines := flakyGoLines(t, filepath.Join(s.dir, "flaky-go.txt"))
		if len(lines) != 1 || !namesFlakyTest(lines[0], s.want) || namesFlakyTest(lines[0], s.other) {
			t.Fatalf("shard %s flaky-go.txt = %q, want exactly one entry naming %s and not %s (the fail-once test did not recover)", s.dir, lines, s.want, s.other)
		}
	}

	// Seed a native features Allure result and a features flaky line into each
	// shard (a unit-only shard writes neither): these stand in for a features
	// shard's contribution, proving the merge copies native features results
	// and concatenates flaky-features.txt as well as the unit side.
	for i, shard := range []string{shard1, shard2} {
		native := filepath.Join(shard, "allure-results", "native-"+string(rune('a'+i))+"-result.json")
		if err := os.MkdirAll(filepath.Dir(native), 0o755); err != nil {
			t.Fatal(err)
		}
		body := `{"uuid":"native-` + string(rune('a'+i)) + `","historyId":"features:Scenario#` + string(rune('a'+i)) + `","name":"native","status":"passed","labels":[{"name":"parentSuite","value":"features"}]}`
		if err := os.WriteFile(native, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(shard, "flaky-features.txt"), []byte("features/scenario-"+string(rune('a'+i))+".feature:3\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	outdir := filepath.Join(module, "out")
	if out, err := runMerge(t, module, outdir, shard1, shard2); err != nil {
		t.Fatalf("ci/merge.sh failed: %v\n%s", err, out)
	}

	// Merged JUnit: each flaky test is exactly one passing <testcase> carrying
	// its earlier failure as a <rerunFailure>, never a <failure>.
	data, err := os.ReadFile(filepath.Join(outdir, "junit-merged", "junit-go.xml"))
	if err != nil {
		t.Fatalf("merged junit-go.xml missing: %v", err)
	}
	var suites mergeJUnitSuites
	if err := xml.Unmarshal(data, &suites); err != nil {
		t.Fatalf("parse merged junit-go.xml: %v", err)
	}
	counts := map[string]int{}
	for _, s := range suites.Suites {
		for _, c := range s.Cases {
			counts[c.Name]++
			if c.Name == "TestFlakyOnce" || c.Name == "TestFlakyOnceB" {
				if c.Failure != nil || c.Error != nil {
					t.Errorf("merged %s is a failing <testcase>; a test that passed on retry must fold to passing", c.Name)
				}
				if len(c.RerunFailure) != 1 {
					t.Errorf("merged %s has %d <rerunFailure> children, want 1 (its failed first attempt)", c.Name, len(c.RerunFailure))
				}
			}
		}
	}
	for _, name := range []string{"TestFlakyOnce", "TestFlakyOnceB"} {
		if counts[name] != 1 {
			t.Errorf("merged JUnit has %d <testcase> for %s, want exactly 1 (folded)", counts[name], name)
		}
	}

	// Both shards' flaky lists survive concatenation: each merged file must
	// equal the shards' lists concatenated in shard order, byte for byte.
	// Exact comparison, not substring -- dropping either shard's list, or
	// duplicating or reordering entries, fails even though TestFlakyOnceB
	// contains TestFlakyOnce as a substring.
	for _, list := range []string{"flaky-go.txt", "flaky-features.txt"} {
		merged, err := os.ReadFile(filepath.Join(outdir, list))
		if err != nil {
			t.Fatalf("merged %s missing: %v", list, err)
		}
		var want strings.Builder
		for _, shard := range []string{shard1, shard2} {
			data, err := os.ReadFile(filepath.Join(shard, list))
			if err != nil {
				t.Fatalf("read %s/%s: %v", shard, list, err)
			}
			want.Write(data)
		}
		if string(merged) != want.String() {
			t.Errorf("merged %s = %q, want the shards' lists concatenated in shard order %q (a shard's flaky entries were lost, duplicated or reordered)", list, merged, want.String())
		}
	}

	// Allure union: the native features results were copied, and the merged
	// unit conversion produced exactly one final result per flaky test (plus
	// its failed retry), with no duplicate from a shard's own unit conversion.
	results := readAllureResults(t, filepath.Join(outdir, "allure-results"))
	native := 0
	unitFinal := map[string]int{}
	for _, r := range results {
		switch r.group() {
		case "features":
			if strings.HasPrefix(r.HistoryID, "features:Scenario#") {
				native++
			}
		case "unit":
			if r.Status == "passed" {
				unitFinal[r.HistoryID]++
			}
		}
	}
	if native != 2 {
		t.Errorf("merged allure-results has %d native features results, want 2 (both shards' native results copied)", native)
	}
	for _, name := range []string{"TestFlakyOnce", "TestFlakyOnceB"} {
		hits := 0
		for hist, n := range unitFinal {
			if strings.HasSuffix(hist, "#"+name) {
				hits += n
			}
		}
		if hits != 1 {
			t.Errorf("merged allure-results has %d passed unit results for %s, want 1 (a shard's own unit conversion must not duplicate the merged one)", hits, name)
		}
	}
}

// TestMergeShScrubsEveryDeckNameShape: ci/merge.sh promises the same
// scrub as ci/suite.sh -- every inherited DECK_* variable, of any name
// shape, is gone before any workload child (`go tool covdata`,
// ci/junitflaky, ci/junit2allure). merge.sh sets no per-invocation
// DECK_* controls of its own, so no recorded `go` child may see any
// DECK_* at all. The script and the recording wrapper run under bash:
// dash drops non-identifier environment entries at import, so only
// bash actually meets them and the env -u drop is genuinely exercised.
func TestMergeShScrubsEveryDeckNameShape(t *testing.T) {
	module := setupMergeFixture(t)
	shard1 := filepath.Join(module, "shard1")
	shard2 := filepath.Join(module, "shard2")
	seedCoverageShard(t, module, "a", shard1)
	seedCoverageShard(t, module, "b", shard2)
	outdir := filepath.Join(module, "out")

	wrapperDir, recordFile := recordingGoWrapperShell(t, "/bin/bash")
	env := mergeEnv(
		"DECK_9LEAK=leaked-digit-leading",
		"DECK_=leaked-empty-suffix",
		"DECK_BAD-NAME=leaked-non-identifier",
		"PATH="+wrapperDir+":"+os.Getenv("PATH"),
		"SUITECHECK_GO_RECORD="+recordFile,
	)
	args := append([]string{filepath.Join(module, "ci", "merge.sh"), outdir}, shard1, shard2)
	cmd := exec.Command("bash", args...)
	cmd.Dir = module
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ci/merge.sh failed: %v\n%s", err, out)
	}
	for _, inv := range parseGoRecords(t, recordFile, out) {
		if len(inv.deckEnv) != 0 {
			t.Errorf("go %v saw DECK_* environment %v; every inherited DECK_* must be scrubbed before every workload child", inv.args, inv.deckEnv)
		}
	}
	assertPresent(t, filepath.Join(outdir, "coverage-merged.out"), false)
}
