package suitecheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestJenkinsReportListsRetriedStages (task 008, R475): ci/jenkins-report.sh
// renders the retried-stages record (retried-stages.txt, written by the
// Jenkinsfile's reports node from twoTries' retriedStages) as a "Retried
// stages" section of the CI summary -- stage, failed node, passed node, first
// error line -- so a stage that passed only on its second try is reported on
// the build's CI summary page, not only echoed to the console. Runs the real
// script over a results dir carrying the record; fails at the parent, whose
// script has no such section. The fields are HTML-escaped.
func TestJenkinsReportListsRetriedStages(t *testing.T) {
	root, err := repositoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	outdir := t.TempDir()
	record := "unit-02\tnovember\tdecember\tscript returned exit code 1\n" +
		"features-01\tjanuary\tfebruary\tTimeout has been exceeded\n" +
		"lint\tmarch\tapril\tgolangci: <err> & more\n"
	if err := os.WriteFile(filepath.Join(outdir, "retried-stages.txt"), []byte(record), 0o644); err != nil {
		t.Fatal(err)
	}
	workdir := t.TempDir()
	cmd := exec.Command("sh", filepath.Join(root, "ci", "jenkins-report.sh"), outdir)
	cmd.Dir = workdir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ci/jenkins-report.sh: %v\n%s", err, out)
	}
	html, err := os.ReadFile(filepath.Join(workdir, "ci-summary", "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	page := string(html)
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

// TestJenkinsReportRetriedStagesNone (task 008, R475): with no retried-stages
// record the CI summary still carries the section, saying no stage needed a
// second try -- the report never fails on the missing file.
func TestJenkinsReportRetriedStagesNone(t *testing.T) {
	root, err := repositoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	outdir := t.TempDir()
	workdir := t.TempDir()
	cmd := exec.Command("sh", filepath.Join(root, "ci", "jenkins-report.sh"), outdir)
	cmd.Dir = workdir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ci/jenkins-report.sh: %v\n%s", err, out)
	}
	html, err := os.ReadFile(filepath.Join(workdir, "ci-summary", "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	page := string(html)
	if !strings.Contains(page, "<h2>Retried stages</h2>") {
		t.Fatal("the CI summary has no Retried stages section")
	}
	if !strings.Contains(page, "every stage passed on its first try") {
		t.Error("the empty Retried stages section does not say no stage needed a second try")
	}
}

// TestRetriedRefreshPublishesTheFinalRecord (cure-01-02, R475): the reports
// node's summary is written before the later post nodes run, so the build's
// last node blocks ('retry record' then 'summary publish', post cleanup
// after Telegram) refresh the published summary from the FINAL record via
// ci/retried-refresh.sh: the post nodes' own recoveries (reports, release
// candidate, Telegram, retry record) replace the earlier section, and every
// other part of the summary is left as the reports node built it. Runs the
// real scripts: build a summary with an early record, then refresh with the
// complete one.
func TestRetriedRefreshPublishesTheFinalRecord(t *testing.T) {
	root, err := repositoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	outdir := t.TempDir()
	early := "unit-02\tnovember\tdecember\tscript returned exit code 1\n"
	if err := os.WriteFile(filepath.Join(outdir, "retried-stages.txt"), []byte(early), 0o644); err != nil {
		t.Fatal(err)
	}
	workdir := t.TempDir()
	cmd := exec.Command("sh", filepath.Join(root, "ci", "jenkins-report.sh"), outdir)
	cmd.Dir = workdir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ci/jenkins-report.sh: %v\n%s", err, out)
	}
	final := early +
		"reports\techo\tgolf\tCheckout failed\n" +
		"release candidate\tgolf\techo\tDECK_CI_SHA is not a full commit sha\n" +
		"Telegram\techo\tgolf\tnotifyTelegram failed\n" +
		"retry record\tgolf\techo\tunstash failed\n"
	record := filepath.Join(outdir, "retried-stages-final.txt")
	if err := os.WriteFile(record, []byte(final), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd = exec.Command("sh", filepath.Join(root, "ci", "retried-refresh.sh"), filepath.Join(workdir, "ci-summary"), record)
	cmd.Dir = workdir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ci/retried-refresh.sh: %v\n%s", err, out)
	}
	html, err := os.ReadFile(filepath.Join(workdir, "ci-summary", "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	page := string(html)
	for _, w := range []string{
		"unit-02", "november", "december",
		"reports", "release candidate", "Telegram", "retry record",
		"Checkout failed", "notifyTelegram failed",
	} {
		if !strings.Contains(page, w) {
			t.Errorf("the refreshed summary lacks %q: the final record's recoveries must all be published", w)
		}
	}
	if n := strings.Count(page, "<h2>Retried stages</h2>"); n != 1 {
		t.Errorf("the refreshed summary has %d Retried stages sections, want 1: the refresh replaces the section, never appends a second", n)
	}
	// The rest of the summary survives the refresh untouched.
	for _, w := range []string{"<h2>Suite</h2>", "<h2>Quality gates</h2>", "</body></html>"} {
		if !strings.Contains(page, w) {
			t.Errorf("the refreshed summary lost %q: only the Retried stages section may change", w)
		}
	}
}

// TestRetriedRefreshEmptyRecordClearsTheSection (cure-01-02, R475): a second
// try that FAILS is not a recovery -- twoTries removes its provisional
// record -- so the final publication of an empty record must leave the
// "(none)" section, never a stale recovery row from an earlier attempt.
func TestRetriedRefreshEmptyRecordClearsTheSection(t *testing.T) {
	root, err := repositoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	outdir := t.TempDir()
	early := "reports\techo\tgolf\tCheckout failed\n"
	if err := os.WriteFile(filepath.Join(outdir, "retried-stages.txt"), []byte(early), 0o644); err != nil {
		t.Fatal(err)
	}
	workdir := t.TempDir()
	cmd := exec.Command("sh", filepath.Join(root, "ci", "jenkins-report.sh"), outdir)
	cmd.Dir = workdir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ci/jenkins-report.sh: %v\n%s", err, out)
	}
	empty := filepath.Join(outdir, "retried-stages-final.txt")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	cmd = exec.Command("sh", filepath.Join(root, "ci", "retried-refresh.sh"), filepath.Join(workdir, "ci-summary"), empty)
	cmd.Dir = workdir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ci/retried-refresh.sh: %v\n%s", err, out)
	}
	html, err := os.ReadFile(filepath.Join(workdir, "ci-summary", "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	page := string(html)
	if !strings.Contains(page, "every stage passed on its first try") {
		t.Error("the refreshed summary does not say no stage needed a second try: a failed retry's provisional row survived")
	}
	if strings.Contains(page, "Checkout failed") {
		t.Error("the refreshed summary still carries the failed retry's row: the final record is empty")
	}
}

// TestRetriedRefreshMissingSummaryPublishesTheRecord (cure-01-02, R475;
// rewritten from TestRetriedRefreshNoSummary, which pinned the opposite of
// the criterion): when the reports node failed on BOTH tries before it
// produced a summary, a later post node's recovery must still reach a
// published CI summary -- ci/retried-refresh.sh CREATES a minimal page
// carrying the final record instead of exiting without one. The covering
// node is ci/retried-refresh.sh's missing-index branch, run by the 'retry
// record' and 'summary publish' post nodes. Runs the real script: no
// ci-summary dir, a nonempty record -> an index.html with every field of
// every row; a second refresh of the created page replaces the section
// without losing the page tail.
func TestRetriedRefreshMissingSummaryPublishesTheRecord(t *testing.T) {
	root, err := repositoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	workdir := t.TempDir()
	record := filepath.Join(workdir, "retried-stages.txt")
	first := "Telegram\tprobe-spare\tbuilt-in\tnotifyTelegram failed\n"
	if err := os.WriteFile(record, []byte(first), 0o644); err != nil {
		t.Fatal(err)
	}
	summary := filepath.Join(workdir, "ci-summary")
	cmd := exec.Command("sh", filepath.Join(root, "ci", "retried-refresh.sh"), summary, record)
	cmd.Dir = workdir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ci/retried-refresh.sh with no summary: %v\n%s", err, out)
	}
	html, err := os.ReadFile(filepath.Join(summary, "index.html"))
	if err != nil {
		t.Fatalf("the refresh published no summary although the record is nonempty: a late recovery after the reports node died would be invisible (%v)", err)
	}
	page := string(html)
	for _, w := range []string{"<h2>Retried stages</h2>", "Telegram", "probe-spare", "built-in", "notifyTelegram failed"} {
		if !strings.Contains(page, w) {
			t.Errorf("the created summary lacks %q: it must carry the final record's stage, failed node, passed node and first error", w)
		}
	}
	// A second refresh (the 'summary publish' node re-renders the settled
	// record) replaces the section of the created page and keeps its tail.
	final := first + "retry record\tbuilt-in\tprobe-spare\tarchive failed\n"
	if err := os.WriteFile(record, []byte(final), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd = exec.Command("sh", filepath.Join(root, "ci", "retried-refresh.sh"), summary, record)
	cmd.Dir = workdir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("second refresh of the created summary: %v\n%s", err, out)
	}
	html, err = os.ReadFile(filepath.Join(summary, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	page = string(html)
	if n := strings.Count(page, "<h2>Retried stages</h2>"); n != 1 {
		t.Errorf("the re-refreshed created page has %d Retried stages sections, want 1", n)
	}
	for _, w := range []string{"retry record", "archive failed", "</body></html>"} {
		if !strings.Contains(page, w) {
			t.Errorf("the re-refreshed created page lacks %q: the section is replaced, the page tail survives", w)
		}
	}
}

// TestRetriedRefreshMissingSummaryEmptyRecordStaysMissing (cure-01-02,
// R475): with no summary AND no recovery there is nothing to publish -- the
// refresh stays a no-op and never invents a page or fails the publication
// node.
func TestRetriedRefreshMissingSummaryEmptyRecordStaysMissing(t *testing.T) {
	root, err := repositoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	workdir := t.TempDir()
	record := filepath.Join(workdir, "retried-stages.txt")
	if err := os.WriteFile(record, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", filepath.Join(root, "ci", "retried-refresh.sh"), filepath.Join(workdir, "ci-summary"), record)
	cmd.Dir = workdir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ci/retried-refresh.sh with no summary and an empty record: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(workdir, "ci-summary", "index.html")); !os.IsNotExist(err) {
		t.Error("the refresh invented a summary with no recovery to publish")
	}
}
