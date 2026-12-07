package b

import (
	"os"
	"path/filepath"
	"testing"
)

// TestTriple exercises both of b's statement blocks, so a shard running ./b/
// covers b at 100%.
func TestTriple(t *testing.T) {
	if Triple(2) != 6 {
		t.Fatalf("Triple(2) = %d, want 6", Triple(2))
	}
	if Triple(-1) != 0 {
		t.Fatalf("Triple(-1) = %d, want 0", Triple(-1))
	}
}

// TestFlakyOnceB is b's fail-once-then-pass test, the counterpart of a's
// TestFlakyOnce: the flaky-fold test merges two shards each carrying one
// flaky test and checks both fold and both flaky lists survive.
func TestFlakyOnceB(t *testing.T) {
	dir := os.Getenv("MERGE_FLAKY_PROBE")
	if dir == "" {
		return
	}
	marker := filepath.Join(dir, "b-flaky")
	if _, err := os.Stat(marker); err != nil {
		if writeErr := os.WriteFile(marker, []byte("seen"), 0o644); writeErr != nil {
			t.Fatalf("write flaky marker: %v", writeErr)
		}
		t.Fatal("first attempt fails (flaky); the rerun will pass")
	}
}
