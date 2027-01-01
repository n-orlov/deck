package main

import (
	"testing"

	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
)

// R558: a row that ran already at the submission, in its millisecond too, says
// nothing of the new turn having begun; a status the row takes later does.
func TestSentTurnTakesNoSignFromTheStatusOfTheSubmission(t *testing.T) {
	const at = 1000
	boundary := service.TurnBoundary{At: at, StatusSeq: 4, PaneError: "made up"}
	row := store.Session{Status: "running", StatusSource: "probe", StatusAt: at, StatusSeq: 4}
	turn := &sentTurn{boundary: boundary}
	if outcome := turn.recorded(row, store.TurnSince{}); outcome != "" || turn.begun || turn.workedAt != 0 {
		t.Errorf("the status of the submission: outcome %q begun %v workedAt %d", outcome, turn.begun, turn.workedAt)
	}
	if outcome := turn.sampled(service.PaneSample{Status: "idle", At: at + 1}); outcome != "" {
		t.Errorf("an idle sample after it ended the turn %q", outcome)
	}
	row.StatusSeq = 5
	turn.recorded(row, store.TurnSince{})
	if outcome := turn.sampled(service.PaneSample{Status: "idle", At: at + 1}); !turn.begun || outcome != "idle" {
		t.Errorf("a later status: begun %v, the idle sample after it gave %q", turn.begun, outcome)
	}
}

// R558: an event after the submission gives the turn its outcome unless the row
// took a later status after it. The status of the submission is none, also when
// a clock set back has left it dated after the event.
func TestSentTurnEventAgainstTheStatusOfTheRow(t *testing.T) {
	const at = 1000
	boundary := service.TurnBoundary{At: at, StatusSeq: 4}
	question := store.TurnSince{Outcome: "waiting", At: at}
	for name, c := range map[string]struct {
		row  store.Session
		want string
	}{
		"the status of the submission, dated later": {store.Session{Status: "waiting", StatusAt: at + 1, StatusSeq: 4}, "waiting"},
		"the event's own status":                    {store.Session{Status: "waiting", StatusAt: at, StatusSeq: 5}, "waiting"},
		"a later status: the question was answered": {store.Session{Status: "running", StatusAt: at + 1, StatusSeq: 6}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			if outcome := (&sentTurn{boundary: boundary}).recorded(c.row, question); outcome != c.want {
				t.Errorf("outcome %q, want %q", outcome, c.want)
			}
		})
	}
}
