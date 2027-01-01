package main

import (
	"context"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/store"
)

// frozenRig is a turn rig whose clock stands still, so that what is stored
// before the submission and what is stored after it have one millisecond.
func frozenRig(t *testing.T) (*turnRig, int64) {
	t.Helper()
	r := newTurnRig(t, "claude", "idle", sendEmpty)
	moment := time.Now().UTC().Truncate(time.Millisecond).Add(time.Second)
	t.Setenv("DECK_CLOCK", moment.Format(time.RFC3339Nano))
	return r, moment.UnixMilli()
}

// verdict stores status at the millisecond at, without an event when kind is "".
func (r *turnRig) verdict(status, source, kind string, at int64) {
	r.t.Helper()
	if err := r.db.UpdateSessionStatus(context.Background(), store.StatusUpdateInput{
		SessionID: "id-one", Status: status, Reason: "made up", Source: source,
		At: at, EventKind: kind, NoEvent: kind == "",
	}); err != nil {
		r.t.Error(err)
	}
	if row, err := r.db.GetSession(context.Background(), "id-one"); err != nil || row.Status != status {
		r.t.Errorf("stored %q: status=%q err=%v", status, row.Status, err)
	}
}

// R558: a verdict the row holds at the submission is none of the turn's, also
// when it is dated with the submission's own millisecond.
func TestSendWaitTurnIgnoresTheVerdictStoredAtSubmission(t *testing.T) {
	for name, stored := range map[string]struct{ status, source, kind string }{
		"an error of a hook":       {"error", "hook", "stop_failure"},
		"an error with no event":   {"error", "tmux", ""},
		"a question of a hook":     {"waiting", "hook", "permission_request"},
		"a question with no event": {"waiting", "hook", ""},
		"a stop of a hook":         {"stopped", "hook", "session_end"},
	} {
		t.Run(name, func(t *testing.T) {
			r, moment := frozenRig(t)
			r.script()
			ctlSendAfterWait = func() { r.verdict(stored.status, stored.source, stored.kind, moment) }
			r.goesOn(r.send("--timeout", "3s"))
		})
	}
}

// R558: a crash the row still tells of at the submission, in a pane that lives,
// is none of the turn's.
func TestSendWaitTurnIgnoresTheCrashStoredAtSubmission(t *testing.T) {
	r, moment := frozenRig(t)
	r.script()
	ctlSendAfterWait = func() {
		exit := 3
		if err := r.db.UpdateSessionStatus(context.Background(), store.StatusUpdateInput{
			SessionID: "id-one", Status: "error", Reason: "made up", Source: "tmux",
			At: moment, EventKind: "pane.crashed", PaneExitStatus: &exit,
		}); err != nil {
			t.Error(err)
		}
	}
	r.goesOn(r.send("--timeout", "3s"))
}

// R558: a verdict the row takes after the submission ends the wait, with or
// without an event, in the submission's own millisecond too.
func TestSendWaitTurnCountsTheVerdictTakenAfterSubmission(t *testing.T) {
	for name, taken := range map[string]struct {
		before, status, kind string
		code                 int
		cause                string
	}{
		"an error with no event":    {"", "error", "", 7, "errored"},
		"a question with no event":  {"", "waiting", "", 6, "waiting for an answer"},
		"a question after an error": {"error", "waiting", "", 6, "waiting for an answer"},
		"the same error once more":  {"error", "error", "stop_failure", 7, "errored"},
	} {
		t.Run(name, func(t *testing.T) {
			r, moment := frozenRig(t)
			if taken.before != "" {
				r.verdict(taken.before, "hook", "stop_failure", moment)
			}
			ctlSendBeforeRecord = func() { r.verdict(taken.status, "hook", taken.kind, moment) }
			r.ends(r.send("--timeout", "30s"), taken.code, taken.cause)
		})
	}
}

// R558: an earlier error of this very millisecond, stored before the send.
func TestSendWaitTurnIgnoresErrorAlreadyStoredAtSubmission(t *testing.T) {
	rig := newTurnRig(t, "claude", "idle", sendEmpty)
	moment := time.Now().UTC().Truncate(time.Millisecond).Add(time.Second)
	t.Setenv("DECK_CLOCK", moment.Format(time.RFC3339Nano))
	if err := rig.db.UpdateSessionStatus(context.Background(), store.StatusUpdateInput{
		SessionID: "id-one", Status: "error", Reason: "earlier turn", Source: "hook",
		At: moment.UnixMilli(), EventKind: "stop_failure",
	}); err != nil {
		t.Fatal(err)
	}
	if row, err := rig.db.GetSession(context.Background(), "id-one"); err != nil || row.Status != "error" || row.StatusAt != moment.UnixMilli() {
		t.Fatalf("setup did not store the earlier error: status=%q at=%d err=%v", row.Status, row.StatusAt, err)
	}
	code := rig.send("--timeout", "2s")
	rig.pane.awaitTyped("made-up message")
	rig.ends(code, 5, "message was sent")
}

// R558: a clock set back before the submission leaves the row's earlier status
// dated after it. That status is none of the turn's, and it hides no hook that
// comes after the submission, also one that repeats it.
func TestSendWaitTurnAfterTheClockWasSetBack(t *testing.T) {
	for name, c := range map[string]struct {
		before, after, kind string
		code                int
		cause               string
	}{
		"an error and nothing new":       {"error", "", "", 5, "timed out waiting for the turn"},
		"a question and nothing new":     {"waiting", "", "", 5, "timed out waiting for the turn"},
		"running and nothing new":        {"running", "", "", 5, "timed out waiting for the turn"},
		"an error and a new failure":     {"error", "error", "stop_failure", 7, "errored"},
		"a question and a new question":  {"waiting", "waiting", "permission_request", 6, "waiting for an answer"},
		"an idle row and a new stop":     {"idle", "idle", "stop", 0, ""},
		"an error and a new stop":        {"error", "idle", "stop", 0, ""},
		"an idle row and a new failure":  {"idle", "error", "stop_failure", 7, "errored"},
		"an error and a later question":  {"error", "waiting", "", 6, "waiting for an answer"},
		"an idle row and a later prompt": {"idle", "running", "user_prompt_submitted", 5, "timed out waiting for the turn"},
	} {
		t.Run(name, func(t *testing.T) {
			r, moment := frozenRig(t)
			ctlSendAfterWait = func() {
				if c.before == "idle" { // the rig's own idle row is older
					r.verdict("running", "hook", "", moment+1)
				}
				r.verdict(c.before, "hook", "", moment+1)
			}
			if c.after != "" {
				ctlSendBeforeRecord = func() { r.verdict(c.after, "hook", c.kind, moment) }
			}
			timeout := "30s"
			if c.code == 5 { // the time nothing may end the wait in
				timeout = "3s"
			}
			code := r.send("--timeout", timeout)
			r.pane.awaitTyped("made-up message")
			r.ends(code, c.code, c.cause)
		})
	}
}
