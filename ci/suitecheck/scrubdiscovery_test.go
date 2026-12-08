// Workload-child scrub tests (cure-01-03, R472): the DECK_* scrub in
// ci/suite.sh must precede EVERY workload child the script spawns --
// including the default `go list ./...` package discovery, which used to
// run at selector-capture time, ahead of the scrub, so a leaked
// DECK_GODOG_PATHS (or any other DECK_*) from the caller's shell reached
// it. These tests run the real ci/suite.sh against the selectfixture
// module with a recording `go` wrapper ahead of the real toolchain on
// PATH: every invocation of `go` (discovery, gotestsum, the nested
// `go test` children gotestsum spawns, junitflaky/junit2allure, covdata)
// appends its own argv and every DECK_* variable it sees to a record
// file, then execs the real go. The record carrier is deliberately NOT
// DECK_*-prefixed, so the scrub under test cannot remove it.
//
// Each test fails at the parent commit (e9d583a3277): there the `go list`
// child still inherits the seeded leak. The first test is the review
// finding's own example (a leaked DECK_GODOG_PATHS reaching default
// package discovery); the other two are further cases of the same rule
// the finding did not list: other leaked DECK_* names (including one
// colliding with a control the script sets itself per invocation), and
// an explicit per-pass selection riding ONLY its own pass while a leak
// of the very same variable is scrubbed everywhere else.
//
// The cure-01-03 retry adds the name-shape cases: the scrub's old pattern
// (DECK_[A-Za-z_][A-Za-z0-9_]*) required a letter or underscore right
// after DECK_, so digit-leading suffixes (DECK_9SELECTOR) and the empty
// suffix (DECK_) -- the review's own probe seeds -- reached every child,
// and environment entries whose names are not valid shell identifiers
// (DECK_FOO-BAR, plantable only through env(1)) could not be unset at all.
// The tests below pin the widened rule: EVERY inherited DECK_* name, of
// any suffix shape, is scrubbed before every workload child.
package suitecheck

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// goRecordTemplate is the recording wrapper. SUITECHECK_GO_RECORD is not
// a DECK_* name, so the scrub leaves it alone; the wrapper records argv
// (one [arg] per word) plus every DECK_* variable and the CI_SCRUB_REEXEC
// scrub-guard marker present in its own environment, then execs the real
// toolchain so the suite still runs. The marker is recorded because no
// workload child may ever see it either: the scripts unset it (inherited
// or their own) before spawning anything.
const goRecordTemplate = `#!%s
{
    printf 'ARGS:'
    for a in "$@"; do printf ' [%%s]' "$a"; done
    printf '\n'
    env | grep -E '^DECK_|^CI_SCRUB_REEXEC=' || true
    printf 'END\n'
} >> "$SUITECHECK_GO_RECORD"
exec "%s" "$@"
`

// goInvocation is one recorded `go` child: its argv and the DECK_*
// environment it saw.
type goInvocation struct {
	args    []string
	deckEnv map[string]string
}

func (g goInvocation) hasArg(want string) bool {
	for _, a := range g.args {
		if a == want {
			return true
		}
	}
	return false
}

var goRecordArgPattern = regexp.MustCompile(`\[([^\]]*)\]`)

// recordingGoWrapperShell writes the recording `go` wrapper (running
// under the given shell) into a fresh dir and returns that dir plus the
// record file path. Prepend the dir to PATH (last duplicate key wins in
// exec) to record every `go` child. A /bin/sh (dash) wrapper drops
// non-identifier environment entries at import, so recording those needs
// a /bin/bash wrapper.
func recordingGoWrapperShell(t *testing.T, shell string) (string, string) {
	t.Helper()
	realGo, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("go toolchain not on PATH: %v", err)
	}
	wrapperDir := t.TempDir()
	script := fmt.Sprintf(goRecordTemplate, shell, realGo)
	if err := os.WriteFile(filepath.Join(wrapperDir, "go"), []byte(script), 0o755); err != nil {
		t.Fatalf("writing go wrapper: %v", err)
	}
	return wrapperDir, filepath.Join(t.TempDir(), "go-records.log")
}

