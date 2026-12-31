package service

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

const testApplyPoll = 250 * time.Millisecond

// pollingPause makes the poll wait of ApplyLaunchNameWhenReady observable and
// finite without a clock: the first `limit` polls return at once (running
// onPoll), the next one reports the wait as over. Every other pause (the
// adapter's text/Enter gap) is recorded as the pane's own.
func pollingPause(pane *codexPane, limit int, onPoll func(n int)) func(context.Context, time.Duration) error {
	polls := 0
	return func(ctx context.Context, d time.Duration) error {
		if d != testApplyPoll {
			return pane.pause(ctx, d)
		}
		polls++
		if polls > limit {
			return context.DeadlineExceeded
		}
		if onPoll != nil {
			onPoll(polls)
		}
		return nil
	}
}

// R257: a name given to a detached `deck new` waits through a modal on the
// service's own readiness gate, then goes out as the paced text and Enter.
func TestCodexApplyLaunchNameWaitsThroughModalThenSendsPaced(t *testing.T) {
	svc, db, pane := newCodexRig(t, "Do you trust the contents of this directory?\n 1. Yes, continue\n 2. No, quit\n")
	codexRow(t, db, "w1", "starting", "user")
	svc.Pause = pollingPause(pane, 10, func(n int) {
		if n == 3 {
			pane.screen = codexFixture(t, "starting")
		}
	})
	if err := svc.ApplyLaunchNameWhenReady(context.Background(), "w1", time.Minute, testApplyPoll); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(pane.log, codexWant("w1")) {
		t.Fatalf("log = %v, want nothing typed into the modal, then %v", pane.log, codexWant("w1"))
	}
	if got := eventReasons(t, db, "w1", EventHarnessNameSent); !reflect.DeepEqual(got, []string{"fix login w1"}) {
		t.Errorf("marker = %v", got)
	}
}

// R538 line 1: waiting for a prompt that never becomes ready sends nothing and
// is no failure. The caller hears the refusal, the name stays due with it and
// no send counted, and once the prompt is ready a running deck sends it. Only
// the third unconfirmed send records harness_rename_failed, once.
func TestCodexApplyLaunchNameKeepsANameWhosePromptNeverBecomesReady(t *testing.T) {
	r := newCodexDue(t, "starting")
	r.pane.screen = "✨ Update available! 0.154.0 -> 0.156.1\n 1. Update now\n 3. Skip until next version\n"
	svc := r.svc
	svc.Pause = pollingPause(r.pane, 3, nil)
	err := svc.ApplyLaunchNameWhenReady(context.Background(), "row-a", time.Minute, testApplyPoll)
	if err == nil || !strings.Contains(err.Error(), "dialog") {
		t.Fatalf("err = %v, want the dialog refusal", err)
	}
	r.wantDue("fix login row-a", 0)
	if len(r.pane.log) != 0 || r.events(EventHarnessRenameFailed) != 0 || r.events(EventHarnessRenameRefused) != 0 {
		t.Fatalf("keys %v, failed %d, refused %d", r.pane.log, r.events(EventHarnessRenameFailed), r.events(EventHarnessRenameRefused))
	}
	if got := r.get(); !strings.Contains(got.PushDueReason, "dialog") || got.Name != "fix login row-a" || got.NameSource != "user" {
		t.Errorf("reason %q, row = %q/%q", got.PushDueReason, got.Name, got.NameSource)
	}

	r.pane.screen = codexFixture(t, "starting")
	r.tick()
	r.exec(`UPDATE sessions SET status = 'idle'`)
	for send := 1; send <= 3; send++ {
		r.wantDue("fix login row-a", send)
		if n := r.events(EventHarnessRenameFailed); n != 0 {
			t.Fatalf("failed events before send %d ended = %d", send, n)
		}
		r.expire()
		r.tick()
	}
	if r.enters() != 3 || r.events(EventHarnessRenameFailed) != 1 {
		t.Fatalf("keys = %v, failed events %d", r.pane.log, r.events(EventHarnessRenameFailed))
	}
}

