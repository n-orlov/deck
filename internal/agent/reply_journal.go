package agent

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ReplyJournal is the optional interface of an adapter whose transcript is a
// file of records, one a line, that the agent appends to, so the replies it
// did not hold at some moment are the ones after where it then ended (R558).
type ReplyJournal interface {
	// ReplyFile locates the conversation's transcript.
	ReplyFile(in TranscriptInput) (path string, ok bool)
	// ReplyPlaces is where ReplyFile finds the transcript of any conversation
	// the session can have: it does not ask for in.ConversationID.
	ReplyPlaces(in TranscriptInput) []TranscriptPlace
	// ReplyText is the text of one line when it is an assistant record of the
	// conversation that has any.
	ReplyText(line string) (string, bool)
}

// ReplyMark is how far the transcripts of a session went at one moment: all of
// those its conversation can have, because deck can learn only later which
// conversation that is.
type ReplyMark struct {
	held transcriptCensus
	// At is that moment, in milliseconds. It alone tells the old records from
	// the new in a transcript that was not marked.
	At int64
}

// MarkReplies marks the transcripts the session can have; the caller sets At.
// With an error the mark is zero: nothing was marked.
func MarkReplies(j ReplyJournal, in TranscriptInput) (ReplyMark, error) {
	held, err := takeCensus(j.ReplyPlaces(in), in.Done)
	if err != nil {
		return ReplyMark{}, err
	}
	// Also when the folder it is in cannot be listed.
	if path, ok := j.ReplyFile(in); ok {
		held.add(path)
	}
	if readStopped(in.Done) {
		return ReplyMark{}, ErrTranscriptReadStopped
	}
	return ReplyMark{held: held}, nil
}

// RepliedSince reports whether the transcript holds an assistant record that
// it did not hold at mark, whatever that record's text. Records of any other
// kind are none. Of a transcript that came after the mark every record is new,
// except one that says it is older: the agent copied that one from another.
//
// A transcript the mark says nothing of (its place could not be listed then, or
// is another now) is marked now, and the mark to ask with next is returned: of
// what it holds already, only a record dated after the mark's moment is new.
func RepliedSince(j ReplyJournal, in TranscriptInput, mark ReplyMark) (bool, ReplyMark, error) {
	path, ok := j.ReplyFile(in)
	if readStopped(in.Done) {
		return false, mark, ErrTranscriptReadStopped
	}
	if !ok {
		return false, mark, nil
	}
	if size, marked := mark.held.sizes[path]; marked {
		replied, err := repliedAfter(j, path, size, in.Done)
		return replied, mark, err
	}
	if mark.held.lacked(path) {
		replied, err := repliedFrom(j, path, 0, in.Done, func(line string) bool { return !recordedBefore(line, mark.At) })
		return replied, mark, err
	}
	return repliedUnmarked(j, path, in.Done, mark)
}

// repliedAfter is RepliedSince for a transcript that had size bytes at the mark.
func repliedAfter(j ReplyJournal, path string, size int64, done <-chan struct{}) (bool, error) {
	from, err := recordsEnd(path, size, done)
	if err != nil {
		return false, err
	}
	return repliedFrom(j, path, from, done, func(string) bool { return true })
}

// repliedUnmarked is RepliedSince for a transcript that mark says nothing of.
func repliedUnmarked(j ReplyJournal, path string, done <-chan struct{}, mark ReplyMark) (bool, ReplyMark, error) {
	// Marked before it is read: a record written in between is still after it.
	info, err := os.Stat(path)
	if err != nil {
		return false, mark, ErrNoTranscript
	}
	replied, err := repliedFrom(j, path, 0, done, func(line string) bool { return recordedAfter(line, mark.At) })
	if err != nil {
		return false, mark, err
	}
	next := mark
	next.held.sizes = maps.Clone(mark.held.sizes)
	if next.held.sizes == nil {
		next.held.sizes = map[string]int64{}
	}
	next.held.sizes[path] = info.Size()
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
	made, ok := recordedAt(line)
	return ok && made.UnixMilli() > at
}

// recordedBefore reports whether the record says it was made before the second
// the millisecond at is in (some agents date a record to the second). One that
// carries no time does not.
func recordedBefore(line string, at int64) bool {
	made, ok := recordedAt(line)
	return ok && made.Unix() < at/1000
}

