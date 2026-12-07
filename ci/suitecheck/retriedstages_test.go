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
