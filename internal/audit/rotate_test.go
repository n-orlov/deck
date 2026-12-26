package audit

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/config"
)

func rotationLogger(t *testing.T, home string) *Logger {
	t.Helper()
	clock, err := config.NewClock("2030-01-02T03:04:05Z", "")
	if err != nil {
		t.Fatal(err)
	}
	logger, err := New(config.Paths{Home: home, LogDir: filepath.Join(home, "log")}, clock)
	if err != nil {
		t.Fatal(err)
	}
	return logger
}

// sizedContent is size bytes that start with mark and end a line.
func sizedContent(mark string, size int) []byte {
	content := bytes.Repeat([]byte{'x'}, size)
	copy(content, mark)
	content[size-1] = '\n'
	return content
}

func writeFile(t *testing.T, path string, content []byte) {
	t.Helper()
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func appendEvent(t *testing.T, l *Logger, event string) {
	t.Helper()
	if err := l.Event(event); err != nil {
		t.Fatalf("append %s: %v", event, err)
	}
}

func holdsOnly(t *testing.T, path, event string) {
	t.Helper()
	content := string(readFile(t, path))
	if strings.Count(content, "\n") != 1 || !strings.Contains(content, `"event":"`+event+`"`) {
		t.Fatalf("%s = %d bytes, want the one %s line", path, len(content), event)
	}
}

func TestAppendRotatesALogThatReachedTheLimit(t *testing.T) {
	t.Parallel()
	if rotateAtBytes != 20*1024*1024 {
		t.Fatalf("rotateAtBytes = %d, want 20 MiB", rotateAtBytes)
	}
	l := rotationLogger(t, t.TempDir())
	below := sizedContent("below", rotateAtBytes-1)
	writeFile(t, l.Path(), below)
	appendEvent(t, l, "under.limit")
	if _, err := os.Stat(l.Path() + ".1"); !os.IsNotExist(err) {
		t.Fatalf("a log below the limit was rotated: %v", err)
	}

	for _, size := range []int{rotateAtBytes, rotateAtBytes + 1} {
		full := sizedContent("full", size)
		first := []byte("the first archive\n")
		writeFile(t, l.Path(), full)
		writeFile(t, l.Path()+".1", first)
		writeFile(t, l.Path()+".2", []byte("the older archive\n"))
		appendEvent(t, l, "after.rotation")
		if !bytes.Equal(readFile(t, l.Path()+".1"), full) {
			t.Fatalf("size %d: .1 is not the full log", size)
		}
		if got := readFile(t, l.Path()+".2"); !bytes.Equal(got, first) {
			t.Fatalf("size %d: .2 = %d bytes, want the previous .1", size, len(got))
		}
		holdsOnly(t, l.Path(), "after.rotation")
		if _, err := os.Stat(l.Path() + ".3"); !os.IsNotExist(err) {
			t.Fatalf("a third archive was kept: %v", err)
		}
	}
}

// A log far over the limit is rotated like any other and is gone after the
// second rotation following its own.
func TestOversizedLogLeavesWithTheSecondRotationAfterItsOwn(t *testing.T) {
	t.Parallel()
	const oversized = 5 * rotateAtBytes
	l := rotationLogger(t, t.TempDir())
	writeFile(t, l.Path(), nil)
	grow := func(size int64) {
		t.Helper()
		if err := os.Truncate(l.Path(), size); err != nil {
			t.Fatal(err)
		}
	}
	sizeOf := func(path string) int64 {
		info, err := os.Stat(path)
		if err != nil {
			return -1
		}
		return info.Size()
	}
	grow(oversized)
	for rotation, where := range []string{".1", ".2", ""} {
		appendEvent(t, l, "line")
		for _, suffix := range []string{"", ".1", ".2"} {
			if held := sizeOf(l.Path()+suffix) == oversized; held != (where != "" && suffix == where) {
				t.Fatalf("after rotation %d: oversized log in %q = %v, want it in %q", rotation+1, suffix, held, where)
			}
		}
		grow(rotateAtBytes)
	}
}

func TestRotatedLogsKeepTheLogsPermissions(t *testing.T) {
	t.Parallel()
	for _, mode := range []os.FileMode{0o600, 0o640} {
		l := rotationLogger(t, t.TempDir())
		writeFile(t, l.Path(), sizedContent("full", rotateAtBytes))
		if err := os.Chmod(l.Path(), mode); err != nil {
			t.Fatal(err)
		}
		for _, archive := range []string{".1", ".2"} {
			appendEvent(t, l, "line")
			info, err := os.Stat(l.Path() + archive)
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != mode {
				t.Fatalf("%s mode = %v, want the log's %v", archive, info.Mode().Perm(), mode)
			}
			if err := os.Truncate(l.Path(), rotateAtBytes); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(l.Path()+archive, mode); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// Whoever takes the lock looks at the size again: a log another process has
// already rotated is below the limit by then, and nothing is renamed.
func TestRotationChecksTheSizeAgainUnderTheLock(t *testing.T) {
	t.Parallel()
	l := rotationLogger(t, t.TempDir())
	files := map[string]string{"": "current\n", ".1": "newer\n", ".2": "older\n"}
	for suffix, content := range files {
		writeFile(t, l.Path()+suffix, []byte(content))
	}
	l.rotateUnderLock()
	for suffix, content := range files {
		if got := string(readFile(t, l.Path()+suffix)); got != content {
			t.Fatalf("deck.jsonl%s = %q, want %q: a log below the limit was rotated", suffix, got, content)
		}
	}
}

// appendsWithoutRotating appends through HookStoreWrite, which also stands for
// the logged action, and requires the append to return, the action to succeed
// and the line to be in the current file behind what it held.
func appendsWithoutRotating(t *testing.T, l *Logger, full []byte) {
	t.Helper()
	ran := false
	done := make(chan error, 1)
	go func() {
		done <- l.HookStoreWrite("s1", func() error { ran = true; return nil })
	}()
	select {
	case err := <-done:
		if err != nil || !ran {
			t.Fatalf("the logged action was affected: ran %v, err %v", ran, err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the append waited")
	}
	rest, found := bytes.CutPrefix(readFile(t, l.Path()), full)
	if !found || !bytes.Contains(rest, []byte(`"event":"hook.store_write"`)) || bytes.Count(rest, []byte("\n")) != 1 {
		t.Fatalf("the line is not in the current file (prefix kept %v, appended %q)", found, rest)
	}
}

func TestAppendDoesNotWaitForTheRotationLock(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	l := rotationLogger(t, home)
	full := sizedContent("full", rotateAtBytes)
	writeFile(t, l.Path(), full)
	holder := startRotationHelper(t, "hold", home, 0)
	appendsWithoutRotating(t, l, full)
	if _, err := os.Stat(l.Path() + ".1"); !os.IsNotExist(err) {
		t.Fatalf("rotated under another process's lock: %v", err)
	}
	holder.finish(t)
	appendEvent(t, l, "lock.free")
	holdsOnly(t, l.Path(), "lock.free")
}

func TestARotationThatFailsLeavesTheLineInTheCurrentFile(t *testing.T) {
	t.Parallel()
	for name, blocked := range map[string]string{
		"the archive cannot be renamed": ".2",
		"the lock cannot be opened":     rotationLockSuffix,
	} {
		t.Run(name, func(t *testing.T) {
			l := rotationLogger(t, t.TempDir())
			full := sizedContent("full", rotateAtBytes)
			writeFile(t, l.Path(), full)
			writeFile(t, l.Path()+".1", []byte("archive\n"))
			// A directory that is not empty takes neither a rename nor an open.
			if err := os.MkdirAll(filepath.Join(l.Path()+blocked, "occupied"), 0o700); err != nil {
				t.Fatal(err)
			}
			appendsWithoutRotating(t, l, full)
			if got := string(readFile(t, l.Path()+".1")); got != "archive\n" {
				t.Fatalf(".1 = %d bytes, want the archive untouched", len(got))
			}
		})
	}
}

// Separate processes append numbered lines while the log crosses the limit:
// it rotates once, and every line is in the current file or .1, once and whole.
func TestProcessesAppendingAcrossOneRotationLoseNoLine(t *testing.T) {
	t.Parallel()
	const writers, lines = 4, rotationHelperLines
	home := t.TempDir()
	l := rotationLogger(t, home)
	// Room for about a third of the lines below the limit.
	filler := sizedContent("filler", rotateAtBytes-32*1024)
	earlier := []byte("the earlier archive\n")
	writeFile(t, l.Path(), filler)
	writeFile(t, l.Path()+".1", earlier)

	var processes []*rotationHelper
	for w := range writers {
		processes = append(processes, startRotationHelper(t, "append", home, w*lines))
	}
	for _, p := range processes {
		_ = p.stdin.Close()
	}
	for _, p := range processes {
		p.finish(t)
	}

	if got := readFile(t, l.Path()+".2"); !bytes.Equal(got, earlier) {
		t.Fatalf(".2 = %d bytes, want the earlier archive: the log rotated more than once", len(got))
	}
	rotated, found := bytes.CutPrefix(readFile(t, l.Path()+".1"), filler)
	if !found {
		t.Fatal(".1 is not the log that crossed the limit")
	}
	seen := map[string]int{}
	for _, line := range strings.SplitAfter(string(rotated)+string(readFile(t, l.Path())), "\n") {
		if line == "" {
			continue
		}
		var record Record
		if err := json.Unmarshal([]byte(line), &record); err != nil || !strings.HasSuffix(line, "\n") {
			t.Fatalf("line is not whole: %q: %v", line, err)
		}
		seen[record.Event]++
	}
	for n := range writers * lines {
		if event := numbered(n); seen[event] != 1 {
			t.Fatalf("%s appears %d times, want once", event, seen[event])
		}
	}
	if len(seen) != writers*lines {
		t.Fatalf("%d distinct lines, want %d", len(seen), writers*lines)
	}
}

const rotationHelperLines = 300

func numbered(n int) string { return fmt.Sprintf("numbered.%d", n) }

type rotationHelper struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stderr bytes.Buffer
}

// startRotationHelper re-runs this test binary as another deck process and
// returns once it is ready.
func startRotationHelper(t *testing.T, mode, home string, first int) *rotationHelper {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h := &rotationHelper{cmd: exec.Command(self, "-test.run=^TestRotationHelperProcess$")}
	// The helper takes its deck home from its working directory.
	h.cmd.Dir = home
	h.cmd.Env = append(os.Environ(), "AUDIT_HELPER="+mode, "AUDIT_HELPER_FIRST="+strconv.Itoa(first))
	h.cmd.Stderr = &h.stderr
	stdin, err := h.cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := h.cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	h.stdin = stdin
	if err := h.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stdin.Close() })
	if line, err := bufio.NewReader(stdout).ReadString('\n'); line != "ready\n" {
		t.Fatalf("helper said %q, %v: %s", line, err, h.stderr.String())
	}
	return h
}

func (h *rotationHelper) finish(t *testing.T) {
	t.Helper()
	_ = h.stdin.Close()
	if err := h.cmd.Wait(); err != nil {
		t.Fatalf("helper: %v: %s", err, h.stderr.String())
	}
}

// TestRotationHelperProcess is the other process of the tests above and does
// nothing in an ordinary run. It says "ready" and waits for its stdin to close:
// "hold" holds the rotation lock until then, "append" appends its numbered
// lines after it.
func TestRotationHelperProcess(t *testing.T) {
	mode := os.Getenv("AUDIT_HELPER")
	if mode == "" {
		return
	}
	l := rotationLogger(t, ".")
	if mode == "hold" {
		lock, err := os.OpenFile(l.Path()+rotationLockSuffix, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = lock.Close() }()
		if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
			t.Fatal(err)
		}
	}
	fmt.Println("ready")
	if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
		t.Fatal(err)
	}
	if mode != "append" {
		return
	}
	first, err := strconv.Atoi(os.Getenv("AUDIT_HELPER_FIRST"))
	if err != nil {
		t.Fatal(err)
	}
	for n := first; n < first+rotationHelperLines; n++ {
		appendEvent(t, l, numbered(n))
	}
}
