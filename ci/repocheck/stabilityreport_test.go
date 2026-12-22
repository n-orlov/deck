// stabilityreport_test.go (task 011, R478): the CI summary page's nightly
// stability section (ci/summary-page.sh, from ci/jenkins-report.sh's inputs)
// must show a verdict for EACH of the three expected runs
// -- 1, 2 and 3 -- and ONE `stability: N/3 passed` line counted per run from
// the ci-results/stability logs (ci/stability-verdicts.sh adds the shards'
// logs up into one). A run can exhaust both tries
// before ci/stability.sh writes a summary.log (ci/jenkins-image.sh fails,
// the node is lost): its verdict row is then FAIL (no results) and it counts
// against N/3. A missing log never silently shrinks the table to the runs
// that happened to write one, and a nightly build with no logs at all still
// gets the section and `stability: 0/3 passed` (CI_NIGHTLY, set by Prepare;
// a partial ONLY_STAGES build never merges, so it makes no claim). Runs the
// real script over fixture results dirs; fails at the parent, whose section
// lists only the runs with logs and vanishes entirely without any.
package repocheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// stabilityReportEnv is the script's environment with the run's own
// DECK_*/CI_NIGHTLY/ONLY_STAGES/BUILD_URL leakage scrubbed, plus the
// caller's overrides -- the report must not depend on ambient variables.
func stabilityReportEnv(extra ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "DECK_") || name == "CI_NIGHTLY" || name == "ONLY_STAGES" || name == "BUILD_URL" {
			continue
		}
		env = append(env, kv)
	}
	return append(env, extra...)
}

// runStabilityReport runs ci/jenkins-report.sh over outdir in a scratch
// workdir, then ci/summary-page.sh over its report inputs, and returns the
// rendered CI summary page.
func runStabilityReport(t *testing.T, outdir string, env ...string) string {
	t.Helper()
	root, err := repositoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	workdir := t.TempDir()
	cmd := exec.Command("sh", filepath.Join(root, "ci", "jenkins-report.sh"), outdir)
	cmd.Dir = workdir
	cmd.Env = stabilityReportEnv(env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ci/jenkins-report.sh: %v\n%s", err, out)
	}
	cmd = exec.Command("sh", filepath.Join(root, "ci", "summary-page.sh"), outdir, filepath.Join(workdir, "ci-summary"))
	cmd.Dir = workdir
	cmd.Env = stabilityReportEnv(env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ci/summary-page.sh: %v\n%s", err, out)
	}
	html, err := os.ReadFile(filepath.Join(workdir, "ci-summary", "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	return string(html)
}

// writeStabilityLog writes one run's summary.log the way ci/stability.sh
// leaves it: one deck-stability.* dir per run under <outdir>/stability/.
func writeStabilityLog(t *testing.T, outdir string, run int, verdict string) {
	t.Helper()
	dir := filepath.Join(outdir, "stability", "deck-stability.run"+strconv.Itoa(run))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	log := "=== RUN " + strconv.Itoa(run) + " ===\n" +
		"=== RUN " + strconv.Itoa(run) + ": " + verdict + " (exit 0) ===\n"
	if err := os.WriteFile(filepath.Join(dir, "summary.log"), []byte(log), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestJenkinsReportStabilityVerdictForEveryExpectedRun: run 1 PASS, run 2
// FAIL, run 3 wrote no log -- the table still lists all three verdicts (run
// 3 a FAIL, no-results row) and the one count line says 1/3, never 1/2 or a
// two-row table.
func TestJenkinsReportStabilityVerdictForEveryExpectedRun(t *testing.T) {
	outdir := t.TempDir()
	writeStabilityLog(t, outdir, 1, "PASS")
	writeStabilityLog(t, outdir, 2, "FAIL")
	page := runStabilityReport(t, outdir)
	if !strings.Contains(page, "<h2>Nightly stability (three runs of every shard)</h2>") {
		t.Fatal("the CI summary has no nightly stability section")
	}
	for _, w := range []string{
		`<tr><td class="num">1</td><td><span class="badge ok">PASS</span>`,
		`<tr><td class="num">2</td><td><span class="badge bad">FAIL</span>`,
		`<tr><td class="num">3</td><td><span class="badge bad">FAIL</span> (no results: run 3 wrote no summary.log)`,
	} {
		if !strings.Contains(page, w) {
			t.Errorf("the stability table lacks the verdict row %q: every expected run gets a verdict, a missing log is a FAIL (no results)", w)
		}
	}
	if n := strings.Count(page, "stability: "); n != 1 {
		t.Errorf("the page carries %d `stability: ` count lines, want exactly one", n)
	}
	if !strings.Contains(page, "stability: 1/3 passed") {
		t.Error("the count line is not `stability: 1/3 passed`: the run without a log counts against the three")
	}
}

// TestJenkinsReportStabilityNoLogsStillThreeVerdicts: a nightly build
// (CI_NIGHTLY=true, ONLY_STAGES empty) where no run produced a log -- every
// run exhausted both tries before ci/stability.sh ran -- still gets the
// section, three FAIL (no results) verdicts and `stability: 0/3 passed`.
func TestJenkinsReportStabilityNoLogsStillThreeVerdicts(t *testing.T) {
	page := runStabilityReport(t, t.TempDir(), "CI_NIGHTLY=true")
	if !strings.Contains(page, "<h2>Nightly stability (three runs of every shard)</h2>") {
		t.Fatal("a nightly build with no stability logs has no stability section: the three expected verdicts vanished")
	}
	for n := 1; n <= 3; n++ {
		row := `<tr><td class="num">` + strconv.Itoa(n) + `</td><td><span class="badge bad">FAIL</span> (no results: run ` + strconv.Itoa(n) + ` wrote no summary.log)`
		if !strings.Contains(page, row) {
			t.Errorf("the stability table lacks the no-results verdict row for run %d", n)
		}
	}
	if !strings.Contains(page, "stability: 0/3 passed") {
		t.Error("the count line is not `stability: 0/3 passed` with no logs on a nightly build")
	}
}

// TestJenkinsReportStabilityAllThreePass: three PASS logs render three PASS
// verdicts and `stability: 3/3 passed`.
func TestJenkinsReportStabilityAllThreePass(t *testing.T) {
	outdir := t.TempDir()
	for n := 1; n <= 3; n++ {
		writeStabilityLog(t, outdir, n, "PASS")
	}
	page := runStabilityReport(t, outdir)
	if n := strings.Count(page, `<span class="badge ok">PASS</span>`); n != 3 {
		t.Errorf("the stability table shows %d PASS verdicts, want three", n)
	}
	if !strings.Contains(page, "stability: 3/3 passed") {
		t.Error("the count line is not `stability: 3/3 passed` with three PASS logs")
	}
}

// TestJenkinsReportStabilitySilentOutsideNightly: a push build (no
// CI_NIGHTLY, no logs) makes no stability claim -- no section, no count
// line -- and a partial nightly build (ONLY_STAGES set, never merged) makes
// none either.
func TestJenkinsReportStabilitySilentOutsideNightly(t *testing.T) {
	for _, env := range [][]string{nil, {"CI_NIGHTLY=true", "ONLY_STAGES=stability-unit-01"}} {
		page := runStabilityReport(t, t.TempDir(), env...)
		if strings.Contains(page, "Nightly stability") || strings.Contains(page, "stability: ") {
			t.Errorf("a build with no merged stability results (env %v) claims stability verdicts: %s", env, page)
		}
	}
}
