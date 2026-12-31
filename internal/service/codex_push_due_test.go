package service

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/tmux"
)

// codexDue is a Codex row over the echoing fake pane, on the store's side of a
// kept push.
type codexDue struct {
	t    *testing.T
	svc  Service
	db   *store.Store
	pane *codexPane
}

func newCodexDue(t *testing.T, status string) codexDue {
	t.Helper()
	isolateAgentHome(t)
	svc, db, pane := newCodexRig(t, codexFixture(t, "idle"))
	codexRow(t, db, "row-a", status, "user")
	return codexDue{t: t, svc: svc, db: db, pane: pane}
}

func (r codexDue) get() store.Session { r.t.Helper(); return mustGet(r.t, r.db, "row-a") }

func (r codexDue) exec(query string) {
	r.t.Helper()
	if _, err := r.db.DB().Exec(query); err != nil {
		r.t.Fatal(err)
	}
}

func (r codexDue) rename(name string) PushResult {
	r.t.Helper()
	_, result, err := r.svc.RenameAndPush(context.Background(), "row-a", name)
	if err != nil {
		r.t.Fatal(err)
	}
	return result
}

// tick is what a running deck's pass does for one live row.
func (r codexDue) tick() {
	r.t.Helper()
	r.svc.adoptOnTick(context.Background(), r.get())
	r.svc.retryPush(context.Background(), r.get())
}

// expire makes the send that waits for its echo older than the timeout.
func (r codexDue) expire() {
	r.t.Helper()
	r.exec(`UPDATE sessions SET pending_harness_name_at = 1 WHERE pending_harness_name IS NOT NULL`)
	r.svc.adoptOnTick(context.Background(), r.get())
}

// enters counts the Enter keys that reached the pane.
func (r codexDue) enters() int {
	n := 0
	for _, logged := range r.pane.log {
		if logged == "send:Enter" {
			n++
		}
	}
	return n
}

func (r codexDue) events(kind string) int {
	r.t.Helper()
	return len(eventReasons(r.t, r.db, "row-a", kind))
}

func (r codexDue) wantDue(name string, sends int) {
	r.t.Helper()
	if got := r.get(); got.PushDueName != name || got.PushSends != sends {
		r.t.Fatalf("due = %q after %d sends (reason %q), want %q after %d; keys %v", got.PushDueName, got.PushSends, got.PushDueReason, name, sends, r.pane.log)
	}
}

// R538 for Codex: a rename refused while the row is waiting arrives after the
// answer.
func TestCodexPushDueArrivesAfterTheAnswer(t *testing.T) {
	r := newCodexDue(t, "waiting")
	if result := r.rename("new name"); result.Sent || !strings.Contains(result.Note, "deck will try again") {
		t.Fatalf("result = %+v", result)
	}
	r.tick()
	r.wantDue("new name", 0)
	r.exec(`UPDATE sessions SET status = 'idle'`)
	r.tick()
	r.wantDue("new name", 1)
	want := []string{"send:/rename new name", "pause:700ms", "send:Enter"}
	if !reflect.DeepEqual(r.pane.log, want) || r.events(EventHarnessRenameRefused) != 1 {
		t.Fatalf("keys = %v, refusals %d", r.pane.log, r.events(EventHarnessRenameRefused))
	}
}

// R538 for Codex: the third unconfirmed send ends the push with one
// harness_rename_failed event.
func TestCodexPushDueEndsAfterTheThirdUnconfirmedSend(t *testing.T) {
	r := newCodexDue(t, "idle")
	r.rename("new name")
	for send := 1; send <= 3; send++ {
		r.wantDue("new name", send)
		if n := r.events(EventHarnessRenameFailed); n != 0 {
			t.Fatalf("failed events before send %d ended = %d", send, n)
		}
		r.expire()
		r.tick()
	}
	r.tick()
	r.wantDue("new name", 3)
	if r.enters() != 3 || r.events(EventHarnessRenameFailed) != 1 {
		t.Fatalf("keys = %v, failed events %d", r.pane.log, r.events(EventHarnessRenameFailed))
	}
}

