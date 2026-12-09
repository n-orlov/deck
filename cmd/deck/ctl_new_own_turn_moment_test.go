package main

import (
	"testing"
	"time"
)

// lateHook commits a hook payload dated offset through deck's hook receiver:
// the write lands after the pass that is about to be judged.
func lateHook(offset int64, payload string) lateWrite {
	return func(r *captureRig) { r.hookAt(offset, payload) }
}

// lateWrites commits each write in order.
func lateWrites(writes ...lateWrite) lateWrite {
	return func(r *captureRig) {
		for _, write := range writes {
			write(r)
		}
	}
}

// R434, R444, SPEC §3.4: once the prompt event exists, `new --wait` orders the
// turn's evidence by the moment each piece was taken, never by the moment its
// write committed. A start-up hook or probe that commits late replaces the row
// (hooks and probes apply in commit order, §7), but it neither unmakes the
// working-to-idle pair this wait's probes saw after the prompt nor outranks the
// turn's own Stop, StopFailure or question; and a pre-prompt Stop or
// StopFailure settles nothing by committing late.
func TestNewWaitJudgesTheTurnByMomentWhateverCommitsLate(t *testing.T) {
	type step struct {
		start int64
		pane  string
		late  lateWrite
		done  bool
	}
	prompt := func(r *captureRig) { r.prompt(3000) }
	promptHookAt := func(r *captureRig) { r.hookAt(3000, promptHook) }
	cases := []struct {
		name  string
		setup func(r *captureRig)
		steps []step
	}{
		// The review's two cases.
		{"a pre-prompt StopFailure committed after the scoped working and idle samples does not mask the pair", prompt, []step{
			{4100, codexWorkingPane, nil, false},
			{5400, codexIdlePane, lateHook(1000, stopFailureHook), true},
		}},
		// The review's second case through hooks: the Stop's hook stays fresh to
		// the late probe, which the store vetoes (TestNewWaitTurnsOwnStopOutranksALatePrePromptProbeRow
		// pins the row the review reached).
		{"a pre-prompt probe committed after a late startup StopFailure does not mask the turn's own Stop", promptHookAt, []step{
			{3500, codexWorkingPane, nil, false},
			{3800, codexWorkingPane, lateWrites(lateHook(4000, stopHook), lateHook(1000, stopFailureHook), lateProbe("running", 2400)), true},
		}},
		// Same rule, cases the review did not list.
		{"a pre-prompt question committed after the pair does not mask it", prompt, []step{
			{4100, codexWorkingPane, nil, false},
			{5400, codexIdlePane, lateHook(1500, permissionHook), true},
		}},
		{"a pre-prompt running probe committed after the pair does not mask it", prompt, []step{
			{4100, codexWorkingPane, nil, false},
			{5400, codexIdlePane, lateProbe("running", 2400), true},
		}},
		{"the pair stays settled on the pass after a late pre-prompt StopFailure", prompt, []step{
			{4100, codexWorkingPane, nil, false},
			{5400, codexIdlePane, lateHook(1000, stopFailureHook), true},
			{5450, codexIdlePane, nil, true},
		}},
		{"a pre-prompt Stop committed after the turn's working sample settles nothing", prompt, []step{
			{4100, codexWorkingPane, nil, false},
			{4300, codexWorkingPane, lateHook(2000, stopHook), false},
		}},
		{"a pre-prompt StopFailure committed after a startup idle settles nothing without a working sample", prompt, []step{
			{3500, codexIdlePane, lateHook(1000, stopFailureHook), false},
		}},
		// Controls: genuine post-prompt evidence still decides.
		{"the turn's own Stop committed after a late pre-prompt probe still ends it", promptHookAt, []step{
			{3500, codexWorkingPane, lateWrites(lateProbe("running", 2400), lateHook(4000, stopHook)), true},
		}},
		// A probe may replace a hook's status once its stale_after has passed (§7).
		{"a probe dated after the turn's Stop that reads the agent working keeps the wait going", promptHookAt, []step{
			{3500, codexWorkingPane, lateWrites(lateHook(3400, stopHook), lateProbe("running", 4000)), false},
		}},
		{"the turn's working sample with no idle after it does not end the wait", prompt, []step{
			{4100, codexWorkingPane, lateHook(1000, stopFailureHook), false},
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

// R434, SPEC §3.4: the turn's own outcome event decides over a row status
// dated no later than it, whatever its kind, and is reported as that event
// reads (turnOutcome, with the late writes committed before the judgement).
func TestNewWaitTurnOutcomeTakesTheTurnsOwnEventOverAnOlderRow(t *testing.T) {
	cases := []struct {
		name  string
		hooks []committed
		probe string // a late pre-prompt probe's verdict, dated 2400 and committed last; "": none
		want  string
	}{
		{"the turn's StopFailure under a late pre-prompt running probe ends it error",
			[]committed{{3000, promptHook}, {4000, stopFailureHook}, {1000, stopHook}}, "running", "error"},
		{"the turn's StopFailure under a late pre-prompt idle probe ends it error",
			[]committed{{3000, promptHook}, {3900, stopFailureHook}}, "idle", "error"},
		{"the turn's question under a late pre-prompt probe ends it waiting",
			[]committed{{3000, promptHook}, {4000, permissionHook}}, "running", "waiting"},
		{"a Stop dated after the prompt whose hook committed before it ends the turn idle",
			[]committed{{4000, stopHook}, {3000, promptHook}}, "", "idle"},
		{"a question dated before the turn's Stop committed after it does not replace it",
			[]committed{{3000, promptHook}, {4000, stopHook}, {3500, permissionHook}}, "", "idle"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newCaptureRig(t)
			for _, h := range tc.hooks {
				r.hookAt(h.at, h.payload)
			}
			if tc.probe != "" {
				lateProbe(tc.probe, 2400)(r)
			}
			row, err := r.db.GetSession(r.ctx, r.row.ID)
			if err != nil {
				t.Fatal(err)
			}
			outcome, done, err := r.waiter.turnOutcome(r.ctx, row)
			if err != nil || !done || outcome != tc.want {
				t.Fatalf("turnOutcome = (%q, %v, %v) on row %s by %s at %d, want %q", outcome, done, err, row.Status, row.StatusSource, row.StatusAt-r.ms(0), tc.want)
			}
		})
	}
}

// The real wait loop, as the review ran it: the scoped working capture at
// 4100 and the idle capture at 5400 are both seen, a StopFailure dated 1000
// commits after them, and the loop still ends idle.
func TestNewWaitLoopEndsIdleWhenAStartupStopFailureCommitsAfterThePair(t *testing.T) {
	r := newCaptureRig(t)
	r.prompt(3000)
	if r.settle(4100, codexWorkingPane, nil) {
		t.Fatal("the working sample ended the wait")
	}
	if !r.settle(5400, codexIdlePane, lateHook(1000, stopFailureHook)) {
		t.Fatal("the pair did not settle the turn")
	}
	r.setClock(5450)
	r.waiter.settings.Reconcile = 20 * time.Millisecond
	r.waiter.deadline = time.Now().Add(400 * time.Millisecond)
	row, outcome, err := r.waiter.untilTurnEnds(r.row)
	if err != nil {
		t.Fatal(err)
	}
	if outcome != "idle" {
		t.Fatalf("outcome %q (row %s by %s at %d), want idle", outcome, row.Status, row.StatusSource, row.StatusAt-r.ms(0))
	}
}

// The review's second case at the row it left: the turn's own Stop event is
// dated 4000, a start-up StopFailure dated 1000 then wrote the row, and a
// start-up running probe dated 2400 replaced that (the StopFailure was no
// longer a fresh hook to it). The row reads running by a probe at 2400, a
// status dated before the Stop, so the Stop still ends the turn; a probe
// dated after the Stop would keep the wait going instead.
func TestNewWaitTurnsOwnStopOutranksALatePrePromptProbeRow(t *testing.T) {
	cases := []struct {
		name    string
		outcome string // the turn's own event kind, dated 4000
		probeAt int64
		want    string // "": the wait goes on
	}{
		{"the review's case: a Stop under a row running by a pre-prompt probe", "stop", 2400, "idle"},
		{"a StopFailure under a row running by a pre-prompt probe", "stop_failure", 2400, "error"},
		{"a probe.waiting under a row running by a pre-prompt probe", "probe.waiting", 2400, "waiting"},
		{"control: a probe dated after the Stop reading the agent working keeps the wait going", "stop", 4600, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newCaptureRig(t)
			r.prompt(3000)
			if err := r.db.RecordSessionEvent(r.ctx, r.row.ID, tc.outcome, "", r.ms(4000)); err != nil {
				t.Fatal(err)
			}
			r.hookAt(1000, stopFailureHook)
			lateProbe("running", tc.probeAt)(r)
			row, err := r.db.GetSession(r.ctx, r.row.ID)
			if err != nil {
				t.Fatal(err)
			}
			if row.Status != "running" || row.StatusSource != "probe" || row.StatusAt != r.ms(tc.probeAt) {
				t.Fatalf("row %s by %s at %d, want running by probe at %d", row.Status, row.StatusSource, row.StatusAt-r.ms(0), tc.probeAt)
			}
			outcome, done, err := r.waiter.turnOutcome(r.ctx, row)
			if err != nil || done != (tc.want != "") || outcome != tc.want {
				t.Fatalf("turnOutcome = (%q, %v, %v), want %q", outcome, done, err, tc.want)
			}
		})
	}
}

// SPEC §3.4: `new --wait` reports the row beside the outcome it ended with. The
// outcome is judged after the pass read the row, so a Stop that commits
// between the two ends the wait idle while the pass's row still reads the turn
// running; the row reported is the one read once the outcome is final.
func TestNewWaitReportsTheRowAfterTheEventThatEndedTheTurn(t *testing.T) {
	cases := []struct {
		name       string
		late       lateWrite
		wantStatus string
	}{
		{"a Stop committed after the pass ends the turn idle and reports the row idle", lateHook(4000, stopHook), "idle"},
		{"a StopFailure committed after the pass reports the row error", lateHook(4000, stopFailureHook), "error"},
		{"a question committed after the pass reports the row waiting", lateHook(4000, permissionHook), "waiting"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newCaptureRig(t)
			r.hookAt(3000, promptHook)
			passRow, done := r.pass(3500, 0, codexWorkingPane)
			if done || passRow.Status != "running" {
				t.Fatalf("pass = %q done=%v, want the turn running", passRow.Status, done)
			}
			tc.late(r)
			outcome, done, err := r.waiter.turnOutcome(r.ctx, passRow)
			if err != nil || !done {
				t.Fatalf("turnOutcome = (%q, %v, %v), want the turn ended by the late event", outcome, done, err)
			}
			row, gotOutcome, err := r.waiter.rowAtOutcome(r.ctx, passRow, outcome)
			if err != nil || gotOutcome != outcome || row.Status != tc.wantStatus {
				t.Fatalf("rowAtOutcome = (%q, %q, %v), want row %q with outcome %q", row.Status, gotOutcome, err, tc.wantStatus, outcome)
			}
		})
	}
}
