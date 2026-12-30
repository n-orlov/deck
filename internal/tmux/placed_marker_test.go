package tmux

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// R546 (SPEC §9.1): the .deck-placed marker is read only from a regular file of
// a bounded size, opened without following a link and without blocking.

// markerRead is readMarker's answer, awaited so that a read that blocks fails
// the test instead of hanging it.
func markerRead(t *testing.T, path, directory string) (instance, file string, ok bool) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		instance, file, ok = readMarker(path, directory)
	}()
	select {
	case <-done:
		return instance, file, ok
	case <-time.After(5 * time.Second):
		// Release the reader before the test ends.
		if writer, err := os.OpenFile(path+placedMarkerSuffix, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			_ = writer.Close()
		}
		<-done
		t.Fatal("the read of the marker did not return")
		return "", "", false
	}
}

func TestMarkerThatIsNoRegularFileOfBoundedSizeCountsAsNone(t *testing.T) {
	const directory = "/placed"
	content := placedMarker(directory, "1@1", "2:3")
	write := func(t *testing.T, path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, row := range []struct {
		name  string
		make  func(t *testing.T, marker string)
		marks bool
	}{
		{name: "a regular file", marks: true, make: func(t *testing.T, marker string) { write(t, marker, content) }},
		{name: "a file of the largest size", marks: true, make: func(t *testing.T, marker string) {
			write(t, marker, content+strings.Repeat("x", 8192-len(content)))
		}},
		{name: "an oversized file", make: func(t *testing.T, marker string) {
			write(t, marker, content+strings.Repeat("x", 8193-len(content)))
		}},
		{name: "a FIFO", make: func(t *testing.T, marker string) {
			if err := syscall.Mkfifo(marker, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "a link to a marker", make: func(t *testing.T, marker string) {
			write(t, marker+".target", content)
			if err := os.Symlink(marker+".target", marker); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "a directory", make: func(t *testing.T, marker string) {
			if err := os.Mkdir(marker, 0o700); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "no file", make: func(*testing.T, string) {}},
	} {
		t.Run(row.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "socket")
			row.make(t, path+placedMarkerSuffix)
			instance, _, ok := markerRead(t, path, directory)
			if ok != row.marks {
				t.Errorf("a marker was read = %v, want %v", ok, row.marks)
			}
			if ok && instance != "1@1" {
				t.Errorf("instance = %q, want 1@1", instance)
			}
		})
	}
}
