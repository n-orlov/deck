package features

import "time"

// reconcileIntervalPollDeadline is how long a "within one configured reconcile
// interval ..." step waits for what it names: clientScreenContainsWithinReconcileInterval
// and its negation (assertions_test.go),
// auditHasLaunchRecordCountForSessionWithinReconcileInterval
// (agent_steps_test.go) and clientRowContainsWithinReconcile
// (status_probe_test.go).
//
// The words name the pass that is awaited, not a stopwatch (SPEC §13.2), so the
// limit is the shared defaultWaitDeadline on plain and -race builds alike. That
// a pass is scheduled each configured interval is pinned by
// TestReconcilePassIsScheduledEachConfiguredInterval (internal/tui).
func reconcileIntervalPollDeadline() time.Duration {
	return defaultWaitDeadline
}
