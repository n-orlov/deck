package service

import (
	"context"
	"testing"
)

// R538: while a session's attempt is still running, a later pass of a running
// deck starts no second one for it. The pass that started it may be over, and
// its context ended: the attempt runs on to its Enter.
func TestPushDueLaterPassStartsNoSecondAttempt(t *testing.T) {
	r := newDueRig(t)
	r.row("idle")
	if err := r.db.SetPushDue(context.Background(), "row-a", r.get().RenameRevision, "new name", ""); err != nil {
		t.Fatal(err)
	}
	r.svc.Typing = &PaneTyping{}
	reading, release := make(chan struct{}), make(chan struct{})
	r.pane.onScreen = func() { close(reading); <-release }

	ctx, cancel := context.WithCancel(context.Background())
	r.svc.retryPush(ctx, r.get())
	cancel()
	<-reading
	r.tick()
	if r.svc.Typing.start(context.Background(), "row-a", func(context.Context) {}) {
		t.Error("a second attempt started for the session while its first was running")
	}
	if !r.svc.Typing.start(context.Background(), "row-b", func(context.Context) {}) {
		t.Error("an attempt for another session was held up")
	}
	close(release)
	r.svc.Typing.Wait()

	r.wantKeys(typePlan, enterPlan)
	r.wantDue("new name", 1)
	if n := r.events(EventHarnessRenameRefused); n != 0 {
		t.Fatalf("refusal events = %d, want none: %q", n, r.get().PushDueReason)
	}
	if !r.svc.Typing.start(context.Background(), "row-a", func(context.Context) {}) {
		t.Error("the session's ended attempt still holds its place")
	}
	r.svc.Typing.Wait()
}
