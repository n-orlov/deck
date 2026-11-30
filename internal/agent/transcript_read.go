package agent

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
)

// ErrNoTranscript reports that an adapter could not locate, or could not read,
// the conversation's transcript.
var ErrNoTranscript = errors.New("no transcript found for the conversation")

// ErrNoAssistantMessage reports that the transcript exists but holds no
// assistant message yet.
var ErrNoAssistantMessage = errors.New("the transcript holds no assistant message yet")

// TranscriptReader is the optional interface of an adapter that can read the
// last assistant message out of its agent's own transcript. LastAssistantMessage
// returns ErrNoTranscript when the transcript cannot be located or read and
// ErrNoAssistantMessage when it holds no assistant message yet; a trailing line
// the agent has only partly written is ignored.
type TranscriptReader interface {
	LastAssistantMessage(in TranscriptInput) (string, error)
}

// ErrTranscriptReadStopped reports that a read was stopped by the caller
// (TranscriptInput.Done closed) before it found an answer; whatever it had
// read so far is not a result.
var ErrTranscriptReadStopped = errors.New("the transcript read was stopped")

// readStopped reports whether done is closed; a nil done never is.
func readStopped(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}

// lastAssistantFromTail reads the transcript at path through growing tail
// windows (claudeReadWindows) and scans each from its end with scan, which
// receives the window's bytes and done and reports the text it found. The read
// stops, with ErrTranscriptReadStopped, as soon as done is closed: between
// windows, between chunks of a window and between lines of a scan.
func lastAssistantFromTail(path string, done <-chan struct{}, scan func(data []byte, done <-chan struct{}) (string, bool)) (string, error) {
	for _, window := range claudeReadWindows {
		if readStopped(done) {
			return "", ErrTranscriptReadStopped
		}
		tail, whole, ok := claudeReadTailBytes(path, window, done)
		if readStopped(done) {
			return "", ErrTranscriptReadStopped
		}
		if !ok {
			return "", ErrNoTranscript
		}
		if text, found := scan(tail, done); found {
			return text, nil
		}
		if whole {
			break
		}
	}
	if readStopped(done) {
		return "", ErrTranscriptReadStopped
	}
	return "", ErrNoAssistantMessage
}

// scanLinesBackward calls fn on the lines of data from the last to the first
// until it reports a text, or done is closed (then nothing is found).
func scanLinesBackward(data []byte, done <-chan struct{}, fn func(line string) (string, bool)) (string, bool) {
	lines := strings.Split(string(data), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if readStopped(done) {
			return "", false
		}
		if text, ok := fn(lines[i]); ok {
			return text, true
		}
	}
	return "", false
}

// lastAssistantLocated is LastAssistantMessage for an adapter whose transcript
// is found by locate: the lookup is part of the read, so a read stopped before
// or during it reports ErrTranscriptReadStopped, and a path the lookup only
// produced after done closed is never read.
func lastAssistantLocated(in TranscriptInput, locate func(TranscriptInput) (string, bool), scan func(data []byte, done <-chan struct{}) (string, bool)) (string, error) {
	if readStopped(in.Done) {
		return "", ErrTranscriptReadStopped
	}
	path, ok := locate(in)
	if readStopped(in.Done) {
		return "", ErrTranscriptReadStopped
	}
	if !ok {
		return "", ErrNoTranscript
	}
	return lastAssistantFromTail(path, in.Done, scan)
}

// readDirBatch is how many directory entries readDirUntil reads between two
// looks at done.
const readDirBatch = 256

// readDirUntil reads dir's entries sorted by name, as os.ReadDir does, but in
// batches of readDirBatch, and gives up with ErrTranscriptReadStopped as soon
// as done is closed. It opens dir O_NONBLOCK|O_DIRECTORY, so anything at that
// path that is not a directory (a FIFO with no writer, a device) is refused at
// once instead of holding the open past the caller's deadline.
func readDirUntil(dir string, done <-chan struct{}) ([]fs.DirEntry, error) {
	if readStopped(done) {
		return nil, ErrTranscriptReadStopped
	}
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_DIRECTORY, 0) //nolint:gosec // G304: a directory listed read-only under the transcript root, opened without blocking; nothing in it is executed
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var entries []fs.DirEntry
	for {
		batch, err := f.ReadDir(readDirBatch)
		entries = append(entries, batch...)
		if readStopped(done) {
			return nil, ErrTranscriptReadStopped
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	return entries, nil
}

// errNoMatch reports that firstMatchUntil found nothing.
var errNoMatch = errors.New("no entry matches")

// firstMatchUntil returns the first path, in filepath.Glob's order, under dir
// whose successive components satisfy matchers (one name predicate per level;
// dir itself is literal; a predicate never interprets the name as a pattern), listing each directory with readDir
// (readDirUntil, or a test's stand-in). It looks at done before every directory read
// and every entry, and returns ErrTranscriptReadStopped once done is closed,
// so a lookup over a large tree stops when its caller does; errNoMatch when
// nothing matches. An unreadable directory, like a bad pattern, matches
// nothing, as in filepath.Glob.
func firstMatchUntil(readDir func(string, <-chan struct{}) ([]fs.DirEntry, error), dir string, matchers []func(string) bool, done <-chan struct{}) (string, error) {
	if readStopped(done) {
		return "", ErrTranscriptReadStopped
	}
	if len(matchers) == 0 {
		return "", errNoMatch
	}
	match, rest := matchers[0], matchers[1:]
	entries, err := readDir(dir, done)
	if errors.Is(err, ErrTranscriptReadStopped) {
		return "", err
	}
	for _, entry := range entries {
		found, err := matchEntryUntil(readDir, dir, entry, match, rest, done)
		if !errors.Is(err, errNoMatch) {
			return found, err
		}
	}
	return "", errNoMatch
}

// matchEntryUntil is firstMatchUntil's step for one entry of dir: the entry's
// path when its name satisfies match and no level is left, the first match
// below it for the rest, ErrTranscriptReadStopped once done is closed, and
// errNoMatch otherwise. Like filepath.Glob it descends only into an entry that
// is a directory, or a link to one; any other entry (a FIFO, a socket, a
// regular file) whose name matches an inner level matches nothing and is never
// opened.
func matchEntryUntil(readDir func(string, <-chan struct{}) ([]fs.DirEntry, error), dir string, entry fs.DirEntry, match func(string) bool, rest []func(string) bool, done <-chan struct{}) (string, error) {
	if readStopped(done) {
		return "", ErrTranscriptReadStopped
	}
	if !match(entry.Name()) {
		return "", errNoMatch
	}
	path := filepath.Join(dir, entry.Name())
	if len(rest) == 0 {
		return path, nil
	}
	if !entryIsDir(path, entry) {
		return "", errNoMatch
	}
	return firstMatchUntil(readDir, path, rest, done)
}

// entryIsDir reports whether entry, found at path, is a directory, following
// a symbolic link as filepath.Glob does (os.Stat never blocks on what it
// names).
func entryIsDir(path string, entry fs.DirEntry) bool {
	if entry.IsDir() {
		return true
	}
	if entry.Type()&fs.ModeSymlink == 0 {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
