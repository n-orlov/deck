package agent

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"time"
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

// ReplyMark is how far a conversation's transcript went at one moment.
type ReplyMark struct {
	// Conversation is the one that was marked, "" when none was known or its
	// transcript could not be read.
	Conversation string
	// Path is its transcript, "" when it had none.
	Path string
	// End is the offset just after the last complete record.
	End int64
	// At is that moment, in milliseconds. It alone tells the old records from
	// the new in a transcript that was not marked.
	At int64
}

// MarkReplies reads the records the conversation's transcript holds now; the
// caller sets At. With an error the mark is zero: nothing was marked.
func MarkReplies(j ReplyJournal, in TranscriptInput) (ReplyMark, error) {
	path, ok := j.ReplyFile(in)
	if readStopped(in.Done) {
		return ReplyMark{}, ErrTranscriptReadStopped
	}
	if !ok {
		return ReplyMark{Conversation: in.ConversationID}, nil
	}
	end, err := recordsEnd(path, in.Done)
	if err != nil {
		return ReplyMark{}, err
	}
	return ReplyMark{Conversation: in.ConversationID, Path: path, End: end}, nil
}

// covers reports whether the mark tells what the transcript at path held: it
// is the one marked, or the marked conversation had none yet.
func (m ReplyMark) covers(conversation, path string) bool {
	return path == m.Path || (m.Path == "" && conversation == m.Conversation)
}

// RepliedSince reports whether the transcript holds an assistant record that
// it did not hold at mark, whatever that record's text. Records of any other
// kind are none.
//
// A transcript the mark says nothing of (it could not be read then, or its
// conversation became known or was changed after) is marked now, and the mark
// to ask with next is returned: of what it holds already, only a record dated
// after the mark's moment is new.
func RepliedSince(j ReplyJournal, in TranscriptInput, mark ReplyMark) (bool, ReplyMark, error) {
	path, ok := j.ReplyFile(in)
	switch {
	case readStopped(in.Done):
		return false, mark, ErrTranscriptReadStopped
	case !ok && mark.Conversation == in.ConversationID:
		return false, mark, nil
	case !ok || !mark.covers(in.ConversationID, path):
		return repliedUnmarked(j, in, mark)
	}
	from := int64(0)
	if path == mark.Path {
		from = mark.End
	}
	replied, err := repliedFrom(j, path, from, in.Done, func(string) bool { return true })
	return replied, mark, err
}

// repliedUnmarked is RepliedSince for a transcript that mark says nothing of.
func repliedUnmarked(j ReplyJournal, in TranscriptInput, mark ReplyMark) (bool, ReplyMark, error) {
	// Marked before it is read: a record written in between is still after it.
	next, err := MarkReplies(j, in)
	if err != nil {
		return false, mark, err
	}
	next.At = mark.At
	if next.Path == "" {
		return false, next, nil
	}
	replied, err := repliedFrom(j, next.Path, 0, in.Done, func(line string) bool { return recordedAfter(line, mark.At) })
	if err != nil {
		return false, mark, err
	}
	return replied, next, nil
}

// repliedFrom reports whether the file at path holds, from the offset from on,
// an assistant record that counts.
func repliedFrom(j ReplyJournal, path string, from int64, done <-chan struct{}, counts func(line string) bool) (bool, error) {
	data, err := readFrom(path, from, done)
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if _, reply := j.ReplyText(line); reply && counts(line) {
			return true, nil
		}
	}
	return false, nil
}

// recordedAfter reports whether the record says it was made after the
// millisecond at. One that carries no time does not.
func recordedAfter(line string, at int64) bool {
	var record struct {
		Timestamp string `json:"timestamp"`
		CreatedAt string `json:"created_at"` // agy
	}
	if json.Unmarshal([]byte(line), &record) != nil {
		return false
	}
	made, err := time.Parse(time.RFC3339, record.Timestamp+record.CreatedAt)
	return err == nil && made.UnixMilli() > at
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

// ReplyFile is the transcript LastAssistantMessage reads, none while nothing
// is there: Claude writes it with the conversation's first prompt.
func (Claude) ReplyFile(in TranscriptInput) (string, bool) {
	path, ok := claudeReadPath(in)
	return path, ok && transcriptStateAt(path) != transcriptAbsent
}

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
