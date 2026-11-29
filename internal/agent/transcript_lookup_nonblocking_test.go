package agent

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// lookupBound is how long a transcript lookup over a tree holding a FIFO may
// take: it never waits on the FIFO, so it returns at once; a lookup that
// blocks in an open is caught here rather than hanging the test.
const lookupBound = 2 * time.Second

// lookupFIFO makes a FIFO at path that no process writes to (mkfifo), and on
// cleanup opens it read-write once so a lookup wrongly blocked in an open of
// it is released.
func lookupFIFO(t *testing.T, path string) {
	t.Helper()
	mkfifo(t, path)
	t.Cleanup(func() { releaseFIFO(path) })
}

// releaseFIFO opens the FIFO at path read-write (which never blocks) and
// closes it, waking any open of it that is waiting for the other end.
func releaseFIFO(path string) {
	if f, err := os.OpenFile(path, os.O_RDWR, 0); err == nil {
		_ = f.Close()
	}
}

// within runs fn and fails the test when it has not returned after
// lookupBound, releasing fifo so the stuck call can finish.
func within[T any](t *testing.T, fifo string, fn func() T) T {
	t.Helper()
	out := make(chan T, 1)
	start := time.Now()
	go func() { out <- fn() }()
	select {
	case v := <-out:
		return v
	case <-time.After(lookupBound):
		releaseFIFO(fifo)
		<-out
		t.Fatalf("the lookup was still blocked %v after it began; it stopped only when the FIFO %s was opened", time.Since(start).Round(time.Millisecond), fifo)
		var zero T
		return zero
	}
}

// deadlineDone closes after d, as the wait's deadline does.
func deadlineDone(t *testing.T, d time.Duration) <-chan struct{} {
	t.Helper()
	done := make(chan struct{})
	timer := time.AfterFunc(d, func() { close(done) })
	t.Cleanup(func() { timer.Stop() })
	return done
}

type lookupResult struct {
	path string
	ok   bool
}

// A FIFO among Codex's year directories, sorting before the real one, is not
// a directory: the walk never opens it, so neither a deadline-bounded nor an
// untimed lookup stalls on it, and both find the sibling transcript exactly
// as filepath.Glob does.
func TestCodexDirectoryWalkSkipsYearLevelFIFO(t *testing.T) {
	const id = "5e6f7a8b-9c0d-4e1f-8a2b-4c5d6e7f8a9b"
	home := t.TempDir()
	sessions := writeCodexRollouts(t, home, id, "2026/01/01")
	fifo := filepath.Join(sessions, "2025")
	lookupFIFO(t, fifo)
	assertCodexLookupFindsGlobMatch(t, home, id, sessions, fifo)
}

// The same holds at an inner level the finding did not name: a FIFO standing
// where a month directory would be is skipped, not opened.
func TestCodexDirectoryWalkSkipsMonthLevelFIFO(t *testing.T) {
	const id = "6f7a8b9c-0d1e-4f2a-9b3c-5d6e7f8a9b0c"
	home := t.TempDir()
	sessions := writeCodexRollouts(t, home, id, "2026/02/01")
	fifo := filepath.Join(sessions, "2026", "01")
	lookupFIFO(t, fifo)
	assertCodexLookupFindsGlobMatch(t, home, id, sessions, fifo)
}

// A symbolic link named like a date directory but pointing at a FIFO is
// followed only as far as os.Stat, which reports no directory: the walk never
// opens it. A link to a real directory is still walked, as filepath.Glob
// walks it.
func TestCodexDirectoryWalkFollowsLinksOnlyToDirectories(t *testing.T) {
	const id = "7a8b9c0d-1e2f-4a3b-8c4d-6e7f8a9b0c1d"
	home := t.TempDir()
	sessions := writeCodexRollouts(t, home, id, "2026/03/01")
	fifo := filepath.Join(home, "elsewhere", "fifo")
	lookupFIFO(t, fifo)
	if err := os.Symlink(fifo, filepath.Join(sessions, "2024")); err != nil {
		t.Fatal(err)
	}
	assertCodexLookupFindsGlobMatch(t, home, id, sessions, fifo)

	// A link to a real date directory, sorting first, is walked and wins.
	archive := filepath.Join(home, "archive")
	writeCodexRollouts(t, filepath.Join(archive, "h"), id, "2023/12/31")
	if err := os.Symlink(filepath.Join(archive, "h", ".codex", "sessions", "2023"), filepath.Join(sessions, "2023")); err != nil {
		t.Fatal(err)
	}
	got := assertCodexLookupFindsGlobMatch(t, home, id, sessions, fifo)
	if filepath.Dir(filepath.Dir(filepath.Dir(got))) != filepath.Join(sessions, "2023") {
		t.Fatalf("TranscriptPaths = %q; want the transcript under the linked 2023 directory", got)
	}
}

