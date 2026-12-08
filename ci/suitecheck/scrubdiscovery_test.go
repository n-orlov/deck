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
// (one [arg] per word) plus every DECK_* variable present in its own
// environment, then execs the real toolchain so the suite still runs.
const goRecordTemplate = `#!/bin/sh
{
    printf 'ARGS:'
    for a in "$@"; do printf ' [%%s]' "$a"; done
    printf '\n'
    env | grep '^DECK_' || true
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

// runRecordingSelectFixture is runSelectFixture with the recording `go`
// wrapper prepended to PATH; it returns the fixture run plus every `go`
// invocation the script (and gotestsum underneath it) made.
func runRecordingSelectFixture(t *testing.T, extraEnv ...string) (selectFixtureRun, []goInvocation) {
	t.Helper()
	realGo, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("go toolchain not on PATH: %v", err)
	}
	wrapperDir := t.TempDir()
	script := fmt.Sprintf(goRecordTemplate, realGo)
	if err := os.WriteFile(filepath.Join(wrapperDir, "go"), []byte(script), 0o755); err != nil {
		t.Fatalf("writing go wrapper: %v", err)
	}
	recordFile := filepath.Join(t.TempDir(), "go-records.log")

	// Appended last, so this PATH wins over the inherited one (exec
	// keeps the last value of a duplicated key).
	env := make([]string, 0, len(extraEnv)+2)
	env = append(env, extraEnv...)
	env = append(env,
		"PATH="+wrapperDir+":"+os.Getenv("PATH"),
		"SUITECHECK_GO_RECORD="+recordFile,
	)
	run := runSelectFixture(t, env...)

	raw, err := os.ReadFile(recordFile)
	if err != nil {
		t.Fatalf("recording go wrapper never ran (no record file): %v\nsuite output:\n%s", err, run.out)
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
		t.Fatalf("recording go wrapper logged no invocations\nsuite output:\n%s", run.out)
	}
	return run, invocations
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
