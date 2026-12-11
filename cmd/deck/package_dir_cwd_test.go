package main

import (
	"os"
	"path/filepath"
	"testing"
)

// The deck binary builds from the package directory, not from the runner's
// working directory: the helper's answer must not move with the cwd, whether
// that is the repo root (a directly run `go test -c` binary) or an unrelated
// directory.
func TestDeckPackageDirIsIndependentOfTheWorkingDirectory(t *testing.T) {
	want := deckPackageDir(t)
	repoRoot := filepath.Dir(filepath.Dir(want))
	for _, cwd := range []string{repoRoot, t.TempDir()} {
		t.Chdir(cwd)
		if got := deckPackageDir(t); got != want {
			t.Fatalf("from %s: package dir %q, want %q", cwd, got, want)
		}
		if _, err := os.Stat(filepath.Join(deckPackageDir(t), "main.go")); err != nil {
			t.Fatalf("from %s: %v", cwd, err)
		}
	}
}

// A build from the repo root as the working directory must still produce the
// deck binary, which is what the concurrent-client test does under the
// loaded recipe.
func TestDeckBinaryBuildsFromTheRepoRootWorkingDirectory(t *testing.T) {
	pkg := deckPackageDir(t)
	t.Chdir(filepath.Dir(filepath.Dir(pkg)))
	binary := buildCurrentDeck(t)
	if info, err := os.Stat(binary); err != nil || info.Size() == 0 {
		t.Fatalf("binary missing: %v", err)
	}
}