// R538 line 5 for Codex: a name typed while the row is stopped stays due
// through the resume, which passes no name in its argv, is typed into the new
// launch and ends when Codex reports it.
func TestCodexPushDueNameOfAStoppedRowIsConfirmedAfterTheNextLaunch(t *testing.T) {
	r := newAgentRig(t, "codex", "swift-otter", "user", "conv-1")
	pane := r.svc.NamePane.(*codexPane)
	r.codexName("swift-otter")
	r.pass()
	r.restart("typed while stopped")
	row := r.get()
	if row.PushDueName != "typed while stopped" || row.PushSends != 0 || len(pane.log) != 0 || row.Status != "starting" {
		t.Fatalf("after the resume: status %q, due %q after %d sends, keys %v", row.Status, row.PushDueName, row.PushSends, pane.log)
	}
	r.svc.adoptOnTick(context.Background(), r.get())
	if row = r.get(); row.PushSends != 1 || !reflect.DeepEqual(pane.log, []string{"send:/rename typed while stopped", "pause:700ms", "send:Enter"}) {
		t.Fatalf("after the launch: %d sends, keys %v", row.PushSends, pane.log)
	}
	r.codexName("typed while stopped")
	r.pass()
	if row = r.get(); row.PushDueName != "" || row.PendingHarnessName != "" || row.Name != "typed while stopped" {
		t.Fatalf("not confirmed: name %q, due %q, pending %q", row.Name, row.PushDueName, row.PendingHarnessName)
	}
}

// R538 line 6: the typed launch name is the first of its rename's 3 sends.
func TestCodexPushDueCountsTheTypedLaunchName(t *testing.T) {
	r := newCodexDue(t, "starting")
	r.pane.screen = codexFixture(t, "starting")
	r.tick()
	r.wantDue("fix login row-a", 1)
	if got := eventReasons(t, r.db, "row-a", EventHarnessNameSent); !reflect.DeepEqual(got, []string{"fix login row-a"}) {
		t.Fatalf("marker = %v", got)
	}
	r.exec(`UPDATE sessions SET status = 'idle'`)
	for range 4 {
		r.expire()
		r.tick()
	}
	r.wantDue("fix login row-a", 3)
	if r.enters() != 3 || r.events(EventHarnessRenameFailed) != 1 {
		t.Fatalf("keys = %v, failed events %d", r.pane.log, r.events(EventHarnessRenameFailed))
	}
}

// The startup naming waits for its prompt without a refusal event, and a name
// that was typed before and is not due is left alone.
func TestCodexPushDueLaunchNameWaitsQuietlyAndIsTypedOnce(t *testing.T) {
	r := newCodexDue(t, "starting")
	r.pane.screen = ""
	r.tick()
	r.wantDue("fix login row-a", 0)
	if len(r.pane.log) != 0 || r.events(EventHarnessRenameRefused) != 0 {
		t.Fatalf("keys %v, refusals %d", r.pane.log, r.events(EventHarnessRenameRefused))
	}
	r.pane.screen = codexFixture(t, "starting")
	r.tick()
	if err := r.db.EndPush(context.Background(), "row-a", "fix login row-a"); err != nil {
		t.Fatal(err)
	}
	r.tick()
	r.wantDue("", 0)
	if r.enters() != 1 {
		t.Fatalf("keys = %v", r.pane.log)
	}
}

// With adoption off nothing is kept: the launch name is typed once, when the
// prompt is ready.
func TestCodexPushDueNotKeptWithAdoptionOff(t *testing.T) {
	r := newCodexDue(t, "starting")
	r.pane.screen = ""
	r.svc.AdoptNames = func() bool { return false }
	r.tick()
	if r.enters() != 0 {
		t.Fatalf("typed into a blank screen: %v", r.pane.log)
	}
	r.pane.screen = codexFixture(t, "starting")
	r.tick()
	r.tick()
	r.wantDue("", 0)
	if r.enters() != 1 {
		t.Fatalf("keys = %v", r.pane.log)
	}
}

// R538 line 8 for Codex: a dialog or a changed input line that appears before
// Enter ends the attempt with no Enter, within the time one send has.
func TestCodexPushDueSendsNoEnterIntoAChangedPane(t *testing.T) {
	for name, change := range map[string]func(*codexPane){
		"dialog":             func(p *codexPane) { p.screen = codexFixture(t, "waiting") },
		"changed input line": func(p *codexPane) { p.typed += " and mine" },
	} {
		t.Run(name, func(t *testing.T) {
			r := newCodexDue(t, "idle")
			r.pane.onTyped = func() { change(r.pane) }
			if result := r.rename("new name"); result.Sent {
				t.Fatalf("sent: %+v", result)
			}
			r.wantDue("new name", 1)
			var waited time.Duration
			for _, entry := range r.pane.log {
				if d, ok := strings.CutPrefix(entry, "pause:"); ok && d != agent.CodexRenameGap.String() {
					wait, err := time.ParseDuration(d)
					if err != nil {
						t.Fatal(err)
					}
					waited += wait
				}
			}
			if r.enters() != 0 || waited > r.svc.TMux.SendBound() || r.get().PendingHarnessName != "" {
				t.Fatalf("keys = %v, waited %s", r.pane.log, waited)
			}
		})
	}
}