// parseGoRecords reads the wrapper's record file into invocations.
func parseGoRecords(t *testing.T, recordFile string, suiteOut []byte) []goInvocation {
	t.Helper()
	raw, err := os.ReadFile(recordFile)
	if err != nil {
		t.Fatalf("recording go wrapper never ran (no record file): %v\nsuite output:\n%s", err, suiteOut)
	}
	var invocations []goInvocation
	for _, rec := range strings.Split(string(raw), "END\n") {
		rec = strings.TrimSpace(rec)
		if rec == "" {
			continue
		}
		lines := strings.Split(rec, "\n")
		if !strings.HasPrefix(lines[0], "ARGS:") {
			t.Fatalf("malformed go record (no ARGS line): %q", rec)
		}
		inv := goInvocation{deckEnv: map[string]string{}}
		for _, m := range goRecordArgPattern.FindAllStringSubmatch(lines[0], -1) {
			inv.args = append(inv.args, m[1])
		}
		for _, line := range lines[1:] {
			if k, v, ok := strings.Cut(line, "="); ok {
				inv.deckEnv[k] = v
			}
		}
		invocations = append(invocations, inv)
	}
	if len(invocations) == 0 {
		t.Fatalf("recording go wrapper logged no invocations\nsuite output:\n%s", suiteOut)
	}
	return invocations
}

// runRecordingSelectFixture is runSelectFixture with the recording `go`
// wrapper prepended to PATH; it returns the fixture run plus every `go`
// invocation the script (and gotestsum underneath it) made.
func runRecordingSelectFixture(t *testing.T, extraEnv ...string) (selectFixtureRun, []goInvocation) {
	t.Helper()
	return runRecordingSelectFixtureShell(t, "sh", "/bin/sh", extraEnv...)
}

// runRecordingSelectFixtureShell is runRecordingSelectFixture with the
// script's shell and the wrapper's shell chosen (see
// runSelectFixtureSeededShell and recordingGoWrapperShell).
func runRecordingSelectFixtureShell(t *testing.T, scriptShell, wrapperShell string, extraEnv ...string) (selectFixtureRun, []goInvocation) {
	t.Helper()
	wrapperDir, recordFile := recordingGoWrapperShell(t, wrapperShell)

	// Appended last, so this PATH wins over the inherited one (exec
	// keeps the last value of a duplicated key).
	env := make([]string, 0, len(extraEnv)+2)
	env = append(env, extraEnv...)
	env = append(env,
		"PATH="+wrapperDir+":"+os.Getenv("PATH"),
		"SUITECHECK_GO_RECORD="+recordFile,
	)
	run := runSelectFixtureSeededShell(t, scriptShell, nil, env...)
	return run, parseGoRecords(t, recordFile, run.out)
}

// requireGoInvocation returns the single recorded invocation matching
// pred, failing the test when there is none (or more than one).
func requireGoInvocation(t *testing.T, invs []goInvocation, what string, pred func(goInvocation) bool) goInvocation {
	t.Helper()
	var found []goInvocation
	for _, inv := range invs {
		if pred(inv) {
			found = append(found, inv)
		}
	}
	if len(found) != 1 {
		t.Fatalf("want exactly one %s invocation, got %d (of %d recorded)", what, len(found), len(invs))
	}
	return found[0]
}

func isDiscovery(inv goInvocation) bool {
	return len(inv.args) > 0 && inv.args[0] == "list"
}

func isUnitGotestsum(inv goInvocation) bool {
	return len(inv.args) > 0 && inv.args[0] == "run" && inv.hasArg("--rerun-fails=1")
}

func isFeaturesGotestsum(inv goInvocation) bool {
	return len(inv.args) > 0 && inv.args[0] == "run" && inv.hasArg("./features/")
}

