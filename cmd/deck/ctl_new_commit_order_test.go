package main

import (
	"os"
	"testing"

	"github.com/n-orlov/deck/internal/store"
)

// lateWrite is a write another process dated at one moment and committed at a
// later one: it lands after the pass that is about to be judged.
type lateWrite func(r *captureRig)

// lateProbe commits a pane probe whose capture was issued at offset.
func lateProbe(status string, offset int64) lateWrite {
	return func(r *captureRig) {
		r.t.Helper()
		if err := r.db.UpdateSessionStatus(r.ctx, store.StatusUpdateInput{
			SessionID: r.row.ID, Status: status, Reason: "late probe", Source: "probe", At: r.ms(offset),
			StaleAfter: 500, EventKind: "probe." + status,
		}); err != nil {
			r.t.Fatal(err)
		}
	}
}

// lateStop commits a Stop hook dated offset: the row goes idle by the hook.
func lateStop(offset int64) lateWrite {
	return func(r *captureRig) {
		r.t.Helper()
		if err := r.db.UpdateSessionStatus(r.ctx, store.StatusUpdateInput{
			SessionID: r.row.ID, Status: "idle", Reason: "stop", Source: "hook", At: r.ms(offset), EventKind: "stop",
		}); err != nil {
			r.t.Fatal(err)
		}
	}
}

// settle runs one scoped pass at start over pane, then commits late (a write
// dated earlier than the pass but landing after its probe), then judges the
// row as the wait's next evaluation reads it.
func (r *captureRig) settle(start int64, pane string, late lateWrite) bool {
	r.t.Helper()
	r.setClock(start)
	if err := os.WriteFile(r.home+"/screen", []byte(pane), 0o600); err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.waiter.pass(r.ctx, r.row.ID); err != nil {
		r.t.Fatal(err)
	}
	if late != nil {
		late(r)
	}
	row, err := r.db.GetSession(r.ctx, r.row.ID)
	if err != nil {
		r.t.Fatal(err)
	}
	outcome, done, err := r.waiter.turnOutcome(r.ctx, row)
	if err != nil {
		r.t.Fatal(err)
	}
	if done && outcome != "idle" {
		r.t.Fatalf("settle at %d ended %q, want idle", start, outcome)
	}
	return done
}

// R434, SPEC §3.4 and §7: evidence is ordered by the moment it was taken, not by
// the moment it committed. A probe whose capture was issued before the row's
// newest evidence cannot replace it however late it commits, so a late
// start-up probe does not mask the turn's working-to-idle pair; a Stop dated
// before the prompt does not end the turn by committing after it, while a Stop
// dated at or after the prompt does.
func TestNewWaitOrdersEvidenceByItsMomentNotItsCommit(t *testing.T) {
	type step struct {
		start int64
		pane  string
		late  lateWrite
		done  bool
	}
	prompt := func(r *captureRig) { r.prompt(3000) }
	cases := []struct {
		name  string
		setup func(r *captureRig)
		steps []step
	}{
		// The review's two inversions.
		{"a startup running probe committed after the turn's idle does not mask the pair", prompt, []step{
			{4000, codexWorkingPane, nil, false},
			{5200, codexIdlePane, lateProbe("running", 2000), true},
		}},
		{"a Stop dated before the prompt committed after it settles nothing", prompt, []step{
			{3500, codexIdlePane, lateStop(2000), false},
		}},
		// Same rule, cases the review did not list.
		{"a startup idle probe committed after the turn's working sample does not unsettle the pair", prompt, []step{
			{4000, codexWorkingPane, nil, false},
			{5200, codexIdlePane, lateProbe("idle", 2500), true},
		}},
		{"a late probe sampled after the prompt but before the idle does not mask the pair", prompt, []step{
			{4000, codexWorkingPane, nil, false},
			{5200, codexIdlePane, lateProbe("running", 3500), true},
		}},
		{"a Stop dated before the prompt does not settle a turn the pane still shows working", prompt, []step{
			{4000, codexWorkingPane, lateStop(1000), false},
			{4500, codexWorkingPane, nil, false},
		}},
		// Controls.
		{"a probe newer than the idle that shows the agent working again keeps the wait going", prompt, []step{
			{4000, codexWorkingPane, nil, false},
			{5200, codexIdlePane, lateProbe("running", 5300), false},
		}},
		{"a Stop dated after the prompt settles the turn", prompt, []step{
			{3500, codexIdlePane, lateStop(3400), true},
		}},
		{"a Stop dated in the prompt's own millisecond committed after it settles the turn", prompt, []step{
			{3500, codexIdlePane, lateStop(3000), true},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newCaptureRig(t)
			tc.setup(r)
			for i, s := range tc.steps {
				if got := r.settle(s.start, s.pane, s.late); got != s.done {
					t.Fatalf("step %d at %d: done=%v, want %v", i, s.start, got, s.done)
				}
			}
		})
	}
}
