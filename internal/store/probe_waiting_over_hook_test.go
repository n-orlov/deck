package store

import (
	"testing"
)

// R498 / SPEC §7: a waiting sample of an agent no hook says is waiting
// (StatusUpdateInput.WaitingOverHook) replaces a hook's running however fresh,
// and no hook as new as the sample.

const (
	captureAt = hookRepeat + 1_000 // after the seeded and repeated hooks
	laterAt   = captureAt + 1
)

// waitingSample writes a waiting probe verdict whose capture was issued at
// captureAt.
func waitingSample(t *testing.T, db *Store, over bool) Session {
	t.Helper()
	writeAs(t, db, StatusUpdateInput{SessionID: "row", Status: "waiting", Reason: "dialog", Source: "probe",
		At: captureAt, StaleAfter: hookStale, EventKind: "probe.waiting", WaitingOverHook: over})
	return rowOf(t, db)
}

func TestWaitingSampleBeatsAnOlderFreshRunningHook(t *testing.T) {
	db := repeatHook(t, "running", "prompt")
	if row := waitingSample(t, db, true); row.Status != "waiting" || row.StatusSource != "probe" || row.StatusAt != captureAt {
		t.Fatalf("row = %q/%q at %d, want waiting/probe at %d", row.Status, row.StatusSource, row.StatusAt, captureAt)
	}
}

func TestWaitingSampleWithoutTheFlagLosesToAFreshRunningHook(t *testing.T) {
	db := repeatHook(t, "running", "prompt")
	if row := waitingSample(t, db, false); row.Status != "running" || row.StatusSource != "hook" {
		t.Fatalf("row = %q/%q, want running/hook", row.Status, row.StatusSource)
	}
}

// The flag is for the waiting verdict only.
func TestIdleAndRunningSamplesStillLoseToAFreshRunningHook(t *testing.T) {
	for _, status := range []string{"idle", "running"} {
		db := repeatHook(t, "running", "prompt")
		writeAs(t, db, StatusUpdateInput{SessionID: "row", Status: status, Reason: "sampled", Source: "probe",
			At: captureAt, StaleAfter: hookStale, EventKind: "probe." + status, WaitingOverHook: true})
		if row := rowOf(t, db); row.Status != "running" || row.StatusSource != "hook" || row.StatusReason != "prompt" {
			t.Errorf("a %s sample changed the row: %q/%q %q", status, row.Status, row.StatusSource, row.StatusReason)
		}
	}
}

// Only a fresh running hook gives way: a fresh idle or error one does not.
func TestWaitingSampleLosesToAFreshHookThatIsNotRunning(t *testing.T) {
	for _, status := range []string{"idle", "error"} {
		db := repeatHook(t, status, "ended")
		if row := waitingSample(t, db, true); row.Status != status || row.StatusSource != "hook" {
			t.Errorf("row = %q/%q, want %s/hook", row.Status, row.StatusSource, status)
		}
	}
}

// The capture was issued first; a hook then landed, and the sample commits
// last. A running repeat moves hook_at only, and a Stop moves the status.
func TestAHookNewerThanTheCaptureBeatsTheWaitingSample(t *testing.T) {
	for name, tc := range map[string]struct {
		status string
		at     int64
	}{
		"running repeat":                  {"running", laterAt},
		"running repeat in the same ms":   {"running", captureAt},
		"stop":                            {"idle", laterAt},
		"stop in the same millisecond":    {"idle", captureAt},
		"stop a full stale window later":  {"idle", captureAt + 2*hookStale},
		"repeat a full stale window away": {"running", captureAt + 2*hookStale},
	} {
		t.Run(name, func(t *testing.T) {
			db := repeatHook(t, "running", "prompt")
			writeAs(t, db, StatusUpdateInput{SessionID: "row", Status: tc.status, Reason: "newer", Source: "hook", At: tc.at, EventKind: "hook"})
			if row := waitingSample(t, db, true); row.Status != tc.status || row.StatusSource != "hook" || row.HookAt != tc.at {
				t.Fatalf("row = %q/%q hook_at %d, want %s/hook at %d", row.Status, row.StatusSource, row.HookAt, tc.status, tc.at)
			}
		})
	}
}

// A refused hook that reports the status the row holds (agy's PostToolUse on a
// running row) is still newer evidence than an earlier capture, whatever the
// row's source.
func TestAdvancesHookClockMovesHookAtAlone(t *testing.T) {
	for _, source := range []string{"hook", "probe"} {
		t.Run(source, func(t *testing.T) {
			db := openRepeatStore(t)
			seedRepeatRow(t, db, "running", source, "before", true)
			before := rowOf(t, db)
			writeAs(t, db, StatusUpdateInput{SessionID: "row", Status: "running", Reason: "run_command", Source: "hook",
				At: laterAt, EventKind: "post_tool_use", AllowedCurrentStatuses: []string{"waiting"}, AdvancesHookClock: true})
			after := rowOf(t, db)
			if after.HookAt != laterAt || after.StatusAt != before.StatusAt || after.StatusReason != "before" || after.StatusSource != source {
				t.Fatalf("row = hook_at %d status_at %d %q/%q, want only hook_at %d to move", after.HookAt, after.StatusAt, after.StatusReason, after.StatusSource, laterAt)
			}
			if row := waitingSample(t, db, true); row.Status != "running" {
				t.Fatalf("a capture from before the hook won: %q", row.Status)
			}
		})
	}
}

func TestAdvancesHookClockLeavesAnotherStatusAlone(t *testing.T) {
	db := repeatHook(t, "idle", "ended")
	writeAs(t, db, StatusUpdateInput{SessionID: "row", Status: "running", Reason: "run_command", Source: "hook",
		At: laterAt, EventKind: "post_tool_use", AllowedCurrentStatuses: []string{"waiting"}, AdvancesHookClock: true})
	if row := rowOf(t, db); row.Status != "idle" || row.HookAt != hookRepeat {
		t.Fatalf("row = %q hook_at %d, want idle and %d", row.Status, row.HookAt, hookRepeat)
	}
}