// TestSuiteScriptDefaultPackageDiscoveryScrubsLeakedSelector is the
// review finding's own example: with no DECK_CI_GO_PACKAGES set, the
// default `go list ./...` discovery must not see a DECK_GODOG_PATHS
// leaked from the caller's shell -- and with no explicit selection made,
// no `go` child at all may see one.
func TestSuiteScriptDefaultPackageDiscoveryScrubsLeakedSelector(t *testing.T) {
	run, invs := runRecordingSelectFixture(t, "DECK_GODOG_PATHS=unexpected-fixture.feature")
	if run.err != nil {
		t.Fatalf("whole-suite ci/suite.sh exited non-zero: %v\n%s", run.err, run.out)
	}
	discovery := requireGoInvocation(t, invs, "go list ./... discovery", isDiscovery)
	if v, ok := discovery.deckEnv["DECK_GODOG_PATHS"]; ok {
		t.Errorf("default package discovery saw leaked DECK_GODOG_PATHS=%q; the scrub must precede `go list`", v)
	}
	for _, inv := range invs {
		if v, ok := inv.deckEnv["DECK_GODOG_PATHS"]; ok {
			t.Errorf("go %v saw DECK_GODOG_PATHS=%q; no selection was made, so no child may carry one", inv.args, v)
		}
	}
}

// TestSuiteScriptDefaultDiscoveryScrubsEveryLeakedDeckVar: the same rule
// for other leaked names -- a DECK_HOME, an arbitrary DECK_SEED_PROBE,
// and a DECK_GODOG_JUNIT colliding with a control the script sets itself
// per invocation. Discovery sees no DECK_* at all; the leak reaches no
// child; the features pass's DECK_GODOG_JUNIT is the script's own value,
// never the leaked one.
func TestSuiteScriptDefaultDiscoveryScrubsEveryLeakedDeckVar(t *testing.T) {
	run, invs := runRecordingSelectFixture(t,
		"DECK_HOME=/nonexistent-leak",
		"DECK_SEED_PROBE=leaked-value",
		"DECK_GODOG_JUNIT=/nonexistent-leak/junit.xml",
	)
	if run.err != nil {
		t.Fatalf("whole-suite ci/suite.sh exited non-zero: %v\n%s", run.err, run.out)
	}
	discovery := requireGoInvocation(t, invs, "go list ./... discovery", isDiscovery)
	if len(discovery.deckEnv) != 0 {
		t.Errorf("default package discovery saw DECK_* environment %v, want none", discovery.deckEnv)
	}
	for _, inv := range invs {
		for _, name := range []string{"DECK_HOME", "DECK_SEED_PROBE"} {
			if v, ok := inv.deckEnv[name]; ok {
				t.Errorf("go %v saw leaked %s=%q", inv.args, name, v)
			}
		}
	}
	unit := requireGoInvocation(t, invs, "unit gotestsum", isUnitGotestsum)
	if v, ok := unit.deckEnv["DECK_GODOG_JUNIT"]; ok {
		t.Errorf("unit pass saw leaked DECK_GODOG_JUNIT=%q; the features-only control must not reach it", v)
	}
	features := requireGoInvocation(t, invs, "features gotestsum", isFeaturesGotestsum)
	want := filepath.Join(run.outdir, "junit-features.xml")
	if got := features.deckEnv["DECK_GODOG_JUNIT"]; got != want {
		t.Errorf("features pass saw DECK_GODOG_JUNIT=%q, want the script's own per-invocation value %q (the leak must be replaced, not inherited)", got, want)
	}
}

