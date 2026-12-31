package service

import (
	"context"
	"errors"
	"testing"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/store"
)

// beforeEnter runs act once between the next typed command and its Enter,
// after the attempt's last read of the row: at the adoption setting, which is
// the last thing that read asks.
func (r *dueRig) beforeEnter(act func()) {
	armed := false
	r.svc.AdoptNames = func() bool {
		if armed {
			armed = false
			act()
		}
		return true
	}
	r.pane.onTyped = func() { armed = true }
}

// successorTypes runs out the claim and hold of the attempt that is typing, and
// lets a successor type the name into a composer emptied since and stop short of
// its Enter, at a dialog. It returns the command the successor kept.
func (r dueRig) successorTypes() store.LeftCommand {
	r.t.Helper()
	r.expire()
	r.exec(`UPDATE sessions SET push_claim_until = 1, pane_lock_until = 1`)
	r.pane.typed = ""
	r.pane.onTyped = func() { r.pane.override = permissionScreen }
	r.tick()
	kept := r.get().LeftCommand
	if kept.Command != typedOne {
		r.t.Fatalf("the successor kept %+v, keys %q", kept, r.pane.plans)
	}
	return kept
}

func (r dueRig) wantLeft(want store.LeftCommand) {
	r.t.Helper()
	if got := r.get().LeftCommand; got != want {
		r.t.Fatalf("kept command = %+v, want the successor's %+v", got, want)
	}
}

// stalledPane is a duePane whose next send waits on stall first; keys that
// stall fails never reach the pane.
type stalledPane struct {
	*duePane
	stall func() error
}

func (p *stalledPane) SendPlan(ctx context.Context, slug string, plan []string) error {
	if stall := p.stall; stall != nil {
		p.stall = nil
		if err := stall(); err != nil {
			return err
		}
	}
	return p.duePane.SendPlan(ctx, slug, plan)
}

// R554 sequence 1: a second rename that arrives after the first name is typed
// and before its Enter stops that Enter, and stays due.
func TestPushDueRenameBeforeEnterSendsNoEnter(t *testing.T) {
	r := dueRename(t, "first name")
	r.beforeEnter(func() { r.rename("second name") })
	r.retry(agent.Claude{})
	first := []string{"\x15", "/rename first name"}
	r.wantKeys(first)
	r.wantDue("second name", 0)
	if got := r.get().LeftCommand.Command; got != "/rename first name" {
		t.Fatalf("kept command = %q", got)
	}
	r.tick()
	r.wantKeys(first, []string{"\x15", "/rename second name"}, enterPlan)
}

// R554 sequence 2: an attempt whose claim ran out, and whose successor typed
// without submitting, goes on and writes nothing over the successor's command.
func TestPushDueExpiredClaimKeepsTheSuccessorsCommand(t *testing.T) {
	t.Run("to its end", func(t *testing.T) {
		r := dueRename(t, "new name")
		var kept store.LeftCommand
		r.beforeEnter(func() { kept = r.successorTypes() })
		r.retry(agent.Claude{})
		r.wantKeys(typePlan, typePlan)
		r.wantLeft(kept)
	})
	t.Run("to a cancel", func(t *testing.T) {
		r := dueRename(t, "new name")
		var kept store.LeftCommand
		stalled := &stalledPane{duePane: r.pane}
		r.svc.NamePane = stalled
		stalled.stall = func() error {
			kept = r.successorTypes()
			return errors.New("no pane")
		}
		r.retry(agent.Claude{})
		r.wantKeys(typePlan)
		r.wantLeft(kept)
		r.wantDue("new name", 2)
	})
}

// R554: a claim or a hold that ran out, with no successor yet, sends no Enter
// either.
func TestPushDueSendsNoEnterAfterItsClaimOrHoldRanOut(t *testing.T) {
	for name, runOut := range map[string]string{
		"claim": `UPDATE sessions SET push_claim_until = 1`,
		"hold":  `UPDATE sessions SET pane_lock_until = 1`,
	} {
		t.Run(name, func(t *testing.T) {
			r := dueRename(t, "new name")
			r.pane.onTyped = func() { r.exec(runOut) }
			r.retry(agent.Claude{})
			r.wantKeys(typePlan)
			if got := r.get().LeftCommand.Command; got != typedOne {
				t.Fatalf("kept command = %q", got)
			}
		})
	}
}

// R554: a launch name that has no claim needs its hold on the pane for its
// Enter.
func TestLaunchNameSendsNoEnterAfterItsHoldRanOut(t *testing.T) {
	r := newDueRig(t)
	r.svc.AdoptNames = func() bool { return false }
	session := r.row("starting")
	r.pane.onTyped = func() { r.exec(`UPDATE sessions SET pane_lock_until = 1`) }
	attempt := r.svc.typeLaunchName(context.Background(), agent.Claude{}, session, "new name")
	r.wantKeys(typePlan)
	if attempt.sent {
		t.Fatalf("attempt = %+v", attempt)
	}
}