// assertCodexLookupFindsGlobMatch runs Codex's lookup untimed and under a
// 150 ms deadline, each bounded by lookupBound, and requires both to return
// filepath.Glob's first match; it also requires the full read to answer.
func assertCodexLookupFindsGlobMatch(t *testing.T, home, id, sessions, fifo string) string {
	t.Helper()
	want, err := filepath.Glob(filepath.Join(sessions, "*", "*", "*", "rollout-*-"+id+".jsonl"))
	if err != nil || len(want) == 0 {
		t.Fatalf("glob: %v, %v", want, err)
	}
	for _, timed := range []bool{false, true} {
		in := TranscriptInput{Home: home, ConversationID: id}
		if timed {
			in.Done = deadlineDone(t, 150*time.Millisecond)
		}
		r := within(t, fifo, func() lookupResult {
			path, ok := NewCodex().TranscriptPaths(in)
			return lookupResult{path, ok}
		})
		if !r.ok || r.path != want[0] {
			t.Fatalf("timed=%v: TranscriptPaths = %q, %v; want filepath.Glob's first match %q", timed, r.path, r.ok, want[0])
		}
	}
	type readResult struct {
		text string
		err  error
	}
	r := within(t, fifo, func() readResult {
		text, err := NewCodex().LastAssistantMessage(TranscriptInput{Home: home, ConversationID: id})
		return readResult{text, err}
	})
	if r.err != nil || r.text == "" {
		t.Fatalf("read: %q, %v", r.text, r.err)
	}
	return want[0]
}

// Pi's whole session directory being a FIFO is a case of the same rule: the
// lookup refuses it without waiting for a writer, under a deadline or not,
// and the read reports no transcript.
func TestPiLookupDoesNotStallWhenSessionDirectoryIsFIFO(t *testing.T) {
	const id = "8b9c0d1e-2f3a-4b4c-9d5e-7f8a9b0c1d2e"
	home := t.TempDir()
	fifo := filepath.Join(home, ".pi", "agent", "sessions", piEncodeCwd("/work/proj"))
	lookupFIFO(t, fifo)
	for _, timed := range []bool{false, true} {
		in := TranscriptInput{Home: home, CWD: "/work/proj", ConversationID: id}
		if timed {
			in.Done = deadlineDone(t, 150*time.Millisecond)
		}
		err := within(t, fifo, func() error {
			_, err := NewPi().LastAssistantMessage(in)
			return err
		})
		if !errors.Is(err, ErrNoTranscript) && !errors.Is(err, ErrTranscriptReadStopped) {
			t.Fatalf("timed=%v: read over a FIFO session directory: %v; want no transcript (or the stop)", timed, err)
		}
		if !timed && !errors.Is(err, ErrNoTranscript) {
			t.Fatalf("untimed read over a FIFO session directory: %v; want ErrNoTranscript", err)
		}
	}
}

// readDirUntil refuses a path that is not a directory at once, rather than
// opening it and waiting.
func TestReadDirUntilRefusesFIFOWithoutBlocking(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "fifo")
	lookupFIFO(t, fifo)
	type result struct {
		n   int
		err error
	}
	r := within(t, fifo, func() result {
		entries, err := readDirUntil(fifo, nil)
		return result{len(entries), err}
	})
	if r.err == nil || errors.Is(r.err, ErrTranscriptReadStopped) || r.n != 0 {
		t.Fatalf("readDirUntil(FIFO) = %d entries, %v; want a refusal", r.n, r.err)
	}
}
