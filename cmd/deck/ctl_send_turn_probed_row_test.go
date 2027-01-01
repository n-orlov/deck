package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
)

// probedRig is a turn rig whose clock stands still two minutes ahead, so that a
// hook's status dated with the real time is stale and its row due a probe.
func probedRig(t *testing.T, screen string) *turnRig {
	t.Helper()
	r := newTurnRig(t, "claude", "idle", screen)
	t.Setenv("DECK_CLOCK", time.Now().UTC().Add(2*time.Minute).Truncate(time.Millisecond).Format(time.RFC3339Nano))
	return r
}

// sampledElsewhere is a step that lets a plain `-ctl wait` sample screen on the
// pane and store the verdict, without an event and in the submission's own
// millisecond, and then draws an idle screen over it: no later sample of the
// send finds it.
func (r *turnRig) sampledElsewhere(screen, verdict string, code int) func() {
	return func() {
		r.t.Helper()
		ctx := context.Background()
		r.verdict("running", "hook", "", time.Now().UnixMilli())
		events, seq, err := r.db.TurnMark(ctx, "id-one")
		if err != nil {
			r.t.Error(err)
		}
		r.redraw(screen)
		var stdout, stderr bytes.Buffer
		if got := run([]string{"deck", "-ctl", "wait", "one", "--timeout", "30s"}, strings.NewReader(""), &stdout, &stderr); got != code {
			r.t.Errorf("the other wait: exit %d stderr %q, want %d", got, stderr.String(), code)
		}
		r.redraw(sendEmpty)
		row, err := r.db.GetSession(ctx, "id-one")
		if err != nil || row.Status != verdict || row.StatusSource != "probe" || row.StatusSeq != seq+1 {
			r.t.Errorf("the other wait stored %q from %q as number %d after %d, err %v", row.Status, row.StatusSource, row.StatusSeq, seq, err)
		}
		if after, _, err := r.db.TurnMark(ctx, "id-one"); err != nil || after != events {
			r.t.Errorf("the other wait recorded an event: %d after %d, err %v", after, events, err)
		}
	}
}

// R558: a verdict that another process sampled after the submission ends the
// wait also when the pane does not show it any more.
func TestSendWaitTurnCountsTheVerdictAnotherProcessSampled(t *testing.T) {
	t.Run("an error", func(t *testing.T) {
		r := probedRig(t, sendEmpty)
		r.script(step{"idle", r.sampledElsewhere(turnErrorScreen, "error", 7)})
		r.ends(r.send("--timeout", "30s"), 7, "errored")
	})
	t.Run("a question", func(t *testing.T) {
		r := probedRig(t, sendEmpty)
		r.script(step{"idle", r.sampledElsewhere(composerGolden(t, "claude", "dialog"), "waiting", 6)})
		r.ends(r.send("--timeout", "30s"), 6, "waiting for an answer")
	})
	t.Run("the error of the submission after a sample without it", func(t *testing.T) {
		r := probedRig(t, turnErrorScreen)
		r.script(step{"error", r.show(sendEmpty)}, step{"idle", r.sampledElsewhere(turnErrorScreen, "error", 7)})
		r.ends(r.send("--timeout", "30s"), 7, "errored")
	})
}

// R558: the error the pane showed at the submission, stored once more by
// another process, is still that one: neither a sample without it nor a later
// sign of the turn makes it the turn's.
func TestSendWaitTurnIgnoresTheOldErrorAnotherProcessSampled(t *testing.T) {
	t.Run("and nothing new", func(t *testing.T) {
		r := probedRig(t, turnErrorScreen)
		r.script(step{"error", r.sampledElsewhere(turnErrorScreen, "error", 7)})
		r.goesOn(r.send("--timeout", "3500ms"))
	})
	t.Run("and then a new reply", func(t *testing.T) {
		r := probedRig(t, turnErrorScreen)
		r.script(step{"error", r.sampledElsewhere(turnErrorScreen, "error", 7)}, step{"idle", func() { r.write(turnReply) }})
		r.ends(r.send("--timeout", "30s"), 0, "")
	})
}

// R558: a probe's error on the row against the samples of the wait, when both
// say the error of the submission.
func TestSentTurnProbedErrorAgainstTheSamples(t *testing.T) {
	const at = 1000
	old := store.Session{Status: "error", StatusReason: "made up", StatusSource: "probe", StatusAt: at + 5, StatusSeq: 5}
	again := old
	again.StatusAt, again.StatusSeq = at+20, 7
	other := old
	other.StatusReason = "another one"
	late := old
	late.StatusAt = at - 1
	for name, c := range map[string]struct {
		first    store.Session
		sampleAt int64
		second   store.Session
		want     [2]string
	}{
		"stored before the sample without it": {old, at + 10, old, [2]string{"", ""}},
		"stored after the sample without it":  {old, at + 2, old, [2]string{"", "error"}},
		"stored again after that sample":      {old, at + 10, again, [2]string{"", "error"}},
		"another error than the old one":      {other, at + 10, other, [2]string{"error", "error"}},
		"sampled before the submission":       {late, at + 10, late, [2]string{"", ""}},
	} {
		t.Run(name, func(t *testing.T) {
			turn := &sentTurn{boundary: service.TurnBoundary{At: at, StatusSeq: 4, PaneError: "made up"}}
			first := turn.recorded(c.first, store.TurnSince{})
			turn.sampled(service.PaneSample{At: c.sampleAt})
			if got := [2]string{first, turn.recorded(c.second, store.TurnSince{})}; got != c.want {
				t.Errorf("before and after the sample: %q, want %q", got, c.want)
			}
		})
	}
}
