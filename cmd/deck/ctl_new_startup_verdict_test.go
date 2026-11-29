package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/hookrecv"
)

// hookAt delivers one hook payload through deck's hook receiver, dated offset:
// the receiver writes the row's status and records the event, exactly as a
// `deck _hook` process does when its write commits.
func (r *captureRig) hookAt(offset int64, payload string) {
	r.t.Helper()
	if _, err := hookrecv.Receive(r.ctx, r.db, []byte(payload), r.row.ID, "", r.ms(offset)); err != nil {
		r.t.Fatalf("hook %s at %d: %v", payload, offset, err)
	}
}

// committed is one hook in the order its write commits, dated at its own moment.
type committed struct {
	at      int64
	payload string
}

var (
	promptHook      = `{"hook_event_name":"UserPromptSubmit","prompt":"hello"}`
	stopHook        = `{"hook_event_name":"Stop","last_assistant_message":"done"}`
	stopFailureHook = `{"hook_event_name":"StopFailure","error_type":"rate_limit"}`
	permissionHook  = `{"hook_event_name":"Notification","notification_type":"permission_prompt","message":"allow?"}`
	permissionReq   = `{"hook_event_name":"PermissionRequest","tool_name":"Bash"}`
)

// R434, R444, SPEC §3.4: `new --wait` ends on the delivered message's own
// turn. A Stop, StopFailure or question whose hook is dated before the
// session's prompt hook belongs to no turn of that message, however late its
// write commits: the hook still writes the row (hooks apply in commit order,
// §7), but the status it leaves (error, waiting, idle) does not end the wait,
// which goes on until the turn's own outcome arrives. A hook dated at or after
// the prompt (its own millisecond included) ends the wait as it reads.
func TestNewWaitHoldsAStatusDatedBeforeThePrompt(t *testing.T) {
	cases := []struct {
		name  string
		hooks []committed
		want  string // the wait's outcome; timeout: it was still going
	}{
		// The review's inversion: the StopFailure's hook writes an error row.
		{"a StopFailure dated before the prompt committed after it does not end the wait",
			[]committed{{3000, promptHook}, {1700, stopFailureHook}}, "timeout"},
		{"a pre-prompt Stop's hook write committed after the prompt does not end the wait",
			[]committed{{3000, promptHook}, {2000, stopHook}}, "timeout"},
		// Same rule, cases the review did not list.
		{"a permission Notification dated before the prompt committed after it does not end the wait waiting",
			[]committed{{3000, promptHook}, {1700, permissionHook}}, "timeout"},
		{"a PermissionRequest dated before the prompt committed after it does not end the wait waiting",
			[]committed{{3000, promptHook}, {2999, permissionReq}}, "timeout"},
		{"the turn's own Stop after a late pre-prompt StopFailure ends it idle",
			[]committed{{3000, promptHook}, {1700, stopFailureHook}, {5000, stopHook}}, "idle"},
		{"a late pre-prompt StopFailure committed after the turn's own Stop leaves it ended idle",
			[]committed{{3000, promptHook}, {5000, stopHook}, {1700, stopFailureHook}}, "idle"},
		{"the turn's own StopFailure repeating a late pre-prompt error ends it error",
			[]committed{{3000, promptHook}, {1700, stopFailureHook}, {5000, stopFailureHook}}, "error"},
		{"the turn's own question after a late pre-prompt StopFailure ends it waiting",
			[]committed{{3000, promptHook}, {1700, stopFailureHook}, {4000, permissionHook}}, "waiting"},
		// Controls: genuine post-prompt outcomes end the wait at once.
		{"a StopFailure dated after the prompt ends the wait error",
			[]committed{{3000, promptHook}, {3400, stopFailureHook}}, "error"},
		{"a StopFailure in the prompt's own millisecond committed after it ends the wait error",
			[]committed{{3000, promptHook}, {3000, stopFailureHook}}, "error"},
		{"a Stop dated after the prompt ends the wait idle",
			[]committed{{3000, promptHook}, {3400, stopHook}}, "idle"},
		{"a permission Notification dated after the prompt ends the wait waiting",
			[]committed{{3000, promptHook}, {3500, permissionHook}}, "waiting"},
		{"a StopFailure in commit order before the prompt is followed by the turn's own Stop",
			[]committed{{1700, stopFailureHook}, {3000, promptHook}, {5000, stopHook}}, "idle"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newCaptureRig(t)
			r.writePane(codexIdlePane)
			last := int64(0)
			for _, h := range tc.hooks {
				r.hookAt(h.at, h.payload)
				last = max(last, h.at)
			}
			// The wait runs just after the newest hook, inside its stale_after,
			// so the pane probe of the idle fixture pane does not replace it.
			r.setClock(last + 50)
			r.waiter.settings.Reconcile = 20 * time.Millisecond
			r.waiter.deadline = time.Now().Add(400 * time.Millisecond)
			row, outcome, err := r.waiter.untilTurnEnds(r.row)
			if err != nil {
				t.Fatal(err)
			}
			if outcome != tc.want {
				t.Fatalf("outcome %q (row %s by %s at %d), want %q", outcome, row.Status, row.StatusSource, row.StatusAt-r.ms(0), tc.want)
			}
		})
	}
}

// The hook write itself is what the review saw: the late pre-prompt
// StopFailure does write the error row (the store applies hooks in commit
// order), and it is the wait, not the row, that refuses to take it as the
// turn's outcome.
func TestLatePrePromptStopFailureWritesTheRowButNotTheOutcome(t *testing.T) {
	r := newCaptureRig(t)
	r.hookAt(3000, promptHook)
	r.hookAt(1700, stopFailureHook)
	row, err := r.db.GetSession(r.ctx, r.row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != "error" || row.StatusSource != "hook" || row.StatusAt != r.ms(1700) {
		t.Fatalf("row %s by %s at %d, want error by hook at 1700", row.Status, row.StatusSource, row.StatusAt-r.ms(0))
	}
	outcome, done, err := r.waiter.startupVerdict(r.ctx, row, "error")
	if err != nil || done || outcome != "" {
		t.Fatalf("startupVerdict = (%q, %v, %v), want the wait to go on", outcome, done, err)
	}
}

// writePane puts text on the fake pane.
func (r *captureRig) writePane(text string) {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(r.home, "screen"), []byte(text), 0o600); err != nil {
		r.t.Fatal(err)
	}
}
