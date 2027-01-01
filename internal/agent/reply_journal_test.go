package agent

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fileJournal struct {
	Claude
	path string
}

func (j fileJournal) ReplyFile(TranscriptInput) (string, bool) {
	_, err := os.Stat(j.path)
	return j.path, err == nil
}

func (j fileJournal) ReplyPlaces(TranscriptInput) []TranscriptPlace {
	return foldersOf([]string{j.path})
}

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
				t.Errorf("RepliedSince = %v, %v (mark %+v), want %v", got, err, mark, tc.want)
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

func (s *journalSteps) asks(want bool) {
	s.t.Helper()
	got, next, err := RepliedSince(s.j, TranscriptInput{ConversationID: "c"}, s.mark)
	if err != nil || got != want {
		s.t.Errorf("mark %+v: RepliedSince = %v, %v, want %v", s.mark, got, err, want)
	}
	s.mark = next
}

// marks takes the mark, at markedAt, while deck knows no conversation.
func (s *journalSteps) marks() {
	s.t.Helper()
	var err error
	if s.mark, err = MarkReplies(s.j, TranscriptInput{}); err != nil {
		s.t.Fatal(err)
	}
	s.mark.At = markedAt
}

const (
	undatedReply = `{"type":"assistant","message":{"role":"assistant","content":"Done."}}` + "\n"
	// The mark's moment in these tests, and a reply from before and after it.
	markedAt     = 1_800_000_000_000 // 2027-01-15T08:00:00Z
	datedAtOld   = `{"type":"assistant","timestamp":"2027-01-15T08:00:00.000Z","message":{"role":"assistant","content":"Done."}}` + "\n"
	datedEarlier = `{"type":"assistant","timestamp":"2027-01-15T07:59:59.999Z","message":{"role":"assistant","content":"Done."}}` + "\n"
	datedAtNew   = `{"type":"assistant","timestamp":"2027-01-15T08:00:00.001Z","message":{"role":"assistant","content":"Done."}}` + "\n"
)

func newJournalSteps(t *testing.T) *journalSteps {
	return &journalSteps{t: t, j: fileJournal{path: filepath.Join(t.TempDir(), "t.jsonl")}}
}

// R558: a transcript that came after the mark holds only new records, except
// one that says it is older, which the agent copied there.
func TestRepliedSinceOfATranscriptThatCameLater(t *testing.T) {
	for _, reply := range []string{undatedReply, datedAtOld, datedAtNew} {
		s := newJournalSteps(t)
		s.marks()
		s.asks(false)
		s.write(datedEarlier)
		s.asks(false)
		s.write(reply)
		s.asks(true)
	}
}

// R558: the transcript of a conversation deck does not know yet is marked with
// all the others, so that its replies are told apart by what it held, whether
// or not they carry a date.
func TestRepliedSinceOfAConversationLearnedLater(t *testing.T) {
	for _, reply := range []string{undatedReply, datedAtOld, datedAtNew} {
		s := newJournalSteps(t)
		s.write(undatedReply + datedAtNew)
		s.marks()
		s.asks(false)
		s.write(reply)
		s.asks(true)
	}
}

// R558: a transcript in a place that was not marked (it could not be listed
// then, or is another) holds old replies and new ones: new are those dated
// after the mark's moment, and those that come once it has been seen.
func TestRepliedSinceOfATranscriptThatWasNotMarked(t *testing.T) {
	marks := map[string]func(s *journalSteps){
		"nothing marked": func(s *journalSteps) { s.mark = ReplyMark{At: markedAt} },
		"another folder": func(s *journalSteps) {
			folder := s.j.path
			s.j.path = filepath.Join(s.t.TempDir(), "t.jsonl")
			s.marks()
			s.j.path = folder
		},
		"a folder that could not be read": func(s *journalSteps) {
			s.marks()
			s.mark.held.unread = []string{filepath.Dir(s.j.path)}
		},
	}
	for name, mark := range marks {
		t.Run(name+"/an old reply, then a new one", func(t *testing.T) {
			s := newJournalSteps(t)
			mark(s)
			s.write(undatedReply + datedAtOld)
			s.asks(false)
			s.asks(false)
			s.write(undatedReply)
			s.asks(true)
		})
		t.Run(name+"/a reply dated after the mark", func(t *testing.T) {
			s := newJournalSteps(t)
			mark(s)
			s.write(datedAtOld + datedAtNew)
			s.asks(true)
		})
	}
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
	// To the second: some agents write no more.
	for line, want := range map[string]bool{
		`{"created_at":"2027-01-15T07:59:59Z"}`: true,
		`{"created_at":"2027-01-15T08:00:00Z"}`: false,
		undatedReply:                            false,
	} {
		if got := recordedBefore(line, markedAt+900); got != want {
			t.Errorf("recordedBefore(%s) = %v, want %v", line, got, want)
		}
	}
}

