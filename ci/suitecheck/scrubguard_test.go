// Inherited-scrub-guard tests (cure-01-03 retry 2, R472): the env -u
// re-exec that drops non-identifier DECK_* environment entries uses
// CI_SCRUB_REEXEC as its one-shot loop guard. The guard used to be a
// plain boolean the script TRUSTED from its inherited environment: a
// caller with CI_SCRUB_REEXEC=1 already set (a leaked marker) made the
// script believe it had already re-exec'd, so it skipped the drop
// entirely and every non-identifier DECK_* entry reached every workload
// child -- the review's own probe (independent bash run,
// CI_SCRUB_REEXEC=1 + DECK_FOO-BAR=seed, recording go executable on
// `go list ./...`).
//
// The cure binds the guard to the script's own PID: `exec` preserves the
// PID across the env -u re-exec, so the re-exec'd pass recognises its own
// marker, while an inherited value can never equal the fresh process's
// PID and cannot skip the drop. The inherited marker is also unset
// unconditionally, so no workload child ever sees CI_SCRUB_REEXEC itself.
//
// The first test is the finding's own probe; the others are further
// cases of the same rule the finding did not list: other inherited guard
// values with other non-identifier name shapes, the guard inherited with
// no invalid names at all (the whole-suite contract must survive), the
// guard composed with an explicit shard selection, and the same
// inherited-guard attack on ci/merge.sh (ci/quality.sh's own case lives
// in ci/qualitycheck/e2e_test.go). Every test fails at the parent commit
// (34bb58718e3), where the inherited boolean guard skips the drop.
package suitecheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// requireNoScrubGuard asserts that no recorded `go` invocation saw the
// CI_SCRUB_REEXEC marker: inherited or self-set, the scripts must unset
// it before spawning any workload child.
func requireNoScrubGuard(t *testing.T, invs []goInvocation) {
	t.Helper()
	for _, inv := range invs {
		if v, ok := inv.deckEnv["CI_SCRUB_REEXEC"]; ok {
			t.Errorf("go %v saw the scrub-guard marker CI_SCRUB_REEXEC=%q; no workload child may ever see it", inv.args, v)
		}
	}
}

// TestSuiteScriptInheritedScrubGuardCannotSkipNonIdentifierDrop is the
// review finding's own probe: an independent bash run with
// CI_SCRUB_REEXEC=1 and DECK_FOO-BAR=seed inherited must still drop the
// non-identifier entry before every workload child, default package
// discovery included -- the inherited marker is not evidence the drop
// already happened.
func TestSuiteScriptInheritedScrubGuardCannotSkipNonIdentifierDrop(t *testing.T) {
	// bash, not dash: dash drops non-identifier environment entries at
	// import, so only under bash does the script actually meet them and
	// the env -u drop is genuinely exercised (wrapper likewise bash).
	run, invs := runRecordingSelectFixtureShell(t, "bash", "/bin/bash",
		"CI_SCRUB_REEXEC=1",
		"DECK_FOO-BAR=seed",
	)
	if run.err != nil {
		t.Fatalf("whole-suite ci/suite.sh exited non-zero: %v\n%s", run.err, run.out)
	}
	discovery := requireGoInvocation(t, invs, "go list ./... discovery", isDiscovery)
	if len(discovery.deckEnv) != 0 {
		t.Errorf("default package discovery saw environment %v, want none (the inherited guard must not skip the drop)", discovery.deckEnv)
	}
	requireNoDeckEnv(t, invs, "DECK_FOO-BAR")
	requireNoScrubGuard(t, invs)
	// The re-exec preserved the arguments and captured settings: the
	// usual whole-suite artifacts landed in the requested outdir.
	assertPresent(t, filepath.Join(run.outdir, "junit-go.xml"), false)
	assertPresent(t, filepath.Join(run.outdir, "junit-features.xml"), false)
}

// TestSuiteScriptInheritedScrubGuardOtherValuesAndShapes: the same rule
// for inherited guard values and non-identifier name shapes the finding
// did not list -- any non-empty inherited value ("true", "yes", "0")
// must be treated as untrusted, and every other non-identifier shape
// (a dot, a space, a slash) must still be dropped.
func TestSuiteScriptInheritedScrubGuardOtherValuesAndShapes(t *testing.T) {
	for _, guard := range []string{"true", "yes", "0"} {
		t.Run("guard="+guard, func(t *testing.T) {
			run, invs := runRecordingSelectFixtureShell(t, "bash", "/bin/bash",
				"CI_SCRUB_REEXEC="+guard,
				"DECK_A.B=leaked-dot",
				"DECK_WITH SPACE=leaked-space",
				"DECK_X/Y=leaked-slash",
			)
			if run.err != nil {
				t.Fatalf("whole-suite ci/suite.sh exited non-zero: %v\n%s", run.err, run.out)
			}
			discovery := requireGoInvocation(t, invs, "go list ./... discovery", isDiscovery)
			if len(discovery.deckEnv) != 0 {
				t.Errorf("default package discovery saw environment %v, want none", discovery.deckEnv)
			}
			requireNoDeckEnv(t, invs, "DECK_A.B", "DECK_WITH SPACE", "DECK_X/Y")
			requireNoScrubGuard(t, invs)
		})
	}
}

