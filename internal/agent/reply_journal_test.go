package agent

import (
	"os"
	"path/filepath"
	"testing"
)

type fileJournal struct {
	Claude
	path string
}

func (j fileJournal) ReplyFile(TranscriptInput) (string, bool) { return j.path, j.path != "" }

// R558: a reply is new when the transcript did not hold it at the mark, also
// one that was only partly written then; other records are none.
func TestRepliedSinceCountsOnlyAssistantRecordsAfterTheMark(t *testing.T) {
	const reply = `{"type":"assistant","message":{"role":"assistant","content":"Done."}}`
	const other = `{"type":"user","message":{"role":"user","content":"go"}}` + "\n" + `{"type":"ai-title","aiTitle":"t"}` + "\n"
	cases := []struct {
		name, held, added string
		want              bool
	}{
		{"the same text again", reply + "\n", reply + "\n", true},
		{"nothing added", reply + "\n", "", false},
		{"a prompt and a title", reply + "\n", other, false},
		{"a record partly written at the mark", reply + "\n" + reply[:20], reply[20:] + "\n", true},
		{"a whole record whose line had not ended", reply, "\n", false},
		{"a transcript that was empty", "", reply + "\n", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			j := fileJournal{path: filepath.Join(t.TempDir(), "t.jsonl")}
			if err := os.WriteFile(j.path, []byte(tc.held), 0o600); err != nil {
				t.Fatal(err)
			}
			mark, err := MarkReplies(j, TranscriptInput{})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(j.path, []byte(tc.held+tc.added), 0o600); err != nil {
				t.Fatal(err)
			}
			got, _, err := RepliedSince(j, TranscriptInput{}, mark)
			if err != nil || got != tc.want {
				t.Errorf("RepliedSince = %v, %v (mark %d), want %v", got, err, mark.End, tc.want)
			}
		})
	}
}

// journalSteps writes the transcript of conversation "c" and asks it for replies.
type journalSteps struct {
	t    *testing.T
	j    fileJournal
	mark ReplyMark
}

