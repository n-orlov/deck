package skill

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// atOnce fails the run when the test still runs after 10 s. It panics rather
// than fail the test, so that an endless read does not go on eating memory.
func atOnce(t *testing.T) {
	t.Helper()
	watchdog := time.AfterFunc(10*time.Second, func() { panic(t.Name() + ": the read did not return") })
	t.Cleanup(func() { watchdog.Stop() })
}

// oversizedStaleCopy is a stale, unmodified copy larger than 1 MiB: one an
// unbounded read would take and rewrite.
func oversizedStaleCopy() string {
	front := strings.TrimSuffix(Stamped("v0.0.1"), Body())
	old := strings.Repeat("An older body.\n", 1<<17)
	return strings.Replace(front, Hash(), HashOf(old), 1) + old
}

// unreadableSkills is every kind of SKILL.md deck refuses to read.
var unreadableSkills = map[string]func(t *testing.T, path string){
	"link to /dev/zero": func(t *testing.T, path string) { link(t, "/dev/zero", path) },
	"fifo with no writer": func(t *testing.T, path string) {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(path, 0o600); err != nil {
			t.Fatal(err)
		}
	},
	"oversized file": func(t *testing.T, path string) { put(t, path, oversizedStaleCopy()) },
}

// R518.4: the auto-update leaves a SKILL.md it must not read as it is, at once,
// and reports it as a rewrite that failed.
func TestAutoUpdateDoesNotReadOrWriteAnythingButASmallRegularFile(t *testing.T) {
	for name, plant := range unreadableSkills {
		t.Run(name, func(t *testing.T) {
			atOnce(t)
			user, repo := t.TempDir(), repoDir(t)
			paths := []string{GlobalPath(Home("claude", user, noEnv)), ProjectPath(repo, "codex")}
			before := make([]fs.FileInfo, len(paths))
			for i, path := range paths {
				plant(t, path)
				before[i] = lstat(t, path)
			}

			got := AutoUpdate(AutoUpdateOptions{Version: "v2", User: user, Getenv: noEnv, Cwd: repo})

			if len(got.Updated) != 0 || len(got.Failed) != len(paths) {
				t.Fatalf("result = %+v, want both copies failed and none updated", got)
			}
			for i, path := range paths {
				after := lstat(t, path)
				if !os.SameFile(before[i], after) || before[i].Size() != after.Size() || !before[i].ModTime().Equal(after.ModTime()) {
					t.Errorf("%s was written", path)
				}
				if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
					t.Errorf("%s holds %d entries, want the one planted", filepath.Dir(path), len(entries))
				}
			}
		})
	}
}

func lstat(t *testing.T, path string) fs.FileInfo {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

// R518.4: the bound is 1 MiB, inclusive, links are followed and a missing file
// stays fs.ErrNotExist.
func TestReadInstalledTakesARegularFileOfAtMostOneMiB(t *testing.T) {
	atOnce(t)
	dir := t.TempDir()
	full, over := filepath.Join(dir, "full"), filepath.Join(dir, "over")
	put(t, full, strings.Repeat("a", 1<<20))
	put(t, over, strings.Repeat("a", 1<<20+1))
	link(t, full, filepath.Join(dir, "linked"))

	for _, path := range []string{full, filepath.Join(dir, "linked")} {
		if got, err := ReadInstalled(path); err != nil || len(got) != 1<<20 {
			t.Errorf("%s: %d bytes, %v, want 1 MiB", path, len(got), err)
		}
	}
	if got, err := ReadInstalled(over); err == nil || got != "" || !strings.Contains(err.Error(), "larger than 1 MiB") {
		t.Errorf("over: %d bytes, %v, want refused as larger than 1 MiB", len(got), err)
	}
	if got, err := ReadInstalled(dir); err == nil || got != "" || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("a directory: %d bytes, %v, want refused as not regular", len(got), err)
	}
	if _, err := ReadInstalled(filepath.Join(dir, "none")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing file: %v, want os.ErrNotExist", err)
	}
}

// R518.4: an oversized file is refused by its size, with none of it read, and
// one that grows after that check is read to 1 MiB and no further.
func TestReadInstalledNeverReadsPastOneMiB(t *testing.T) {
	path := filepath.Join(t.TempDir(), "over")
	put(t, path, strings.Repeat("a", 1<<20+1))
	for name, c := range map[string]struct {
		read     func(*os.File) (string, error)
		consumed int64
	}{
		"oversized when opened": {readSmallRegular, 0},
		"grown after the check": {readCapped, 1 << 20},
	} {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := c.read(f); !errors.Is(err, errOversized) || got != "" {
			t.Errorf("%s: %d bytes, %v, want refused as larger than 1 MiB", name, len(got), err)
		}
		if at, err := f.Seek(0, io.SeekCurrent); err != nil || at != c.consumed {
			t.Errorf("%s: %d bytes were read (%v), want %d", name, at, err, c.consumed)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		// A file that cannot be read is an error, not an empty copy.
		if got, err := c.read(f); err == nil || got != "" {
			t.Errorf("%s, closed: %d bytes, %v, want an error", name, len(got), err)
		}
	}
}
