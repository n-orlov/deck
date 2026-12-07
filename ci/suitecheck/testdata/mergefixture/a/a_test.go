package a

import (
	"os"
	"path/filepath"
	"testing"

	// The blank import links package b into this package's test binary, so
	// `go test -coverpkg=./... ./a/` emits b's coverage meta with ZERO
	// counters. That is what makes a dropped shard-2 read b at 0% (its blocks
	// are present, uncovered) rather than absent -- the missing-shard case
	// ci/covgate must fail naming b.
	_ "deckci.fixture/merge/b"
)

// TestDouble exercises both of a's statement blocks (the negative guard and
// the doubling return), so a shard running ./a/ covers a at 100%.
func TestDouble(t *testing.T) {
	if Double(2) != 4 {
		t.Fatalf("Double(2) = %d, want 4", Double(2))
	}
	if Double(-1) != 0 {
		t.Fatalf("Double(-1) = %d, want 0", Double(-1))
	}
}

// TestFlakyOnce fails on its first attempt and passes on the rerun, but ONLY
// when MERGE_FLAKY_PROBE names a marker directory (the flaky-fold test sets
// it through ci/suite.sh's gotestsum --rerun-fails). The coverage tests leave
// it unset, so this test is a no-op pass and never disturbs their profile.
func TestFlakyOnce(t *testing.T) {
	dir := os.Getenv("MERGE_FLAKY_PROBE")
	if dir == "" {
		return
	}
	marker := filepath.Join(dir, "a-flaky")
	if _, err := os.Stat(marker); err != nil {
		if writeErr := os.WriteFile(marker, []byte("seen"), 0o644); writeErr != nil {
			t.Fatalf("write flaky marker: %v", writeErr)
		}
		t.Fatal("first attempt fails (flaky); the rerun will pass")
	}
}
