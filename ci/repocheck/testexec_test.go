package repocheck

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// execWrite is a plain os write of a file with an execute bit.
var execWrite = regexp.MustCompile(`os\.(WriteFile|OpenFile)\(.*,\s*0o[0-7]*[1357][0-7]{0,2}\)`)

// A test that writes a program and then runs it goes through
// testexec.WriteFile: with os.WriteFile a concurrent fork can still hold the
// file open for writing, and the run fails with "text file busy".
func TestTestsWriteTheProgramsTheyRunThroughTestexec(t *testing.T) {
	root := os.DirFS(filepath.Join("..", ".."))
	err := fs.WalkDir(root, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if strings.HasPrefix(entry.Name(), ".") && path != "." {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, "_test.go") || strings.HasSuffix(path, "repocheck/testexec_test.go") {
			return nil
		}
		source, err := fs.ReadFile(root, path)
		if err != nil {
			return err
		}
		for number, line := range strings.Split(string(source), "\n") {
			if execWrite.MatchString(line) {
				t.Errorf("%s:%d writes an executable with os; use testexec.WriteFile: %s", path, number+1, strings.TrimSpace(line))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestExecWritePatternTellsProgramsFromData(t *testing.T) {
	for line, want := range map[string]bool{
		`os.WriteFile(bin, []byte(s), 0o755)`:                         true,
		`os.WriteFile(filepath.Join(d, "tmux"), []byte(s), 0o700); x`: true,
		`os.OpenFile(dst, os.O_CREATE|os.O_WRONLY, 0o755)`:            true,
		`os.WriteFile(p, data, 0o644)`:                                false,
		`os.WriteFile(p, data, 0o600)`:                                false,
		`testexec.WriteFile(bin, []byte(s), 0o755)`:                   false,
	} {
		if got := execWrite.MatchString(line); got != want {
			t.Errorf("execWrite on %q = %v, want %v", line, got, want)
		}
	}
}
