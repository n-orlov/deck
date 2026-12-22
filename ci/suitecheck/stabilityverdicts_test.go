package suitecheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestStabilityVerdictsNeedEveryShard (R478) runs the real
// ci/stability-verdicts.sh: a run passes only when it passed in every shard
// of the plan, and a shard without a log fails the run and is named.
func TestStabilityVerdictsNeedEveryShard(t *testing.T) {
	root, err := repositoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	outdir := t.TempDir()
	plan := filepath.Join(outdir, "plan.json")
	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(plan, "{\n  \"shards\": [\n    {\n      \"id\": \"unit-01\",\n    },\n    {\n      \"id\": \"features-01\",\n    }\n  ]\n}\n")
	write(filepath.Join(outdir, "stability", "unit-01", "deck-stability.a", "summary.log"),
		"=== RUN 1: PASS (exit 0) ===\n=== RUN 2: PASS (exit 0) ===\n=== RUN 3: PASS (exit 0) ===\n")
	write(filepath.Join(outdir, "stability", "features-01", "deck-stability.b", "summary.log"),
		"=== RUN 1: PASS (exit 0) ===\n=== RUN 2: FAIL (exit 1) ===\n")
	out, err := exec.Command("sh", filepath.Join(root, "ci", "stability-verdicts.sh"), outdir, plan).CombinedOutput()
	if err != nil {
		t.Fatalf("ci/stability-verdicts.sh: %v\n%s", err, out)
	}
	total, err := os.ReadFile(filepath.Join(outdir, "stability", "total", "summary.log"))
	if err != nil {
		t.Fatal(err)
	}
	want := "=== RUN 1: PASS (2 shards) ===\n=== RUN 2: FAIL (features-01) ===\n=== RUN 3: FAIL (features-01: no results) ===\n"
	if string(total) != want {
		t.Errorf("verdicts:\n%swant:\n%s", total, want)
	}
	if !strings.Contains(string(out), "stability: 1/3 passed") {
		t.Errorf("no `stability: 1/3 passed` line in:\n%s", out)
	}
}
