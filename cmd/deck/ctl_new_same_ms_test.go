package main

import "testing"

// R461, SPEC §3.4 (#139): a pane capture issued before the prompt was recorded
// but dated in the prompt's own millisecond (3000.1 ms against 3000.8 ms)
// cannot be ordered after it, so it is a start-up observation like any capture
// before it. Committed late, after the turn's own scoped pair (working at
// 4200, idle at 5600) and an older hook, it takes the row over as `running`
// with a probe date equal to the prompt's. That row says nothing of the
// delivered turn, so it must not mask the pair: the wait ends idle, as it does
// when the same capture was issued a millisecond earlier.
func TestNewWaitTieBreaksInFavourOfTheTurnsScopedProbePair(t *testing.T) {
	cases := []struct {
		name string
		late lateWrite
		done bool
	}{
		{"a capture in the prompt's millisecond committed late does not mask the pair", lateWrites(lateHook(1000, stopFailureHook), lateProbe("running", 3000)), true},
		{"the same capture a millisecond earlier ends idle", lateWrites(lateHook(1000, stopFailureHook), lateProbe("running", 2999)), true},
		{"a capture in the prompt's millisecond reading idle does not unsettle the pair", lateWrites(lateHook(1000, stopFailureHook), lateProbe("idle", 3000)), true},
		// Control: a capture issued after the prompt's millisecond that reads
		// the agent working again is newer than the pair's working sample but
		// older than the idle one; the pair still settles. One newer than the
		// idle keeps the wait going.
		{"a capture newer than the idle that reads working keeps the wait going", lateWrites(lateHook(1000, stopFailureHook), lateProbe("running", 5700)), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newCaptureRig(t)
			r.prompt(3000)
			if r.settle(4200, codexWorkingPane, nil) {
				t.Fatal("the working sample alone ended the wait")
			}
			if got := r.settle(5600, codexIdlePane, tc.late); got != tc.done {
				row, _ := r.db.GetSession(r.ctx, r.row.ID)
				t.Fatalf("done=%v, want %v (row %s by %s, status_at %d)", got, tc.done, row.Status, row.StatusSource, row.StatusAt-r.ms(0))
			}
		})
	}
}