// recordedAt is the time a record says it was made, when it says one.
func recordedAt(line string) (time.Time, bool) {
	var record struct {
		Timestamp string `json:"timestamp"`
		CreatedAt string `json:"created_at"` // agy
	}
	if json.Unmarshal([]byte(line), &record) != nil {
		return time.Time{}, false
	}
	made, err := time.Parse(time.RFC3339, record.Timestamp+record.CreatedAt)
	return made, err == nil
}

// recordsEnd is the offset just after the last complete record in the first
// size bytes of the file at path: a last line the agent had only partly written
// is not one.
func recordsEnd(path string, size int64, done <-chan struct{}) (int64, error) {
	f, now, err := claudeOpen(path)
	if err != nil {
		return 0, ErrNoTranscript
	}
	defer func() { _ = f.Close() }()
	size = min(size, now)
	for _, window := range claudeReadWindows {
		data, start, ok := claudeWindow(f, size, window, done)
		if !ok {
			return 0, ErrNoTranscript
		}
		data = data[:min(int64(len(data)), size-start)] // without what was added since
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

// ReplyPlaces is the project folders of the working directory.
func (Claude) ReplyPlaces(in TranscriptInput) []TranscriptPlace {
	root := claudeConfigRoot(NameProbeInput{Home: in.Home, Env: in.Env})
	if root == "" || in.CWD == "" {
		return nil
	}
	return foldersOf(claudeTranscriptCandidates(root, in.CWD, placeholderID))
}

// ReplyText is the reply of one transcript line.
func (Claude) ReplyText(line string) (string, bool) { return claudeEntryText(line) }

// ReplyFile is the conversation's rollout.
func (c Codex) ReplyFile(in TranscriptInput) (string, bool) { return c.TranscriptPaths(in) }

// ReplyPlaces is the rollouts of every day.
func (Codex) ReplyPlaces(in TranscriptInput) []TranscriptPlace {
	return transcriptPlace(codexSessionsDir(in), anyName, anyName, anyName, func(name string) bool {
		return strings.HasPrefix(name, "rollout-") && jsonlName(name)
	})
}

// ReplyText is the reply of one rollout line.
func (Codex) ReplyText(line string) (string, bool) { return codexLineText(line) }

// ReplyFile is the conversation's events.jsonl.
func (c Copilot) ReplyFile(in TranscriptInput) (string, bool) { return c.TranscriptPaths(in) }

// ReplyPlaces is the events.jsonl of every conversation.
func (Copilot) ReplyPlaces(in TranscriptInput) []TranscriptPlace {
	root := copilotRoot(in.Env, in.Home)
	if root == "" {
		return nil
	}
	return transcriptPlace(filepath.Join(root, "session-state"), anyName, named("events.jsonl"))
}

// ReplyText is the reply of one event line.
func (Copilot) ReplyText(line string) (string, bool) { return copilotLineText(line) }

// ReplyFile is the conversation's session jsonl.
func (p Pi) ReplyFile(in TranscriptInput) (string, bool) { return p.TranscriptPaths(in) }

// ReplyPlaces is the session folder of the working directory.
func (Pi) ReplyPlaces(in TranscriptInput) []TranscriptPlace {
	return transcriptPlace(piSessionsDir(in), jsonlName)
}

// ReplyText is the reply of one entry line.
func (Pi) ReplyText(line string) (string, bool) { return piLineText(line) }

// ReplyFile is the conversation's transcript.
func (q Qwen) ReplyFile(in TranscriptInput) (string, bool) { return q.TranscriptPaths(in) }

// ReplyPlaces is the chats folders of the working directory.
func (Qwen) ReplyPlaces(in TranscriptInput) []TranscriptPlace {
	in.ConversationID = placeholderID
	return foldersOf(qwenTranscriptCandidates(in))
}

// ReplyText is the reply of one transcript line.
func (Qwen) ReplyText(line string) (string, bool) { return qwenLineText(line) }

// ReplyFile is the conversation's transcript.
func (a Agy) ReplyFile(in TranscriptInput) (string, bool) { return a.TranscriptPaths(in) }

// ReplyPlaces is the transcript of every conversation in the brain folder.
func (Agy) ReplyPlaces(in TranscriptInput) []TranscriptPlace {
	return transcriptPlace(agyBrainDir(in), anyName, named(".system_generated"), named("logs"), named("transcript_full.jsonl"))
}

// ReplyText is the reply of one transcript line.
func (Agy) ReplyText(line string) (string, bool) { return agyLineText(line) }
