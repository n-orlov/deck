package features

import (
	"testing"
	"time"
)

// TestReconcileIntervalPollDeadlineIsTheSharedWaitLimit pins that the "within
// one configured reconcile interval ..." steps give up only at the shared
// limit, whatever the build: it is defaultWaitDeadline, and it follows that
// limit when a test shortens it.
func TestReconcileIntervalPollDeadlineIsTheSharedWaitLimit(t *testing.T) {
	if got := reconcileIntervalPollDeadline(); got != defaultWaitDeadline {
		t.Fatalf("reconcileIntervalPollDeadline() = %s, want the shared limit %s", got, defaultWaitDeadline)
	}
	limit := defaultWaitDeadline
	defaultWaitDeadline = 500 * time.Millisecond
	defer func() { defaultWaitDeadline = limit }()
	if got := reconcileIntervalPollDeadline(); got != 500*time.Millisecond {
		t.Fatalf("reconcileIntervalPollDeadline() = %s with the shared limit shortened to 500ms", got)
	}
}