// TestSuiteScriptInheritedScrubGuardAloneKeepsWholeSuiteContract: an
// inherited CI_SCRUB_REEXEC with no non-identifier DECK_* entries at all
// must not disturb the ordinary whole-suite run -- both passes execute,
// their artifacts land, and no child sees the marker.
func TestSuiteScriptInheritedScrubGuardAloneKeepsWholeSuiteContract(t *testing.T) {
	run, invs := runRecordingSelectFixture(t, "CI_SCRUB_REEXEC=1")
	if run.err != nil {
		t.Fatalf("whole-suite ci/suite.sh exited non-zero: %v\n%s", run.err, run.out)
	}
	requireGoInvocation(t, invs, "go list ./... discovery", isDiscovery)
	requireGoInvocation(t, invs, "unit gotestsum", isUnitGotestsum)
	requireGoInvocation(t, invs, "features gotestsum", isFeaturesGotestsum)
	requireNoScrubGuard(t, invs)
	assertPresent(t, filepath.Join(run.outdir, "junit-go.xml"), false)
	assertPresent(t, filepath.Join(run.outdir, "junit-features.xml"), false)
	assertPresent(t, filepath.Join(run.outdir, "coverage-merged.out"), false)
}

// TestSuiteScriptInheritedScrubGuardWithSelection: the inherited-guard
// rule composed with shard selection -- an explicit
// DECK_CI_FEATURES_PATHS selection still reaches only the features pass
// while a non-identifier leak is scrubbed from every child despite the
// inherited CI_SCRUB_REEXEC=1.
func TestSuiteScriptInheritedScrubGuardWithSelection(t *testing.T) {
	run, invs := runRecordingSelectFixtureShell(t, "bash", "/bin/bash",
		"CI_SCRUB_REEXEC=1",
		"DECK_CI_FEATURES_PATHS=alpha.feature",
		"DECK_A.B=leaked-dot",
	)
	if run.err != nil {
		t.Fatalf("selected ci/suite.sh exited non-zero: %v\n%s", run.err, run.out)
	}
	requireNoDeckEnv(t, invs, "DECK_A.B")
	requireNoScrubGuard(t, invs)
	features := requireGoInvocation(t, invs, "features gotestsum", isFeaturesGotestsum)
	if got := features.deckEnv["DECK_GODOG_PATHS"]; got != "alpha.feature" {
		t.Errorf("features pass saw DECK_GODOG_PATHS=%q, want the captured selection \"alpha.feature\"", got)
	}
	if got := readProbe(t, run, "features-executed"); got != "alpha.feature" {
		t.Errorf("features pass executed %q, want only the selected alpha.feature", got)
	}
	assertPresent(t, filepath.Join(run.outdir, "junit-go.xml"), false)
}

// TestMergeShInheritedScrubGuardCannotSkipNonIdentifierDrop: the same
// inherited-guard attack on ci/merge.sh, whose drop is the identical
// mechanism -- CI_SCRUB_REEXEC=1 inherited alongside a non-identifier
// DECK_* entry must not let the entry reach any workload child
// (`go tool covdata`, ci/junitflaky, ci/junit2allure), and the merge
// itself must still produce its union profile.
func TestMergeShInheritedScrubGuardCannotSkipNonIdentifierDrop(t *testing.T) {
	module := setupMergeFixture(t)
	shard1 := filepath.Join(module, "shard1")
	shard2 := filepath.Join(module, "shard2")
	seedCoverageShard(t, module, "a", shard1)
	seedCoverageShard(t, module, "b", shard2)
	outdir := filepath.Join(module, "out")

	wrapperDir, recordFile := recordingGoWrapperShell(t, "/bin/bash")
	env := mergeEnv(
		"CI_SCRUB_REEXEC=1",
		"DECK_BAD-NAME=leaked-non-identifier",
		"DECK_9LEAK=leaked-digit-leading",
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
	invs := parseGoRecords(t, recordFile, out)
	for _, inv := range invs {
		if len(inv.deckEnv) != 0 {
			t.Errorf("go %v saw environment %v; every inherited DECK_* and the scrub-guard marker must be scrubbed before every workload child", inv.args, inv.deckEnv)
		}
	}
	requireNoScrubGuard(t, invs)
	assertPresent(t, filepath.Join(outdir, "coverage-merged.out"), false)
}