// R558: every adapter that reads a transcript marks those of every conversation
// the session can have, where it then finds them: of one whose id becomes known
// only later the records added since are new, and all of one that came later.
func TestEveryAdapterMarksTheTranscriptsOfEveryConversation(t *testing.T) {
	const (
		known = "11111111-2222-4333-8444-555555555555"
		other = "22222222-2222-4333-8444-555555555555"
	)
	cases := []struct {
		adapter Adapter
		file    string // below the home, ID for the conversation's id
		reply   string
	}{
		{NewClaude(), ".claude/projects/-work/ID.jsonl", undatedReply},
		{NewCodex(), ".codex/sessions/2027/01/15/rollout-2027-01-15T08-00-00-ID.jsonl", `{"type":"event_msg","payload":{"type":"agent_message","message":"Done."}}`},
		{NewCopilot(), ".copilot/session-state/ID/events.jsonl", `{"type":"assistant.message","data":{"messageId":"m","content":"Done."}}`},
		{NewPi(), ".pi/agent/sessions/--work--/2027_ID.jsonl", `{"type":"message","message":{"role":"assistant","content":[{"type":"text","text":"Done."}],"stopReason":"stop"}}`},
		{NewQwen(), ".qwen/projects/-work/chats/ID.jsonl", `{"type":"assistant","message":{"role":"model","parts":[{"text":"Done."}]}}`},
		{NewAgy(), ".gemini/antigravity-cli/brain/ID/.system_generated/logs/transcript_full.jsonl", `{"type":"PLANNER_RESPONSE","content":"Done."}`},
	}
	for _, tc := range cases {
		t.Run(tc.adapter.Kind(), func(t *testing.T) {
			j, ok := tc.adapter.(ReplyJournal)
			if !ok {
				t.Fatal("it cannot be marked")
			}
			home := t.TempDir()
			write := func(id string) {
				path := filepath.Join(home, strings.ReplaceAll(tc.file, "ID", id))
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				(&journalSteps{t: t, j: fileJournal{path: path}}).write(strings.TrimSpace(tc.reply) + "\n")
			}
			write(known)
			mark, err := MarkReplies(j, TranscriptInput{Home: home, CWD: "/work"})
			if err != nil {
				t.Fatal(err)
			}
			mark.At = markedAt
			asks := func(id string, want bool) {
				t.Helper()
				got, _, err := RepliedSince(j, TranscriptInput{Home: home, CWD: "/work", ConversationID: id}, mark)
				if err != nil || got != want {
					t.Errorf("RepliedSince(%s) = %v, %v, want %v", id, got, err, want)
				}
			}
			asks(known, false)
			asks(other, false)
			write(known)
			asks(known, true)
			write(other)
			asks(other, true)
		})
	}
}

// R558: a session whose transcripts' place is not known has none.
func TestReplyPlacesAreNoneWithoutAHome(t *testing.T) {
	for _, adapter := range []Adapter{NewClaude(), NewCodex(), NewCopilot(), NewPi(), NewQwen(), NewAgy()} {
		if places := adapter.(ReplyJournal).ReplyPlaces(TranscriptInput{CWD: "/work"}); len(places) != 0 {
			t.Errorf("%T: %+v", adapter, places)
		}
	}
}

// R558: a census says of a path that nothing was there only when it looked.
func TestTranscriptCensusLacksOnlyWhatItLookedFor(t *testing.T) {
	root := t.TempDir()
	in := func(names ...string) string { return filepath.Join(append([]string{root}, names...)...) }
	for _, dir := range []string{in("a"), in("closed"), in("folder", "events.jsonl", "x")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(in("a", "events.jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("loop", in("loop")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(in("linked"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("events.jsonl", in("linked", "events.jsonl")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(in("closed"), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(in("closed"), 0o700) })
	c, err := takeCensus(transcriptPlace(root, anyName, named("events.jsonl")), nil)
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{
		in("a", "events.jsonl"):      false, // it was there
		in("b", "events.jsonl"):      true,
		in("closed", "events.jsonl"): false, // its folder cannot be read
		in("linked", "events.jsonl"): false, // a link that leads nowhere that can be told
		in("b", "other.jsonl"):       false, // not in the place
		in("events.jsonl"):           false,
		"/made-up/b/events.jsonl":    false,
	} {
		if got := c.lacked(path); got != want {
			t.Errorf("lacked(%s) = %v, want %v (%+v)", path, got, want, c)
		}
	}
	done := make(chan struct{})
	close(done)
	if _, err := takeCensus(c.places, done); !errors.Is(err, ErrTranscriptReadStopped) {
		t.Errorf("a stopped census: %v", err)
	}
}
