package features

import "time"

// r150FailingReconcileWaits is how many rejected reconcile waits the two live
// R150 tests burn in sequence (the base and rename_only_control cases).
const r150FailingReconcileWaits = 2

// r150RejectedWaitLimit is what those tests, and the synthetic-frame ones,
// shorten the shared wait limit to for a wait they expect to fail. The frame
// already shows what must not settle the wait, and the limit spans a whole
// reconcile interval.
const r150RejectedWaitLimit = scenarioReconcileInterval + 250*time.Millisecond

// r150RejectedWait runs a wait the test expects to fail, with the shared limit
// shortened for this one call.
func r150RejectedWait(wait func() error) error {
	limit := defaultWaitDeadline
	defaultWaitDeadline = r150RejectedWaitLimit
	defer func() { defaultWaitDeadline = limit }()
	return wait()
}

// r150LiveOuterDeadline is the outer context budget of a live R150 test, which
// bounds the deck client's life and everything the test does with it: base on a
// plain build, and on a race build 20s and one reconcile interval more for each
// rejected wait. It is a budget for the whole test, not a wait for a state, so
// it does not follow defaultWaitDeadline (SPEC §13.2); the rejected waits fit in
// it because r150RejectedWait shortens them.
func r150LiveOuterDeadline(base time.Duration, raceBuild bool) time.Duration {
	if !raceBuild {
		return base
	}
	return base + r150FailingReconcileWaits*(scenarioReconcileInterval+20*time.Second)
}