// R538 line 8 for Codex: a command that fills its line, with the cursor's row
// under it, still gets its Enter.
func TestCodexPushDueSendsEnterUnderAFullLine(t *testing.T) {
	r := newCodexDue(t, "idle")
	captured, err := os.ReadFile(filepath.Join("..", "agent", "testdata", "composer", "codex", "command-full-line.txt"))
	if err != nil {
		t.Fatal(err)
	}
	r.pane.width = 80
	r.pane.onTyped = func() { r.pane.screen, r.pane.typed = string(captured), "shown by the capture" }
	if result := r.rename(strings.Repeat("n", 69)); !result.Sent {
		t.Fatalf("not sent: %+v, keys %v", result, r.pane.log)
	}
}

// R538 line 10 for Codex: an old turn that reads like the placeholder does not
// make a drafted composer ready, and nothing is typed into it.
func TestCodexPushDueIgnoresAPlaceholderInAnOldTurn(t *testing.T) {
	captured, err := os.ReadFile(filepath.Join("..", "agent", "testdata", "composer", "codex", "draft.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(captured), "Ask Codex to do anything") {
		t.Fatal("the capture has no old turn that reads like the placeholder")
	}
	if ready, _ := agent.PromptReady(agent.NewCodex(), string(captured)); ready {
		t.Fatal("a drafted composer is ready")
	}
	r := newCodexDue(t, "idle")
	r.pane.screen = string(captured)
	r.rename("new name")
	r.tick()
	r.wantDue("new name", 0)
	if len(r.pane.log) != 0 {
		t.Fatalf("typed into a drafted composer: %v", r.pane.log)
	}
}

// A half-typed prompt is neither cleared nor sent, by a rename, a retry or the
// startup naming.
func TestCodexPushDueNeverTouchesADraft(t *testing.T) {
	for _, status := range []string{"idle", "starting"} {
		t.Run(status, func(t *testing.T) {
			r := newCodexDue(t, status)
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

// A prompt that a person types between deck's look at the empty composer and
// its first key is neither cleared nor sent.
func TestCodexPushDueNeverClearsWhatIsTypedAfterTheGates(t *testing.T) {
	r := newCodexDue(t, "idle")
	r.pane.onSend = func() { r.pane.typed = "half a prompt " }
	if result := r.rename("new name"); result.Sent {
		t.Fatalf("sent: %+v", result)
	}
	if r.enters() != 0 || !strings.HasPrefix(r.pane.typed, "half a prompt") {
		t.Fatalf("keys %v, composer %q", r.pane.log, r.pane.typed)
	}
}

// A command deck typed for an earlier name is cleared and replaced, never
// joined.
func TestCodexPushDueReplacesItsOwnStaleCommand(t *testing.T) {
	r := newCodexDue(t, "idle")
	r.pane.onTyped = func() { r.pane.screen = codexFixture(t, "waiting") }
	r.rename("old name")
	r.pane.screen, r.pane.log = codexFixture(t, "idle"), nil
	if r.pane.typed != "/rename old name" {
		t.Fatalf("composer %q", r.pane.typed)
	}
	r.rename("new name")
	want := []string{"send:\x15|/rename new name", "pause:700ms", "send:Enter"}
	if !reflect.DeepEqual(r.pane.log, want) {
		t.Fatalf("keys = %v, want %v", r.pane.log, want)
	}
}

// R538 line 7 for Codex: a message never joins the command an ended attempt
// left in the composer: it is cleared first.
func TestCodexMessageNeverJoinsALeftoverRename(t *testing.T) {
	r := newCodexDue(t, "idle")
	r.pane.onTyped = func() { r.pane.screen = codexFixture(t, "waiting") }
	r.rename("new name")
	r.pane.screen = codexFixture(t, "idle")
	release, err := r.svc.holdPaneForMessage(context.Background(), "row-a")
	release()
	if err != nil || r.pane.typed != "" || !slices.Contains(r.pane.log, "send:\x15") {
		t.Fatalf("err %v, composer %q, keys %v", err, r.pane.typed, r.pane.log)
	}
}

// The pane an attempt is pinned to says how wide it is.
func TestPushPinnedPaneHasAWidth(t *testing.T) {
	r := newDueRig(t)
	r.svc.NamePane = nil
	session := r.row("idle")
	if _, err := r.svc.TMux.Create(context.Background(), tmux.Launch{Slug: session.Slug, CWD: session.CWD, Command: []string{"sleep", "60"}}); err != nil {
		t.Fatal(err)
	}
	port, err := (tmuxPanePort{r.svc}).Pin(context.Background(), session.Slug)
	if err != nil || paneWidth(port) < 20 {
		t.Fatalf("width %d, %v", paneWidth(port), err)
	}
}
