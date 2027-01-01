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

// r150LiveOuterDeadline is the outer context budget of a live R150 test: base
// for starting deck and creating sessions, the rejected waits, and one whole
// shared limit for the wait that must pass, so the outer context never ends a
// wait before its own limit does. It is the same on every build.
func r150LiveOuterDeadline(base time.Duration) time.Duration {
	return base + r150FailingReconcileWaits*r150RejectedWaitLimit + defaultWaitDeadline
}
