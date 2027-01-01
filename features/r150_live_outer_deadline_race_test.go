package features

import (
	"testing"
	"time"
)

// TestR150LiveOuterDeadlineIsFixedWhateverTheSharedWaitLimit pins the live R150
// tests' outer budget, with an injected race indicator: base on a plain build,
// 40.5s more on a race build, and neither follows the shared wait limit. It
// also pins that the rejected waits take a small part of it and give the shared
// limit back.
func TestR150LiveOuterDeadlineIsFixedWhateverTheSharedWaitLimit(t *testing.T) {
	const base = 15 * time.Second
	limit := defaultWaitDeadline
	defer func() { defaultWaitDeadline = limit }()
	for _, shared := range []time.Duration{limit, 2 * time.Minute} {
		defaultWaitDeadline = shared
		if got := r150LiveOuterDeadline(base, false); got != base {
			t.Errorf("plain build, shared limit %s: r150LiveOuterDeadline(%s) = %s, want %s", shared, base, got, base)
		}
		if got, want := r150LiveOuterDeadline(base, true), base+40500*time.Millisecond; got != want {
			t.Errorf("race build, shared limit %s: r150LiveOuterDeadline(%s) = %s, want %s", shared, base, got, want)
		}
	}

	if r150RejectedWaitLimit <= scenarioReconcileInterval {
		t.Errorf("a rejected wait is bounded at %s, not past one reconcile interval %s", r150RejectedWaitLimit, scenarioReconcileInterval)
	}
	if rejected := r150FailingReconcileWaits * r150RejectedWaitLimit; rejected > base/10 {
		t.Errorf("the rejected waits take %s of a %s budget", rejected, base)
	}
	var during time.Duration
	_ = r150RejectedWait(func() error { during = defaultWaitDeadline; return nil })
	if during != r150RejectedWaitLimit {
		t.Errorf("a rejected wait ran under a %s limit, want %s", during, r150RejectedWaitLimit)
	}
	if defaultWaitDeadline != 2*time.Minute {
		t.Errorf("a rejected wait left the shared limit at %s", defaultWaitDeadline)
	}
}
