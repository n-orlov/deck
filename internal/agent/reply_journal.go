package agent

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
)

// ReplyJournal is the optional interface of an adapter whose transcript is a
// file of records, one a line, that the agent appends to, so the replies it
// did not hold at some moment are the ones after where it then ended (R558).
type ReplyJournal interface {
	// ReplyFile locates the conversation's transcript.
	ReplyFile(in TranscriptInput) (path string, ok bool)
	// ReplyText is the text of one line when it is an assistant record of the
	// conversation that has any.
	ReplyText(line string) (string, bool)
}

// ReplyMark is how far a conversation's transcript went at one moment. The
// zero mark is a transcript that did not exist yet.
type ReplyMark struct {
	Path string
	// End is the offset just after the last complete record.
	End int64
}

// MarkReplies reads the records the conversation's transcript holds now.
func MarkReplies(j ReplyJournal, in TranscriptInput) (ReplyMark, error) {
	path, ok := j.ReplyFile(in)
	if readStopped(in.Done) {
		return ReplyMark{}, ErrTranscriptReadStopped
	}
	if !ok {
		return ReplyMark{}, nil
	}
	end, err := recordsEnd(path, in.Done)
	return ReplyMark{Path: path, End: end}, err
}

// RepliedSince reports whether the transcript holds an assistant record that
// it did not hold at mark, whatever that record's text. Records of any other
// kind are none.
func RepliedSince(j ReplyJournal, in TranscriptInput, mark ReplyMark) (bool, error) {
	path, ok := j.ReplyFile(in)
	if readStopped(in.Done) {
		return false, ErrTranscriptReadStopped
	}
	if !ok {
		return false, nil
	}
	from := int64(0)
	if path == mark.Path {
		from = mark.End
	}
	data, err := readFrom(path, from, in.Done)
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if _, reply := j.ReplyText(line); reply {
			return true, nil
		}
	}
	return false, nil
}

// recordsEnd is the offset just after the last complete record of the file at
// path: a last line the agent has only partly written is not one.
func recordsEnd(path string, done <-chan struct{}) (int64, error) {
	f, size, err := claudeOpen(path)
	if err != nil {
		return 0, ErrNoTranscript
	}
	defer func() { _ = f.Close() }()
	for _, window := range claudeReadWindows {
		data, start, ok := claudeWindow(f, size, window, done)
		if !ok {
			return 0, ErrNoTranscript
		}
		if start == 0 || len(data) > 0 {
			return start + completeRecords(data), nil
		}
	}
	return size, nil
}

// completeRecords is the length of data up to the end of its last complete
// record: all of it when the last line, not ended yet, is a whole object.
func completeRecords(data []byte) int64 {
	cut := bytes.LastIndexByte(data, '\n') + 1
	if json.Valid(data[cut:]) {
		return int64(len(data))
	}
	return int64(cut)
}

// readFrom returns what the file at path holds from the offset from on, at
// most the largest read window of it, its newest part.
func readFrom(path string, from int64, done <-chan struct{}) ([]byte, error) {
	f, size, err := claudeOpen(path)
	if err != nil {
		return nil, ErrNoTranscript
	}
	defer func() { _ = f.Close() }()
	from = max(from, size-claudeReadWindows[len(claudeReadWindows)-1])
	if from >= size {
		return nil, nil
	}
	if _, err := f.Seek(from, io.SeekStart); err != nil {
		return nil, ErrNoTranscript
	}
	return readAllUntil(f, done)
}

// ReplyFile is the transcript LastAssistantMessage reads.
func (Claude) ReplyFile(in TranscriptInput) (string, bool) { return claudeReadPath(in) }

// ReplyText is the reply of one transcript line.
func (Claude) ReplyText(line string) (string, bool) { return claudeEntryText(line) }

// ReplyFile is the conversation's rollout.
func (c Codex) ReplyFile(in TranscriptInput) (string, bool) { return c.TranscriptPaths(in) }

// ReplyText is the reply of one rollout line.
func (Codex) ReplyText(line string) (string, bool) { return codexLineText(line) }

// ReplyFile is the conversation's events.jsonl.
func (c Copilot) ReplyFile(in TranscriptInput) (string, bool) { return c.TranscriptPaths(in) }

// ReplyText is the reply of one event line.
func (Copilot) ReplyText(line string) (string, bool) { return copilotLineText(line) }

// ReplyFile is the conversation's session jsonl.
func (p Pi) ReplyFile(in TranscriptInput) (string, bool) { return p.TranscriptPaths(in) }

// ReplyText is the reply of one entry line.
func (Pi) ReplyText(line string) (string, bool) { return piLineText(line) }

// ReplyFile is the conversation's transcript.
func (q Qwen) ReplyFile(in TranscriptInput) (string, bool) { return q.TranscriptPaths(in) }

// ReplyText is the reply of one transcript line.
func (Qwen) ReplyText(line string) (string, bool) { return qwenLineText(line) }

// ReplyFile is the conversation's transcript.
func (a Agy) ReplyFile(in TranscriptInput) (string, bool) { return a.TranscriptPaths(in) }

// ReplyText is the reply of one transcript line.
func (Agy) ReplyText(line string) (string, bool) { return agyLineText(line) }