func (s *journalSteps) write(records string) {
	s.t.Helper()
	f, err := os.OpenFile(s.j.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.WriteString(records); err != nil {
		s.t.Fatal(err)
	}
}

func (s *journalSteps) asks(j ReplyJournal, want bool) {
	s.t.Helper()
	got, next, err := RepliedSince(j, TranscriptInput{ConversationID: "c"}, s.mark)
	if err != nil || got != want {
		s.t.Errorf("mark %+v: RepliedSince = %v, %v, want %v", s.mark, got, err, want)
	}
	s.mark = next
}

const (
	undatedReply = `{"type":"assistant","message":{"role":"assistant","content":"Done."}}` + "\n"
	// The mark's moment in these tests, and a reply from before and after it.
	markedAt   = 1_800_000_000_000 // 2027-01-15T08:00:00Z
	datedAtOld = `{"type":"assistant","timestamp":"2027-01-15T08:00:00.000Z","message":{"role":"assistant","content":"Done."}}` + "\n"
	datedAtNew = `{"type":"assistant","timestamp":"2027-01-15T08:00:00.001Z","message":{"role":"assistant","content":"Done."}}` + "\n"
)

// R558: a marked conversation that had no transcript yet holds only new
// records once it has one.
func TestRepliedSinceOfATranscriptThatCameLater(t *testing.T) {
	s := &journalSteps{t: t, j: fileJournal{path: filepath.Join(t.TempDir(), "t.jsonl")}}
	var err error
	if s.mark, err = MarkReplies(fileJournal{}, TranscriptInput{ConversationID: "c"}); err != nil || s.mark != (ReplyMark{Conversation: "c"}) {
		t.Fatalf("mark %+v %v", s.mark, err)
	}
	s.asks(fileJournal{}, false)
	s.write(undatedReply)
	s.asks(s.j, true)
}

// R558: a transcript that was not marked (its conversation was not known, was
// another, or could not be read) holds old replies and new ones: new are those
// dated after the mark's moment, and those that come once it has been seen.
func TestRepliedSinceOfATranscriptThatWasNotMarked(t *testing.T) {
	marks := map[string]ReplyMark{
		"no conversation known": {At: markedAt},
		"another conversation":  {At: markedAt, Conversation: "before", Path: "/made-up/before.jsonl", End: 7},
		"another with no file":  {At: markedAt, Conversation: "before"},
		"the same, moved":       {At: markedAt, Conversation: "c", Path: "/made-up/c.jsonl", End: 7},
	}
	for name, mark := range marks {
		start := func(t *testing.T) *journalSteps {
			return &journalSteps{t: t, j: fileJournal{path: filepath.Join(t.TempDir(), "t.jsonl")}, mark: mark}
		}
		t.Run(name+"/an old reply, then a new one", func(t *testing.T) {
			s := start(t)
			s.write(undatedReply + datedAtOld)
			s.asks(s.j, false)
			s.asks(s.j, false)
			s.write(undatedReply)
			s.asks(s.j, true)
		})
		t.Run(name+"/a reply dated after the mark", func(t *testing.T) {
			s := start(t)
			s.write(datedAtOld + datedAtNew)
			s.asks(s.j, true)
		})
	}
	t.Run("seen before it has a file", func(t *testing.T) {
		s := &journalSteps{t: t, j: fileJournal{path: filepath.Join(t.TempDir(), "t.jsonl")}, mark: ReplyMark{At: markedAt}}
		s.asks(fileJournal{}, false)
		s.write(undatedReply)
		s.asks(s.j, true)
	})
}

// R558: the time of a record, also as Antigravity writes it.
func TestRecordedAfter(t *testing.T) {
	for line, want := range map[string]bool{
		datedAtNew:   true,
		datedAtOld:   false,
		undatedReply: false,
		`{"type":"PLANNER_RESPONSE","created_at":"2027-01-15T08:00:01Z"}`:  true,
		`{"type":"PLANNER_RESPONSE","created_at":"2027-01-15T07:59:59Z"}`:  false,
		`{"type":"assistant","timestamp":"2027-01-15T10:00:00.000+02:00"}`: false,
		`{"type":"assistant","timestamp":"soon"}`:                          false,
		`{"type":"assistant","timestamp":1900000000000}`:                   false,
		"not a record": false,
	} {
		if got := recordedAfter(line, markedAt); got != want {
			t.Errorf("recordedAfter(%s) = %v, want %v", line, got, want)
		}
	}
}

// R558: a Claude conversation that has had no prompt has no transcript, and is
// marked as such: its first reply is new.
func TestClaudeReplyFileIsNoneBeforeTheFirstPrompt(t *testing.T) {
	in := TranscriptInput{Home: t.TempDir(), CWD: "/work", ConversationID: "11111111-2222-4333-8444-555555555555"}
	mark, err := MarkReplies(NewClaude(), in)
	if err != nil || mark != (ReplyMark{Conversation: in.ConversationID}) {
		t.Fatalf("mark %+v %v", mark, err)
	}
	path := filepath.Join(in.Home, ".claude", "projects", "-work", in.ConversationID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(undatedReply), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _, err := RepliedSince(NewClaude(), in, mark); !got || err != nil {
		t.Errorf("RepliedSince = %v, %v", got, err)
	}
}

// R558: every adapter that reads a transcript can be marked.
func TestEveryTranscriptReaderIsAReplyJournal(t *testing.T) {
	for _, adapter := range []Adapter{NewClaude(), NewCodex(), NewCopilot(), NewPi(), NewQwen(), NewAgy()} {
		if _, ok := adapter.(ReplyJournal); !ok {
			t.Errorf("%T reads a transcript but cannot be marked", adapter)
		}
	}
}
