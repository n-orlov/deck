package service

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// copilotPane is codexPane drawn as Copilot's composer: what is typed stands
// after the "❯" glyph of the probe captures' empty composer.
type copilotPane struct{ *codexPane }

func (p copilotPane) Screen(context.Context, string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.typed == "" {
		return p.screen, nil
	}
	return strings.Replace(p.screen, "\n❯\n", "\n❯ "+p.typed+"\n", 1), nil
}

func copilotFixture(t *testing.T, dir, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "agent", "testdata", dir, "copilot", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// newCopilotPushRig is a Copilot row over its fake pane, idle on the screen.
func newCopilotPushRig(t *testing.T) (agentRig, *codexPane) {
	t.Helper()
	r := newAgentRig(t, "copilot", "swift-otter", "user", copilotConversation)
	pane := r.svc.NamePane.(*codexPane)
	pane.screen = copilotFixture(t, "probes", "idle")
	r.svc.NamePane = copilotPane{pane}
	return r, pane
}

// newCopilotDue is newCopilotPushRig on the store's side of a kept push.
func newCopilotDue(t *testing.T, status string) codexDue {
	t.Helper()
	r, pane := newCopilotPushRig(t)
	due := codexDue{t: t, svc: r.svc, db: r.db, pane: pane}
	due.exec(`UPDATE sessions SET status = '` + status + `'`)
	return due
}

var copilotSent = []string{"send:/rename new name", "send:Enter"}

// R538 for Copilot: a rename refused while the row is waiting arrives after the
// answer.
func TestCopilotPushDueArrivesAfterTheAnswer(t *testing.T) {
	r := newCopilotDue(t, "waiting")
	r.pane.screen = copilotFixture(t, "probes", "permission")
	if result := r.rename("new name"); result.Sent || !strings.Contains(result.Note, "deck will try again") {
		t.Fatalf("result = %+v", result)
	}
	r.tick()
	r.wantDue("new name", 0)
	r.exec(`UPDATE sessions SET status = 'idle'`)
	r.pane.screen = copilotFixture(t, "probes", "idle")
	r.tick()
	r.wantDue("new name", 1)
	if !reflect.DeepEqual(r.pane.log, copilotSent) || r.events(EventHarnessRenameRefused) != 1 {
		t.Fatalf("keys = %v, refusals %d", r.pane.log, r.events(EventHarnessRenameRefused))
	}
}

// R538 line 9: the gate holds the first push too. Nothing is typed into a draft
// or onto a screen deck does not know, and the retry sends once the prompt is
// ready.
func TestCopilotPushDueGatesTheFirstPush(t *testing.T) {
	rule := strings.Repeat("─", 40)
	for name, screen := range map[string]string{
		"draft":          copilotFixture(t, "probes", "idle-draft"),
		"dialog":         copilotFixture(t, "probes", "trust"),
		"unknown screen": rule + "\n❯\n" + rule + "\n something else\n",
	} {
		t.Run(name, func(t *testing.T) {
			r := newCopilotDue(t, "idle")
			r.pane.screen = screen
			if result := r.rename("new name"); result.Sent {
				t.Fatalf("sent: %+v", result)
			}
			r.tick()
			r.wantDue("new name", 0)
			if len(r.pane.log) != 0 {
				t.Fatalf("typed: %v", r.pane.log)
			}
			r.pane.screen = copilotFixture(t, "probes", "idle")
			r.tick()
			r.wantDue("new name", 1)
			if !reflect.DeepEqual(r.pane.log, copilotSent) {
				t.Fatalf("keys = %v", r.pane.log)
			}
		})
	}
}

// R538 line 5 for Copilot: a name typed while the row is stopped stays due
// through the resume, which passes no name in its argv, is typed into the
// resumed conversation once it is idle and ends when Copilot reports it.
func TestCopilotPushDueNameOfAStoppedRowReachesTheResumedConversation(t *testing.T) {
	r, pane := newCopilotPushRig(t)
	r.copilotName("swift-otter", "user_named: true")
	r.pass()
	r.restart("typed while stopped")
	due := codexDue{t: t, svc: r.svc, db: r.db, pane: pane}
	due.tick()
	if row := due.get(); row.ConversationID != copilotConversation || row.Status != "starting" || len(pane.log) != 0 {
		t.Fatalf("after the resume: status %q, keys %v", row.Status, pane.log)
	}
	due.wantDue("typed while stopped", 0)
	due.exec(`UPDATE sessions SET status = 'idle'`)
	due.tick()
	due.wantDue("typed while stopped", 1)
	if !reflect.DeepEqual(pane.log, []string{"send:/rename typed while stopped", "send:Enter"}) {
		t.Fatalf("keys = %v", pane.log)
	}
	r.copilotName("typed while stopped", "user_named: true")
	r.pass()
	if row := due.get(); row.PushDueName != "" || row.PendingHarnessName != "" || row.Name != "typed while stopped" {
		t.Fatalf("not confirmed: name %q, due %q, pending %q", row.Name, row.PushDueName, row.PendingHarnessName)
	}
}

// A send Copilot never confirms is made 3 times and ends with one event.
func TestCopilotPushDueEndsAfterTheThirdUnconfirmedSend(t *testing.T) {
	r := newCopilotDue(t, "idle")
	r.rename("new name")
	for range 4 {
		r.expire()
		r.tick()
	}
	r.wantDue("new name", 3)
	if r.enters() != 3 || r.events(EventHarnessRenameFailed) != 1 {
		t.Fatalf("keys = %v, failed events %d", r.pane.log, r.events(EventHarnessRenameFailed))
	}
}

// R538 line 8 for Copilot: a dialog or a changed input line that appears before
// Enter ends the attempt with no Enter, within the time one send has.
func TestCopilotPushDueSendsNoEnterIntoAChangedPane(t *testing.T) {
	dialog := copilotFixture(t, "probes", "permission")
	for name, change := range map[string]func(*codexPane){
		"dialog":             func(p *codexPane) { p.screen = dialog },
		"changed input line": func(p *codexPane) { p.typed += " and mine" },
	} {
		t.Run(name, func(t *testing.T) {
			r := newCopilotDue(t, "idle")
			r.pane.onTyped = func() { change(r.pane) }
			if result := r.rename("new name"); result.Sent {
				t.Fatalf("sent: %+v", result)
			}
			r.wantDue("new name", 1)
			if r.enters() != 0 || r.waited() > r.svc.TMux.SendBound() || r.get().PendingHarnessName != "" {
				t.Fatalf("keys = %v, waited %s", r.pane.log, r.waited())
			}
		})
	}
}

// R538 line 10 for Copilot: a half-typed prompt is neither cleared nor sent, by
// a rename or a retry.
func TestCopilotPushDueNeverTouchesADraft(t *testing.T) {
	for _, status := range []string{"idle", "running"} {
		t.Run(status, func(t *testing.T) {
			r := newCopilotDue(t, status)
			r.pane.typed = "half a prompt"
			r.rename("new name")
			for range 3 {
				r.tick()
			}
			r.wantDue("new name", 0)
			if len(r.pane.log) != 0 || r.pane.typed != "half a prompt" {
				t.Fatalf("keys %v, composer %q", r.pane.log, r.pane.typed)
			}
		})
	}
}

// A command that fills its line, with the cursor's row under it, still gets its
// Enter.
func TestCopilotPushDueSendsEnterUnderAFullLine(t *testing.T) {
	r := newCopilotDue(t, "idle")
	captured := copilotFixture(t, "composer", "command-full-line")
	r.pane.width = 80
	r.pane.onTyped = func() { r.pane.screen, r.pane.typed = captured, "shown by the capture" }
	if result := r.rename(strings.Repeat("n", 67)); !result.Sent {
		t.Fatalf("not sent: %+v, keys %v", result, r.pane.log)
	}
}

// A command deck typed for an earlier name is cleared and replaced, never
// joined, and a message delivery clears one that is left first.
func TestCopilotPushDueClearsItsOwnCommand(t *testing.T) {
	leftover := func(t *testing.T) codexDue {
		r := newCopilotDue(t, "idle")
		r.pane.onTyped = func() { r.pane.screen = copilotFixture(t, "probes", "permission") }
		r.rename("old name")
		r.pane.screen, r.pane.log = copilotFixture(t, "probes", "idle"), nil
		if r.pane.typed != "/rename old name" {
			t.Fatalf("composer %q", r.pane.typed)
		}
		return r
	}
	t.Run("replaced", func(t *testing.T) {
		r := leftover(t)
		r.rename("new name")
		if want := []string{"send:\x15|/rename new name", "send:Enter"}; !reflect.DeepEqual(r.pane.log, want) {
			t.Fatalf("keys = %v, want %v", r.pane.log, want)
		}
	})
	t.Run("message", func(t *testing.T) {
		r := leftover(t)
		release, err := r.svc.holdPaneForMessage(context.Background(), "row-a", false)
		release()
		if err != nil || r.pane.typed != "" || !slices.Contains(r.pane.log, "send:\x15") {
			t.Fatalf("err %v, composer %q, keys %v", err, r.pane.typed, r.pane.log)
		}
	})
}