// Keystrokes that cannot be sent are tried again until the wait ends, then
// reported to the caller; nothing reached the pane, so no send is counted, no
// failure is recorded, and the row keeps deck's name, still due.
func TestCodexApplyLaunchNameKeepsANameThatCouldNotBeSent(t *testing.T) {
	r := newCodexDue(t, "starting")
	r.pane.screen, r.pane.err = codexFixture(t, "starting"), errors.New("tmux gone")
	svc := r.svc
	svc.Pause = pollingPause(r.pane, 3, nil)
	err := svc.ApplyLaunchNameWhenReady(context.Background(), "row-a", time.Minute, testApplyPoll)
	if err == nil || !strings.Contains(err.Error(), "tmux gone") {
		t.Fatalf("err = %v", err)
	}
	r.wantDue("fix login row-a", 0)
	if n := r.events(EventHarnessRenameFailed); n != 0 || r.get().Name != "fix login row-a" {
		t.Errorf("failed events = %d, name %q", n, r.get().Name)
	}
}

// With adoption off nothing is kept, so a launch name whose prompt never
// becomes ready is a failure: one event that names the refusal.
func TestCodexApplyLaunchNameReportsAnUnreadyPromptWithAdoptionOff(t *testing.T) {
	r := newCodexDue(t, "starting")
	r.pane.screen = codexFixture(t, "waiting")
	svc := r.svc
	svc.AdoptNames = func() bool { return false }
	svc.Pause = pollingPause(r.pane, 3, nil)
	if err := svc.ApplyLaunchNameWhenReady(context.Background(), "row-a", time.Minute, testApplyPoll); err == nil {
		t.Fatal("an unready prompt must be an error")
	}
	r.wantDue("", 0)
	if got := eventReasons(t, r.db, "row-a", EventHarnessRenameFailed); len(got) != 1 || !strings.HasPrefix(got[0], "launch name not sent: ") {
		t.Errorf("failed events = %v", got)
	}
}

// An applier that never ran leaves the name due with why, over neither a push
// that is due already nor a row that has no name to type.
func TestCodexLaunchNameFailureKeepsTheName(t *testing.T) {
	r := newCodexDue(t, "starting")
	codexRow(t, r.db, "derived", "starting", "derived")
	for _, reason := range []string{"no fork", "a later one"} {
		if err := r.svc.RecordLaunchNameFailure(context.Background(), "row-a", reason); err != nil {
			t.Fatal(err)
		}
	}
	r.wantDue("fix login row-a", 0)
	if got := r.get().PushDueReason; got != "no fork" || r.events(EventHarnessRenameFailed) != 0 {
		t.Errorf("reason %q, failed events %d", got, r.events(EventHarnessRenameFailed))
	}
	if err := r.svc.RecordLaunchNameFailure(context.Background(), "derived", "no fork"); err != nil {
		t.Fatal(err)
	}
	if got := mustGet(t, r.db, "derived"); got.PushDueName != "" || len(eventReasons(t, r.db, "derived", EventHarnessRenameFailed)) != 0 {
		t.Errorf("derived row: due %q", got.PushDueName)
	}
	if err := r.svc.RecordLaunchNameFailure(context.Background(), "missing", "no fork"); err == nil {
		t.Error("a missing row must be an error")
	}
}

// A row the launch path does not own (derived name, past starting, gone) is
// finished at once with nothing typed.
func TestCodexApplyLaunchNameLeavesRowsItDoesNotOwn(t *testing.T) {
	svc, db, pane := newCodexRig(t, codexFixture(t, "starting"))
	codexRow(t, db, "w4", "starting", "derived")
	codexRow(t, db, "w5", "running", "user")
	for _, id := range []string{"w4", "w5"} {
		if err := svc.ApplyLaunchNameWhenReady(context.Background(), id, time.Minute, testApplyPoll); err != nil {
			t.Errorf("%s: %v", id, err)
		}
	}
	if len(pane.log) != 0 {
		t.Errorf("typed into rows it does not own: %v", pane.log)
	}
	if err := svc.ApplyLaunchNameWhenReady(context.Background(), "missing", time.Minute, testApplyPoll); err == nil {
		t.Error("a missing row must be an error")
	}
}

// A running TUI's tick and a detached applier looking at the same row at the
// same moment type the name once between them.
func TestCodexApplyLaunchNameRacingTicksTypeOnce(t *testing.T) {
	svc, db, pane := newCodexRig(t, codexFixture(t, "starting"))
	session := codexRow(t, db, "w6", "starting", "user")
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() { defer wg.Done(); svc.applyLaunchName(context.Background(), session) }()
		go func() {
			defer wg.Done()
			_ = svc.ApplyLaunchNameWhenReady(context.Background(), "w6", time.Minute, testApplyPoll)
		}()
	}
	wg.Wait()
	sends := 0
	for _, entry := range pane.log {
		if strings.Contains(entry, "/rename") {
			sends++
		}
	}
	if sends != 1 {
		t.Fatalf("name typed %d times: %v", sends, pane.log)
	}
}
