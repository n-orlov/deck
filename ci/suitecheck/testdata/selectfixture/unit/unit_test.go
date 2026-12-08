// Package unit is the selectfixture's ordinary Go package for
// ci/suitecheck's shard-selection tests (task 003, R472). Its one
// non-test statement (covered.go, cure-01-03) exists only so a BOTH-passes
// fixture run clears ci/suite.sh's cross-pass "merged profile has no
// blocks" guard; a single-pass shard run does not gate on its own
// coverage (the gates read the controller-side union, R473), so an empty
// per-pass profile is fine.
//
// Its one test records whether DECK_SEED_PROBE -- a stand-in for a leaked
// DECK_GODOG_PATHS/DECK_HOME the caller's own shell happened to still have
// set -- was visible inside the go test process, writing whatever value it
// saw (even "", meaning unset) to <SELECT_PROBE_DIR>/unit-deck-seed.
// SELECT_PROBE_DIR itself is not a DECK_* name, so ci/suite.sh's scrub must
// never touch it.
package unit

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFixtureRecordsSeededDeckEnvironment(t *testing.T) {
	if Covered() != 42 {
		t.Fatal("Covered() != 42")
	}
	dir := os.Getenv("SELECT_PROBE_DIR")
	if dir == "" {
		return
	}
	seen := os.Getenv("DECK_SEED_PROBE")
	if err := os.WriteFile(filepath.Join(dir, "unit-deck-seed"), []byte(seen), 0o644); err != nil {
		t.Fatalf("write unit-deck-seed probe: %v", err)
	}
}
