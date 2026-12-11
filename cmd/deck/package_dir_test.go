package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// deckPackageDir returns the directory of this cmd/deck package, so a test
// that builds the Deck binary with `go build .` builds the right package
// whatever directory the test runner started in. `go test` runs a package's
// tests from the package directory, but a test binary compiled with `go test
// -c` and run directly keeps the invoker's directory, often the repo root.
func deckPackageDir(t testing.TB) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate the cmd/deck package directory")
	}
	dir := filepath.Dir(file)
	if _, err := os.Stat(filepath.Join(dir, "main.go")); err != nil {
		t.Fatalf("cmd/deck package directory %s has no main.go: %v", dir, err)
	}
	return dir
}