// TestSuiteScriptExplicitSelectionRidesOnlyItsOwnPassWhileLeakIsScrubbed:
// with default discovery still in play, an explicit DECK_CI_FEATURES_PATHS
// selection reaches the features pass as DECK_GODOG_PATHS while a leak of
// the very same variable (and a DECK_HOME) is scrubbed from discovery,
// the unit pass and every other child.
func TestSuiteScriptExplicitSelectionRidesOnlyItsOwnPassWhileLeakIsScrubbed(t *testing.T) {
	run, invs := runRecordingSelectFixture(t,
		"DECK_CI_FEATURES_PATHS=alpha.feature",
		"DECK_GODOG_PATHS=leaked.feature",
		"DECK_HOME=/nonexistent-leak",
	)
	if run.err != nil {
		t.Fatalf("selected ci/suite.sh exited non-zero: %v\n%s", run.err, run.out)
	}
	discovery := requireGoInvocation(t, invs, "go list ./... discovery", isDiscovery)
	if _, ok := discovery.deckEnv["DECK_GODOG_PATHS"]; ok {
		t.Errorf("default package discovery saw DECK_GODOG_PATHS=%q, want it scrubbed", discovery.deckEnv["DECK_GODOG_PATHS"])
	}
	unit := requireGoInvocation(t, invs, "unit gotestsum", isUnitGotestsum)
	if v, ok := unit.deckEnv["DECK_GODOG_PATHS"]; ok {
		t.Errorf("unit pass saw DECK_GODOG_PATHS=%q; the features selection must not reach it", v)
	}
	features := requireGoInvocation(t, invs, "features gotestsum", isFeaturesGotestsum)
	if got := features.deckEnv["DECK_GODOG_PATHS"]; got != "alpha.feature" {
		t.Errorf("features pass saw DECK_GODOG_PATHS=%q, want the captured selection \"alpha.feature\"", got)
	}
	for _, inv := range invs {
		if v, ok := inv.deckEnv["DECK_HOME"]; ok {
			t.Errorf("go %v saw leaked DECK_HOME=%q", inv.args, v)
		}
	}
	// The fixture's own test process confirms what actually executed.
	if got := readProbe(t, run, "features-paths-env"); got != "alpha.feature" {
		t.Errorf("features test process saw DECK_GODOG_PATHS=%q, want \"alpha.feature\"", got)
	}
	if got := readProbe(t, run, "features-executed"); got != "alpha.feature" {
		t.Errorf("features pass executed %q, want only the selected alpha.feature", got)
	}
	assertPresent(t, filepath.Join(run.outdir, "junit-go.xml"), false)
}

// requireNoDeckEnv asserts that no recorded `go` invocation saw any of
// the named DECK_* variables (the leak shapes under test).
func requireNoDeckEnv(t *testing.T, invs []goInvocation, names ...string) {
	t.Helper()
	for _, inv := range invs {
		for _, name := range names {
			if v, ok := inv.deckEnv[name]; ok {
				t.Errorf("go %v saw leaked %s=%q; every inherited DECK_* must be scrubbed before every workload child", inv.args, name, v)
			}
		}
	}
}

// TestSuiteScriptScrubsDigitLeadingAndEmptySuffixDeckVars is the review
// finding's own probe: DECK_9SELECTOR (digit-leading suffix) and DECK_
// (empty suffix) are valid shell identifiers the old scrub pattern
// DECK_[A-Za-z_][A-Za-z0-9_]* refused to match, so both reached the
// default `go list ./...` discovery and the features gotestsum child.
// With no selection made, no `go` child at all may see either.
func TestSuiteScriptScrubsDigitLeadingAndEmptySuffixDeckVars(t *testing.T) {
	run, invs := runRecordingSelectFixture(t,
		"DECK_9SELECTOR=leaked-digit-leading",
		"DECK_=leaked-empty-suffix",
	)
	if run.err != nil {
		t.Fatalf("whole-suite ci/suite.sh exited non-zero: %v\n%s", run.err, run.out)
	}
	discovery := requireGoInvocation(t, invs, "go list ./... discovery", isDiscovery)
	if len(discovery.deckEnv) != 0 {
		t.Errorf("default package discovery saw DECK_* environment %v, want none", discovery.deckEnv)
	}
	requireNoDeckEnv(t, invs, "DECK_9SELECTOR", "DECK_")
}

// TestSuiteScriptScrubsOtherDigitLeadingSuffixes: the same rule for
// digit-leading shapes the finding did not list -- a purely numeric
// suffix (DECK_0, DECK_42) and a digit-leading alphanumeric one
// (DECK_2ND_PASS). All are valid shell identifiers a caller can export,
// and none may reach any workload child.
func TestSuiteScriptScrubsOtherDigitLeadingSuffixes(t *testing.T) {
	run, invs := runRecordingSelectFixture(t,
		"DECK_0=zero",
		"DECK_42=answer",
		"DECK_2ND_PASS=leaked",
	)
	if run.err != nil {
		t.Fatalf("whole-suite ci/suite.sh exited non-zero: %v\n%s", run.err, run.out)
	}
	discovery := requireGoInvocation(t, invs, "go list ./... discovery", isDiscovery)
	if len(discovery.deckEnv) != 0 {
		t.Errorf("default package discovery saw DECK_* environment %v, want none", discovery.deckEnv)
	}
	requireNoDeckEnv(t, invs, "DECK_0", "DECK_42", "DECK_2ND_PASS")
	// The script's own per-invocation controls still ride their passes.
	features := requireGoInvocation(t, invs, "features gotestsum", isFeaturesGotestsum)
	if got, want := features.deckEnv["DECK_GODOG_JUNIT"], filepath.Join(run.outdir, "junit-features.xml"); got != want {
		t.Errorf("features pass saw DECK_GODOG_JUNIT=%q, want the script's own %q", got, want)
	}
}

