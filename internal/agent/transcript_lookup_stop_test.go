package agent

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// heldEntry is a directory entry whose Name blocks until release is closed the
// first time it is called on a held entry, and counts every Name call.
type heldEntry struct {
	name    string
	hold    bool
	reached chan<- struct{}
	release <-chan struct{}
	once    *sync.Once
	calls   *atomic.Int64
}

func (e heldEntry) Name() string {
	e.calls.Add(1)
	if e.hold {
		e.once.Do(func() { close(e.reached) })
		<-e.release
	}
	return e.name
}
func (e heldEntry) IsDir() bool                { return false }
func (e heldEntry) Type() fs.FileMode          { return 0 }
func (e heldEntry) Info() (fs.FileInfo, error) { return nil, errors.New("no info") }

// The wait's deadline stops Pi's transcript lookup itself, not only the read
// after it: a lookup held at its first directory entry while the deadline
// passes scans none of the remaining entries once released, finds nothing,
// and the read reports the stop.
func TestPiLookupStopsScanningEntriesOnceDone(t *testing.T) {
	const id = "0f8d2c1e-4b5a-4c3d-9e8f-7a6b5c4d3e2f"
	const rest = 4096
	reached := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int64
	once := &sync.Once{}
	entries := []fs.DirEntry{heldEntry{name: "a.jsonl", hold: true, reached: reached, release: release, once: once, calls: &calls}}
	for i := 0; i < rest; i++ {
		entries = append(entries, heldEntry{name: fmt.Sprintf("2026-%05d_other.jsonl", i), once: once, calls: &calls})
	}
	// The match is the very last entry, so a scan that ignored done would find it.
	entries = append(entries, heldEntry{name: "2026-99999_" + id + ".jsonl", once: once, calls: &calls})
	orig := piReadDir
	piReadDir = func(string, <-chan struct{}) ([]os.DirEntry, error) { return entries, nil }
	t.Cleanup(func() { piReadDir = orig })

	done := make(chan struct{})
	type result struct {
		text string
		err  error
	}
	out := make(chan result, 1)
	go func() {
		text, err := NewPi().LastAssistantMessage(TranscriptInput{Done: done, Home: t.TempDir(), CWD: "/work", ConversationID: id})
		out <- result{text, err}
	}()
	<-reached
	close(done)
	close(release)
	select {
	case r := <-out:
		if !errors.Is(r.err, ErrTranscriptReadStopped) || r.text != "" {
			t.Fatalf("stopped lookup: got %q, %v; want ErrTranscriptReadStopped", r.text, r.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stopped lookup did not return")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("the lookup looked at %d entries; after the deadline it must look at none past the held one", got)
	}
}

// Pi's lookup, unstopped, still finds the transcript among many entries; with
// done already closed it never reads the directory and the read reports the
// stop rather than "no transcript".
func TestPiLookupFindsAndStopsOnRealDirectory(t *testing.T) {
	const id = "1a2b3c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d"
	home := t.TempDir()
	dir := filepath.Join(home, ".pi", "agent", "sessions", piEncodeCwd("/work/proj"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2*readDirBatch+7; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("2026-%05d_other.jsonl", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	body := `{"type":"message","message":{"role":"assistant","content":[{"type":"text","text":"hi"}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "2026-99999_"+id+".jsonl"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	reads := recordPiReadDir(t)
	in := TranscriptInput{Home: home, CWD: "/work/proj", ConversationID: id}
	if text, err := NewPi().LastAssistantMessage(in); err != nil || text != "hi" {
		t.Fatalf("unstopped read: %q, %v", text, err)
	}
	in.Done = closedDone()
	before := len(*reads)
	if text, err := NewPi().LastAssistantMessage(in); !errors.Is(err, ErrTranscriptReadStopped) || text != "" {
		t.Fatalf("stopped read: %q, %v; want ErrTranscriptReadStopped", text, err)
	}
	if len(*reads) != before {
		t.Fatalf("a read stopped before it began still listed the transcript directory")
	}
}

// writeCodexRollouts lays out <home>/.codex/sessions/<y>/<m>/<d>/rollout-<n>-<id>.jsonl
// for each date.
func writeCodexRollouts(t *testing.T, home, id string, dates ...string) string {
	t.Helper()
	sessions := filepath.Join(home, ".codex", "sessions")
	for i, date := range dates {
		dir := filepath.Join(sessions, date)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		body := fmt.Sprintf(`{"type":"event_msg","payload":{"type":"agent_message","message":"reply %d"}}`+"\n", i)
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("rollout-2026-%02d-%s.jsonl", i, id)), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return sessions
}

// Codex's walk across the date directories picks exactly what filepath.Glob
// would (its first match), so stopping it at done changes no found path.
func TestCodexLookupMatchesGlobOrder(t *testing.T) {
	const id = "2b3c4d5e-6f7a-4b8c-9d0e-1f2a3b4c5d6e"
	home := t.TempDir()
	sessions := writeCodexRollouts(t, home, id, "2026/11/29", "2026/01/03", "2025/12/31", "2026/01/02")
	if err := os.MkdirAll(filepath.Join(sessions, "2024", "07"), 0o700); err != nil {
		t.Fatal(err)
	}
	want, err := filepath.Glob(filepath.Join(sessions, "*", "*", "*", "rollout-*-"+id+".jsonl"))
	if err != nil || len(want) == 0 {
		t.Fatalf("glob: %v, %v", want, err)
	}
	got, ok := NewCodex().TranscriptPaths(TranscriptInput{Home: home, ConversationID: id})
	if !ok || got != want[0] {
		t.Fatalf("TranscriptPaths = %q, %v; want filepath.Glob's first match %q", got, ok, want[0])
	}
	if _, ok := NewCodex().TranscriptPaths(TranscriptInput{Home: home, ConversationID: "3c4d5e6f-7a8b-4c9d-8e0f-2a3b4c5d6e7f"}); ok {
		t.Fatal("an id with no rollout was located")
	}
}

// The wait's deadline stops Codex's walk across the date directories: once
// done closes mid-walk, no further directory is listed, nothing is located,
// and the read reports the stop rather than a reply found later.
func TestCodexLookupStopsWalkingOnceDone(t *testing.T) {
	const id = "4d5e6f7a-8b9c-4d0e-9f1a-3b4c5d6e7f8a"
	home := t.TempDir()
	writeCodexRollouts(t, home, id, "2026/01/01", "2026/02/01", "2026/03/01")
	done := make(chan struct{})
	var reads []string
	orig := codexReadDir
	codexReadDir = func(dir string, d <-chan struct{}) ([]os.DirEntry, error) {
		reads = append(reads, dir)
		entries, err := orig(dir, d)
		if len(reads) == 2 {
			close(done) // the deadline passes while the walk is in flight
		}
		return entries, err
	}
	t.Cleanup(func() { codexReadDir = orig })
	text, err := NewCodex().LastAssistantMessage(TranscriptInput{Done: done, Home: home, ConversationID: id})
	if !errors.Is(err, ErrTranscriptReadStopped) || text != "" {
		t.Fatalf("stopped walk: got %q, %v; want ErrTranscriptReadStopped", text, err)
	}
	if len(reads) != 2 {
		t.Fatalf("the walk listed %d directories (%v); after the deadline it must list none", len(reads), reads)
	}
	codexReadDir = orig
	if text, err := NewCodex().LastAssistantMessage(TranscriptInput{Home: home, ConversationID: id}); err != nil || text != "reply 0" {
		t.Fatalf("unstopped read: %q, %v; want reply 0", text, err)
	}
}

// A lookup that only produces its path after the deadline has passed is late
// evidence: the read never opens it and reports the stop.
func TestLookupFinishedAfterDoneIsNeverRead(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "events.jsonl")
	if err := os.WriteFile(path, []byte(`{"type":"assistant.message","data":{"content":"late"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	locate := func(TranscriptInput) (string, bool) {
		close(done)
		return path, true
	}
	text, err := lastAssistantLocated(TranscriptInput{Done: done}, locate, copilotLastAssistantText)
	if !errors.Is(err, ErrTranscriptReadStopped) || text != "" {
		t.Fatalf("late lookup: got %q, %v; want ErrTranscriptReadStopped", text, err)
	}
	located := func(TranscriptInput) (string, bool) { return path, true }
	if text, err := lastAssistantLocated(TranscriptInput{}, located, copilotLastAssistantText); err != nil || text != "late" {
		t.Fatalf("timely lookup: %q, %v", text, err)
	}
}

// Listing a directory stops between batches once done closes, and an
// unstopped listing is os.ReadDir's, sorted by name.
func TestReadDirUntilStopsAndSorts(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < readDirBatch+3; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%04d", readDirBatch+3-i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := readDirUntil(dir, nil)
	want, werr := os.ReadDir(dir)
	if err != nil || werr != nil || len(got) != len(want) {
		t.Fatalf("unstopped: %d entries (%v); os.ReadDir %d (%v)", len(got), err, len(want), werr)
	}
	for i := range got {
		if got[i].Name() != want[i].Name() {
			t.Fatalf("entry %d: %q, want %q", i, got[i].Name(), want[i].Name())
		}
	}
	if got, err := readDirUntil(dir, closedDone()); !errors.Is(err, ErrTranscriptReadStopped) || got != nil {
		t.Fatalf("stopped: %d entries, %v", len(got), err)
	}
}
