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