// TestSuiteScriptScrubsNonIdentifierDeckEnvEntries: DECK_* environment
// entries whose names are not valid shell identifiers (a dash, a dot, a
// space) can only be planted through env(1), never a shell export -- and
// `unset` cannot remove them, so the script drops them by re-execing once
// through `env -u`. None may reach any workload child, and the re-exec
// must preserve the run itself: the captured DECK_CI_OUT still lands the
// artifacts where the caller asked.
func TestSuiteScriptScrubsNonIdentifierDeckEnvEntries(t *testing.T) {
	// bash, not dash: dash drops non-identifier environment entries at
	// import, so only under bash does the script actually meet them and
	// the env -u drop is genuinely exercised (wrapper likewise bash, so
	// a leak would be recorded rather than dropped at the wrapper's own
	// import).
	run, invs := runRecordingSelectFixtureShell(t, "bash", "/bin/bash",
		"DECK_FOO-BAR=leaked-dash",
		"DECK_A.B=leaked-dot",
		"DECK_WITH SPACE=leaked-space",
	)
	if run.err != nil {
		t.Fatalf("whole-suite ci/suite.sh exited non-zero: %v\n%s", run.err, run.out)
	}
	discovery := requireGoInvocation(t, invs, "go list ./... discovery", isDiscovery)
	if len(discovery.deckEnv) != 0 {
		t.Errorf("default package discovery saw DECK_* environment %v, want none", discovery.deckEnv)
	}
	requireNoDeckEnv(t, invs, "DECK_FOO-BAR", "DECK_A.B", "DECK_WITH SPACE")
	// The re-exec preserved DECK_CI_OUT and the positional contract: the
	// usual whole-suite artifacts landed in the requested outdir.
	assertPresent(t, filepath.Join(run.outdir, "junit-go.xml"), false)
	assertPresent(t, filepath.Join(run.outdir, "junit-features.xml"), false)
}

// TestSuiteScriptDigitLeadingLeakScrubbedWhileSelectionRidesItsOwnPass:
// the name-shape rule composed with shard selection -- an explicit
// DECK_CI_FEATURES_PATHS selection still reaches only the features pass
// while digit-leading and empty-suffix leaks of other names are scrubbed
// from discovery, the unit pass and every other child.
func TestSuiteScriptDigitLeadingLeakScrubbedWhileSelectionRidesItsOwnPass(t *testing.T) {
	run, invs := runRecordingSelectFixture(t,
		"DECK_CI_FEATURES_PATHS=alpha.feature",
		"DECK_9LEAK=leaked-digit-leading",
		"DECK_=leaked-empty-suffix",
	)
	if run.err != nil {
		t.Fatalf("selected ci/suite.sh exited non-zero: %v\n%s", run.err, run.out)
	}
	requireNoDeckEnv(t, invs, "DECK_9LEAK", "DECK_")
	features := requireGoInvocation(t, invs, "features gotestsum", isFeaturesGotestsum)
	if got := features.deckEnv["DECK_GODOG_PATHS"]; got != "alpha.feature" {
		t.Errorf("features pass saw DECK_GODOG_PATHS=%q, want the captured selection \"alpha.feature\"", got)
	}
	if got := readProbe(t, run, "features-executed"); got != "alpha.feature" {
		t.Errorf("features pass executed %q, want only the selected alpha.feature", got)
	}
	assertPresent(t, filepath.Join(run.outdir, "junit-go.xml"), false)
}
