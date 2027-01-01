package features

import (
	"testing"
	"time"
)

// TestR150LiveOuterDeadlineLeavesRoomForTheSharedWaitLimit pins the live R150
// tests' outer budget: base, their two shortened rejected waits and one whole
// shared limit, which it follows. It also pins that a rejected wait gives the
// shared limit back.
func TestR150LiveOuterDeadlineLeavesRoomForTheSharedWaitLimit(t *testing.T) {
	const base = 15 * time.Second
	rejected := r150FailingReconcileWaits * r150RejectedWaitLimit
	if got, want := r150LiveOuterDeadline(base), base+rejected+defaultWaitDeadline; got != want {
		t.Fatalf("r150LiveOuterDeadline(%s) = %s, want %s", base, got, want)
	}
	if r150RejectedWaitLimit <= scenarioReconcileInterval {
		t.Fatalf("rejected waits are bounded at %s, not past one reconcile interval %s", r150RejectedWaitLimit, scenarioReconcileInterval)
	}

	limit := defaultWaitDeadline
	defaultWaitDeadline = 2 * time.Minute
	defer func() { defaultWaitDeadline = limit }()
	if got, want := r150LiveOuterDeadline(base), base+rejected+2*time.Minute; got != want {
		t.Fatalf("r150LiveOuterDeadline(%s) = %s with a 2m shared limit, want %s", base, got, want)
	}
	var during time.Duration
	_ = r150RejectedWait(func() error { during = defaultWaitDeadline; return nil })
	if during != r150RejectedWaitLimit {
		t.Fatalf("a rejected wait ran under a %s limit, want %s", during, r150RejectedWaitLimit)
	}
	if defaultWaitDeadline != 2*time.Minute {
		t.Fatalf("a rejected wait left the shared limit at %s", defaultWaitDeadline)
	}
}
