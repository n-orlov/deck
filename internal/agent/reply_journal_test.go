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
			got, err := RepliedSince(j, TranscriptInput{}, mark)
			if err != nil || got != tc.want {
				t.Errorf("RepliedSince = %v, %v (mark %d), want %v", got, err, mark.End, tc.want)
			}
		})
	}
}

// R558: a transcript that did not exist at the mark holds only new records,
// and so does another file than the marked one.
func TestRepliedSinceOfATranscriptThatCameLater(t *testing.T) {
	const reply = `{"type":"assistant","message":{"role":"assistant","content":"Done."}}` + "\n"
	path := filepath.Join(t.TempDir(), "t.jsonl")
	mark, err := MarkReplies(fileJournal{}, TranscriptInput{})
	if err != nil || mark != (ReplyMark{}) {
		t.Fatalf("mark %+v %v", mark, err)
	}
	if err := os.WriteFile(path, []byte(reply), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, m := range []ReplyMark{mark, {Path: path + ".old", End: 1 << 20}} {
		if got, err := RepliedSince(fileJournal{path: path}, TranscriptInput{}, m); !got || err != nil {
			t.Errorf("mark %+v: RepliedSince = %v, %v", m, got, err)
		}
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
