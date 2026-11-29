package agent

import (
	"errors"
	"strings"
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
