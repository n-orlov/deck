package service

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/n-orlov/deck/internal/agent"
)

// replacingClaude is Claude that lets a test act at its next Capabilities call.
type replacingClaude struct {
	agent.Claude
	next func()
}

func (c *replacingClaude) Capabilities() agent.Caps {
	if act := c.next; act != nil {
		c.next = nil
		act()
	}
	return c.Claude.Capabilities()
}

// dueRename is a row whose rename to name waits, now idle.
func dueRename(t *testing.T, name string) dueRig {
	t.Helper()
	r := newDueRig(t)
	r.row("waiting")
	r.rename(name)
	r.status("idle")
	return r
}

func (r dueRig) retry(adapter agent.Adapter) {
	r.t.Helper()
	r.svc.attemptPush(context.Background(), "row-a", pushAttempt{adapter: adapter, retry: true})
}

func (r dueRig) wantSent(want ...string) {
	r.t.Helper()
	got := r.get().SentNames
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		r.t.Fatalf("sent names = %q, want %q", got, want)
	}
}

func (r dueRig) takeOver() {
	r.t.Helper()
	r.exec(`UPDATE sessions SET push_claim_owner = 'other', pane_lock_owner = 'other'`)
}

func (r dueRig) changeConversation() {
	r.t.Helper()
	if err := r.db.SetConversationID(context.Background(), "row-a", "another-conversation", "hook", r.svc.Clock.Now().UnixMilli()); err != nil {
		r.t.Fatal(err)
	}
}

// R538 line 7: a rename replaced after the attempt's gates, before its send is
// recorded, leaves no key and no sent name of the old one.
func TestPushDueStaleClaimRecordsNoUnsentName(t *testing.T) {
	r := dueRename(t, "old attempt")
	adapter := &replacingClaude{}
	r.pane.onScreen = func() { adapter.next = func() { r.rename("successor") } }
	r.retry(adapter)
	r.wantKeys()
	r.wantDue("successor", 0)
	r.wantSent()
}

// The same after the last separate read of the row, for the startup naming: it
// is not marked as typed either.
func TestPushDueStaleLaunchClaimRecordsNothing(t *testing.T) {
	r := dueRename(t, "old attempt")
	r.status("starting")
	armed := false
	r.svc.AdoptNames = func() bool {
		if armed {
			armed = false
			r.rename("successor")
		}
		return true
	}
	// The adoption setting is the last thing read before the send is recorded.
	r.pane.onScreen = func() { armed = true }
	r.svc.attemptPush(context.Background(), "row-a", pushAttempt{adapter: agent.Claude{}, launch: "old attempt"})
	r.wantKeys()
	r.wantDue("successor", 0)
	r.wantSent()
	if n := r.events(EventHarnessNameSent); n != 0 {
		t.Fatalf("harness_name_sent events = %d, want 0", n)
	}
}

// A conversation changed under the attempt takes neither a send nor a sent name.
func TestPushDueRecordsNoSendForAChangedConversation(t *testing.T) {
	r := dueRename(t, "new name")
	adapter := &replacingClaude{}
	r.pane.onScreen = func() { adapter.next = r.changeConversation }
	r.retry(adapter)
	r.wantKeys()
	r.wantDue("new name", 0)
	r.wantSent()
	if got := r.get().PendingHarnessName; got != "" {
		t.Fatalf("pending = %q", got)
	}
}

// A claim another attempt has taken over sends no further key.
func TestPushDueTakenOverClaimSendsNoFurtherKeys(t *testing.T) {
	t.Run("before the first key", func(t *testing.T) {
		r := dueRename(t, "new name")
		r.pane.onScreen = r.takeOver
		r.retry(agent.Claude{})
		r.wantKeys()
		r.wantDue("new name", 0)
		r.wantSent()
	})
	t.Run("before Enter", func(t *testing.T) {
		r := dueRename(t, "new name")
		r.pane.onTyped = r.takeOver
		r.retry(agent.Claude{})
		r.wantKeys(typePlan)
	})
}

// A claim another attempt has taken over records no outcome on the row.
func TestPushDueTakenOverClaimRecordsNoOutcome(t *testing.T) {
	t.Run("a refusal", func(t *testing.T) {
		r := dueRename(t, "new name")
		// The waiting rename's own refusal is cleared, to see the next one.
		r.exec(`DELETE FROM events`)
		r.exec(`UPDATE sessions SET push_refused_recorded = 0`)
		reason := r.get().PushDueReason
		r.pane.onScreen = func() { r.takeOver(); r.pane.override = permissionScreen }
		r.retry(agent.Claude{})
		if got := r.get().PushDueReason; got != reason || r.events(EventHarnessRenameRefused) != 0 {
			t.Fatalf("reason %q (was %q), refusals %d", got, reason, r.events(EventHarnessRenameRefused))
		}
	})
	t.Run("an unconfirmed send", func(t *testing.T) {
		r := dueRename(t, "new name")
		reason := r.get().PushDueReason
		r.pane.onTyped = func() { r.takeOver(); r.pane.override = permissionScreen }
		r.retry(agent.Claude{})
		r.wantKeys(typePlan)
		if got := r.get(); got.PendingHarnessName != "new name" || got.PushDueReason != reason {
			t.Fatalf("pending %q, reason %q (was %q)", got.PendingHarnessName, got.PushDueReason, reason)
		}
	})
}

// A send of which no key reached the pane takes its sent name back.
func TestPushDueTakesBackTheSentNameOfAnUnreachedPane(t *testing.T) {
	unreached := func(t *testing.T, during func(dueRig)) dueRig {
		t.Helper()
		r := dueRename(t, "new name")
		r.pane.err = errors.New("no pane")
		r.pane.onTyped = func() {
			r.wantSent("new name")
			during(r)
		}
		r.retry(agent.Claude{})
		return r
	}
	t.Run("alone", func(t *testing.T) {
		r := unreached(t, func(dueRig) {})
		r.wantDue("new name", 0)
		r.wantSent()
	})
	t.Run("the rename replaced meanwhile", func(t *testing.T) {
		r := unreached(t, func(r dueRig) {
			r.pane.err, r.pane.typed = nil, ""
			r.rename("successor")
			r.pane.err = errors.New("no pane")
			r.exec(`UPDATE sessions SET push_sends = 2, pending_harness_name = 'successor'`)
		})
		r.wantDue("successor", 2)
		r.wantSent()
		if got := r.get().PendingHarnessName; got != "successor" {
			t.Fatalf("pending = %q, want the successor's", got)
		}
	})
	t.Run("the conversation changed meanwhile", func(t *testing.T) {
		r := unreached(t, func(r dueRig) {
			r.changeConversation()
			if err := r.db.AddSentName(context.Background(), "row-a", "new name"); err != nil {
				r.t.Fatal(err)
			}
		})
		r.wantDue("new name", 0)
		r.wantSent("new name")
	})
	t.Run("the pane taken over meanwhile", func(t *testing.T) {
		r := unreached(t, dueRig.takeOver)
		r.wantDue("new name", 1)
		r.wantSent("new name")
	})
}
