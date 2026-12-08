package suitecheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// runSummaryPage runs the real report chain over outdir in a scratch
// workdir: ci/jenkins-report.sh builds the report inputs (summary.md,
// counts.txt), then ci/summary-page.sh renders the CI summary page from them
// and the retried-stages record. Returns the rendered page.
func runSummaryPage(t *testing.T, outdir string) string {
	t.Helper()
	root, err := repositoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	workdir := t.TempDir()
	cmd := exec.Command("sh", filepath.Join(root, "ci", "jenkins-report.sh"), outdir)
	cmd.Dir = workdir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ci/jenkins-report.sh: %v\n%s", err, out)
	}
	// The page is generated ONCE, by ci/summary-page.sh at publication time
	// (R475): the report inputs carry no index.html of their own.
	if _, err := os.Stat(filepath.Join(workdir, "ci-summary", "index.html")); !os.IsNotExist(err) {
		t.Fatal("ci/jenkins-report.sh rendered a CI summary page: the page must be generated once, by ci/summary-page.sh from the settled record")
	}
	cmd = exec.Command("sh", filepath.Join(root, "ci", "summary-page.sh"), outdir, filepath.Join(workdir, "ci-summary"))
	cmd.Dir = workdir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ci/summary-page.sh: %v\n%s", err, out)
	}
	html, err := os.ReadFile(filepath.Join(workdir, "ci-summary", "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	return string(html)
}

// TestSummaryPageListsRetriedStages (R475): ci/summary-page.sh renders the
// retried-stages record (retried-stages.txt, written by the Jenkinsfile's
// 'CI summary' node from twoTries' settled retriedStages) as a "Retried
// stages" section of the CI summary -- stage, failed node, passed node,
// first error line -- so a stage that passed only on its second try is
// reported on the build's CI summary page, not only echoed to the console.
// Runs the real scripts over a results dir carrying the record; fails at the
// parent, which has no ci/summary-page.sh. The fields are HTML-escaped.
func TestSummaryPageListsRetriedStages(t *testing.T) {
	outdir := t.TempDir()
	record := "unit-02\tnovember\tdecember\tscript returned exit code 1\n" +
		"features-01\tjanuary\tfebruary\tTimeout has been exceeded\n" +
		"lint\tmarch\tapril\tgolangci: <err> & more\n"
	if err := os.WriteFile(filepath.Join(outdir, "retried-stages.txt"), []byte(record), 0o644); err != nil {
		t.Fatal(err)
	}
	page := runSummaryPage(t, outdir)
	if !strings.Contains(page, "<h2>Retried stages</h2>") {
		t.Fatal("the CI summary has no Retried stages section: the retried-stages record never reaches it")
	}
	for _, w := range []string{
		"unit-02", "november", "december", "script returned exit code 1",
		"features-01", "january", "february", "Timeout has been exceeded",
		"lint", "march", "april",
	} {
		if !strings.Contains(page, w) {
			t.Errorf("the Retried stages section lacks %q", w)
		}
	}
	// The first error line's HTML metacharacters are escaped.
	for _, w := range []string{"&lt;err&gt;", "&amp; more"} {
		if !strings.Contains(page, w) {
			t.Errorf("the Retried stages section does not escape %q", w)
		}
	}
}

// TestSummaryPageRetriedStagesNone (R475): with no retried-stages record the
// CI summary still carries the section, saying no stage needed a second try
// -- the report never fails on the missing file.
func TestSummaryPageRetriedStagesNone(t *testing.T) {
	page := runSummaryPage(t, t.TempDir())
	if !strings.Contains(page, "<h2>Retried stages</h2>") {
		t.Fatal("the CI summary has no Retried stages section")
	}
	if !strings.Contains(page, "every stage passed on its first try") {
		t.Error("the empty Retried stages section does not say no stage needed a second try")
	}
}

// TestSummaryPageListsSettledPostNodeRecoveries (R475): the page is rendered
// once from the SETTLED record, after every other node block has finished,
// so the post nodes' own recoveries reach it too -- a Telegram recovery and
// a stability run recovery beside the reports and release-candidate rows,
// each with all four fields, in ONE section, with the rest of the page
// intact. Fails at the parent, which has no ci/summary-page.sh.
func TestSummaryPageListsSettledPostNodeRecoveries(t *testing.T) {
	outdir := t.TempDir()
	record := "unit-02\tnovember\tdecember\tscript returned exit code 1\n" +
		"stability run 2\tfoxtrot\thotel\tTimeout has been exceeded\n" +
		"reports\techo\tgolf\tCheckout failed\n" +
		"release candidate\tgolf\techo\tarchive failed\n" +
		"Telegram\techo\tgolf\tnotifyTelegram failed\n"
	if err := os.WriteFile(filepath.Join(outdir, "retried-stages.txt"), []byte(record), 0o644); err != nil {
		t.Fatal(err)
	}
	page := runSummaryPage(t, outdir)
	for _, w := range []string{
		"unit-02", "november", "december",
		"stability run 2", "foxtrot", "hotel",
		"reports", "release candidate", "Telegram",
		"Checkout failed", "archive failed", "notifyTelegram failed",
	} {
		if !strings.Contains(page, w) {
			t.Errorf("the settled summary lacks %q: every recovery settled before the render must be published", w)
		}
	}
	if n := strings.Count(page, "<h2>Retried stages</h2>"); n != 1 {
		t.Errorf("the summary has %d Retried stages sections, want 1: the page is generated once from the settled record", n)
	}
	for _, w := range []string{"<h2>Suite</h2>", "<h2>Quality gates</h2>", "</body></html>"} {
		if !strings.Contains(page, w) {
			t.Errorf("the summary lost %q: the whole page is rendered from the report inputs", w)
		}
	}
}
