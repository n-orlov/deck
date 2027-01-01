package service

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/testexec"
	"github.com/n-orlov/deck/internal/tmux"
)

const (
	permissionScreen = " Bash command\n\n Do you want to proceed?\n ❯ 1. Yes\n   2. No\n\n Esc to cancel\n"
	typedOne         = "/rename new name"
)

// duePane is Claude's composer with what a test can do to it: replace the
// screen, and act at the first read or right after a command is typed.
type duePane struct {
	sendRecorder
	override string
	onScreen func()
	onTyped  func()
	// wrapped makes one Ctrl-U clear only the last screen line of a command
	// that is drawn on two.
	wrapped bool
	// id is the tmux pane the slug names.
	id string
	inputClock
}

// inputClock is a fake pane's clock in seconds, which moves on at every look,
// and when a person last typed into the pane.
type inputClock struct {
	now, input int64
	noClock    error
}

func (c *inputClock) LastInput(context.Context) (input tmux.PaneInput, now int64, err error) {
	c.now++
	return tmux.PaneInput{Last: c.input, Record: strconv.FormatInt(c.input, 10)}, c.now, c.noClock
}

// person is somebody at the pane typing now.
func (c *inputClock) person() {
	c.now++
	c.input = c.now
}

// person is somebody at the pane changing what the composer holds to text.
func (p *duePane) person(text string) {
	p.inputClock.person()
	p.typed = text
}

func (p *duePane) ID() string { return p.id }

func (p *duePane) Screen(ctx context.Context, slug string) (string, error) {
	if hook := p.onScreen; hook != nil {
		p.onScreen = nil
		hook()
	}
	if p.override != "" {
		return p.override, nil
	}
	return p.sendRecorder.Screen(ctx, slug)
}

func (p *duePane) SendPlan(_ context.Context, _ string, plan []string) error {
	// Kept one plan per send here: the tests read which keys each one was.
	p.plans = append(p.plans, plan)
	if p.wrapped && reflect.DeepEqual(plan, clearPlan) {
		p.wrapped, p.typed = false, "/rename new"
		return nil
	}
	p.typed = typeKeys(p.typed, plan)
	if hook := p.onTyped; hook != nil && p.typed != "" {
		p.onTyped = nil
		hook()
	}
	return p.err
}

var (
	typePlan  = []string{"\x15", typedOne}
	enterPlan = []string{"Enter"}
)

type dueRig struct {
	t    *testing.T
	svc  Service
	db   *store.Store
	pane *duePane
	home string
}

// newDueRig is the real Claude adapter over a fake pane and an empty home.
func newDueRig(t *testing.T) dueRig {
	t.Helper()
	home := isolateAgentHome(t)
	svc, db, _, _ := newAgentTestService(t, nil, "due")
	pane := &duePane{}
	svc.NamePane = pane
	svc.Pause = func(context.Context, time.Duration) error { return nil }
	return dueRig{t: t, svc: svc, db: db, pane: pane, home: home}
}

func (r dueRig) row(status string) store.Session {
	r.t.Helper()
	now := r.svc.Clock.Now().UnixMilli()
	session, err := r.db.CreateSession(context.Background(), store.CreateSessionInput{
		ID: "row-a", Name: "old name", CWD: r.t.TempDir(), Agent: "claude", CapturedPath: "/bin",
		Status: status, StatusSource: "hook", StatusAt: now, CreatedAt: now,
		ConversationID: "0f8fad5b-d9cb-469f-a165-70867728950e", NameSource: "derived",
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return session
}

func (r dueRig) get() store.Session { r.t.Helper(); return mustGet(r.t, r.db, "row-a") }

func (r dueRig) rename(name string) PushResult {
	r.t.Helper()
	_, result, err := r.svc.RenameAndPush(context.Background(), "row-a", name)
	if err != nil {
		r.t.Fatal(err)
	}
	return result
}

// tick is what a running deck's pass does for one live row.
func (r dueRig) tick() {
	r.t.Helper()
	r.svc.adoptOnTick(context.Background(), r.get())
	r.svc.retryPush(context.Background(), r.get())
}

// expire makes the send that waits for its echo older than the timeout.
func (r dueRig) expire() {
	r.t.Helper()
	r.exec(`UPDATE sessions SET pending_harness_name_at = 1 WHERE pending_harness_name IS NOT NULL`)
}

func (r dueRig) status(status string) {
	r.t.Helper()
	r.exec(`UPDATE sessions SET status = '` + status + `'`)
}

func (r dueRig) exec(query string) {
	r.t.Helper()
	if _, err := r.db.DB().Exec(query); err != nil {
		r.t.Fatal(err)
	}
}

func (r dueRig) events(kind string) int {
	r.t.Helper()
	return pushRig{db: r.db}.eventCount(r.t, "row-a", kind)
}

func (r dueRig) wantKeys(want ...[]string) {
	r.t.Helper()
	if len(want) == 0 && len(r.pane.plans) == 0 {
		return
	}
	if !reflect.DeepEqual(r.pane.plans, want) {
		r.t.Fatalf("keys = %q, want %q", r.pane.plans, want)
	}
}

func (r dueRig) wantDue(name string, sends int) {
	r.t.Helper()
	if got := r.get(); got.PushDueName != name || got.PushSends != sends {
		r.t.Fatalf("due = %q after %d sends (reason %q), want %q after %d", got.PushDueName, got.PushSends, got.PushDueReason, name, sends)
	}
}

// R538 line 1: one rename is sent three times at most, the third unconfirmed
// send records one harness_rename_failed, and waiting counts for nothing.
func TestPushDueIsSentThreeTimesAtMost(t *testing.T) {
	r := newDueRig(t)
	r.row("idle")
	r.status("waiting")
	r.rename("new name")
	for range 5 {
		r.tick()
	}
	r.wantDue("new name", 0)
	r.status("idle")
	for send := 1; send <= 3; send++ {
		r.tick()
		r.wantDue("new name", send)
		r.tick() // inside the timeout: nothing more is sent
		if n := r.events(EventHarnessRenameFailed); n != 0 {
			t.Fatalf("failed events before the third send ended = %d", n)
		}
		r.expire()
		r.svc.adoptOnTick(context.Background(), r.get())
	}
	for range 3 {
		r.tick()
	}
	r.wantKeys(typePlan, enterPlan, typePlan, enterPlan, typePlan, enterPlan)
	r.wantDue("new name", 3)
	if n := r.events(EventHarnessRenameFailed); n != 1 {
		t.Fatalf("harness_rename_failed events = %d, want 1", n)
	}
	if got := r.get(); got.PendingHarnessName != "" || got.PushDueReason == "" {
		t.Fatalf("pending %q, reason %q", got.PendingHarnessName, got.PushDueReason)
	}
}

// R538 line 3: one rename records one refused event however often it waits,
// and the next rename its own.
func TestPushDueRecordsOneRefusalPerRename(t *testing.T) {
	r := newDueRig(t)
	r.row("waiting")
	r.rename("new name")
	r.status("running")
	r.tick()
	r.status("idle")
	r.pane.override = permissionScreen
	r.tick()
	r.tick()
	if n := r.events(EventHarnessRenameRefused); n != 1 {
		t.Fatalf("refused events = %d, want 1", n)
	}
	r.rename("another")
	r.tick()
	if n := r.events(EventHarnessRenameRefused); n != 2 {
		t.Fatalf("refused events after a second rename = %d, want 2", n)
	}
	r.wantKeys()
}

// A send of which nothing reached the pane does not count: the name stays due.
func TestPushDueKeepsANameItCouldNotSend(t *testing.T) {
	r := newDueRig(t)
	r.row("idle")
	r.pane.err = context.DeadlineExceeded
	result := r.rename("new name")
	r.wantDue("new name", 0)
	if got := r.get(); result.Sent || got.PendingHarnessName != "" || len(got.SentNames) != 0 {
		t.Fatalf("sent=%v pending=%q sent names=%q", result.Sent, got.PendingHarnessName, got.SentNames)
	}
	if !strings.Contains(result.Note, "could not be sent") || !strings.Contains(result.Note, "deck will try again") {
		t.Fatalf("note = %q", result.Note)
	}
	if n := r.events(EventHarnessRenameFailed); n != 0 {
		t.Fatalf("failed events = %d", n)
	}
}

// R538 line 4: a newer deck rename replaces the due name, a rename inside the
// agent drops it and so does the setting switched off. Nothing is sent for a
// dropped name.
func TestPushDueIsReplacedAndDropped(t *testing.T) {
	t.Run("a newer deck rename replaces it", func(t *testing.T) {
		r := newDueRig(t)
		r.row("waiting")
		r.rename("first")
		r.rename("new name")
		r.wantDue("new name", 0)
		r.status("idle")
		r.tick()
		r.wantKeys(typePlan, enterPlan)
	})
	t.Run("a rename inside the agent drops it", func(t *testing.T) {
		r := newDueRig(t)
		r.row("waiting")
		r.rename("new name")
		guard := r.get().NameGuard()
		if _, err := r.db.CommitNameObservation(context.Background(), "row-a", guard, store.NameObservation{Observed: true}, 5); err != nil {
			t.Fatal(err)
		}
		if _, err := r.svc.AdoptNameWith(context.Background(), "row-a", NameHint{SessionTitle: "theirs"}); err != nil {
			t.Fatal(err)
		}
		r.status("idle")
		r.tick()
		r.wantDue("", 0)
		r.wantKeys()
		if got := r.get().Name; got != "theirs" {
			t.Fatalf("name = %q", got)
		}
	})
	t.Run("the global setting switched off drops it", func(t *testing.T) {
		r := newDueRig(t)
		on := true
		r.svc.AdoptNames = func() bool { return on }
		r.row("waiting")
		r.rename("new name")
		on = false
		r.svc.dropSwitchedOffPush(context.Background(), r.get())
		on = true
		r.status("idle")
		r.tick()
		r.wantDue("", 0)
		r.wantKeys()
	})
	t.Run("the session's setting switched off drops it", func(t *testing.T) {
		r := newDueRig(t)
		r.row("waiting")
		r.rename("new name")
		off := false
		if _, err := r.svc.SetHarnessNameAdopt(context.Background(), "row-a", &off); err != nil {
			t.Fatal(err)
		}
		r.wantDue("", 0)
	})
}

// R538 line 5: a name typed while the row is stopped, or due when it stops,
// stays due until a launch passes it in its argv.
func TestPushDueStaysUntilALaunchPassesTheName(t *testing.T) {
	bin := t.TempDir()
	if err := testexec.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nexec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, how := range []string{"typed while stopped", "due when it stopped"} {
		t.Run(how, func(t *testing.T) {
			r := newDueRig(t)
			status := "stopped"
			if how == "due when it stopped" {
				status = "waiting"
			}
			r.row(status)
			r.exec(`UPDATE sessions SET captured_path = '` + bin + `:/usr/bin:/bin'`)
			result := r.rename("new name")
			if !strings.Contains(result.Note, "deck will try again") {
				t.Fatalf("note = %q", result.Note)
			}
			r.status("stopped")
			r.svc.adoptOnTick(context.Background(), r.get())
			r.wantDue("new name", 0)
			r.wantKeys()
			if _, _, err := r.svc.Resume(context.Background(), "row-a"); err != nil {
				t.Fatal(err)
			}
			r.wantDue("", 0)
			r.wantKeys()
		})
	}
}

// R538 line 7a: two decks that try one attempt send it once.
func TestPushDueTwoDecksSendOneAttemptOnce(t *testing.T) {
	r := newDueRig(t)
	r.row("waiting")
	r.rename("new name")
	r.status("idle")
	other := r.svc
	second := &duePane{}
	other.NamePane = second
	// The second deck ticks while the first reads the pane.
	r.pane.onScreen = func() { other.retryPush(context.Background(), r.get()) }
	r.tick()
	r.wantKeys(typePlan, enterPlan)
	r.wantDue("new name", 1)
	if len(second.plans) != 0 {
		t.Fatalf("the second deck typed %q", second.plans)
	}
}

// R538 line 7b: a claim whose revision is no longer the row's sends nothing
// more and writes nothing over its successor, which clears the command deck
// left behind.
func TestPushDueClaimOfAnOldRevisionWritesNothing(t *testing.T) {
	r := newDueRig(t)
	r.row("idle")
	old := r.get().RenameRevision
	r.pane.onTyped = func() { r.rename("newer") }
	r.rename("new name")
	r.wantKeys(typePlan)
	r.wantDue("newer", 0)
	got := r.get()
	if got.PendingHarnessName != "" || r.events(EventHarnessRenameFailed) != 0 {
		t.Fatalf("the old attempt wrote over its successor: pending %q", got.PendingHarnessName)
	}
	if err := r.db.SetPushDue(context.Background(), "row-a", old, "new name", ""); err != nil {
		t.Fatal(err)
	}
	claimed, err := r.db.ClaimPush(context.Background(), store.PushClaim{SessionID: "row-a", Owner: "late", Revision: old, At: 1 << 50, Until: 1<<50 + 1})
	if err != nil || claimed {
		t.Fatalf("a claim for an old revision: %v, %v", claimed, err)
	}
	r.wantDue("newer", 0)
	r.tick()
	r.wantKeys(typePlan, []string{"\x15", "/rename newer"}, enterPlan)
}

// R538 line 7d: the claim of a deck that died expires.
func TestPushDueClaimOfADeadDeckExpires(t *testing.T) {
	r := newDueRig(t)
	r.row("waiting")
	r.rename("new name")
	r.status("idle")
	until := r.svc.Clock.Now().Add(time.Minute).UnixMilli()
	if _, err := r.db.DB().Exec(`UPDATE sessions SET push_claim_owner = 'dead', push_claim_revision = rename_revision,
		push_claim_until = ?1, pane_lock_owner = 'dead', pane_lock_until = ?1`, until); err != nil {
		t.Fatal(err)
	}
	r.tick()
	r.wantKeys()
	r.exec(`UPDATE sessions SET push_claim_until = 1, pane_lock_until = 1`)
	r.tick()
	r.wantKeys(typePlan, enterPlan)
}

// R538 line 8a and b: a dialog or another input line that appears before Enter
// ends the attempt with no Enter, and unconfirmed.
func TestPushDueSendsNoEnterIntoAChangedPane(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*duePane)
		reason string
	}{
		"a dialog":     {func(p *duePane) { p.override = permissionScreen }, "dialog appeared before Enter"},
		"another line": {func(p *duePane) { p.typed += " and mine" }, "input line changed before Enter"},
		// Characters that look like what Claude draws around its input.
		"a typed pipe":        {func(p *duePane) { p.typed += "|" }, "input line changed before Enter"},
		"a typed border":      {func(p *duePane) { p.typed += " │" }, "input line changed before Enter"},
		"a border before it":  {func(p *duePane) { p.typed = "│ " + p.typed }, "input line changed before Enter"},
		"a glyph before it":   {func(p *duePane) { p.typed = "> " + p.typed }, "input line changed before Enter"},
		"a typed space":       {func(p *duePane) { p.typed += " " }, "input line changed before Enter"},
		"a typed line break":  {func(p *duePane) { p.typed += "\n" }, "input line changed before Enter"},
		"a typed second line": {func(p *duePane) { p.typed += "\n  |" }, "input line changed before Enter"},
		"never written":       {func(p *duePane) { p.override = composerScreen("") }, "did not show the typed command in time"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newDueRig(t)
			r.svc.TMux.Timeout = 200 * time.Millisecond
			r.row("idle")
			r.pane.onTyped = func() { tc.change(r.pane) }
			result := r.rename("new name")
			r.wantKeys(typePlan)
			r.wantDue("new name", 1)
			got := r.get()
			if result.Sent || got.PendingHarnessName != "" || !strings.Contains(got.PushDueReason, tc.reason) {
				t.Fatalf("sent=%v pending=%q reason=%q", result.Sent, got.PendingHarnessName, got.PushDueReason)
			}
			if !strings.Contains(result.Note, tc.reason) || !strings.Contains(result.Note, "deck will try again") {
				t.Fatalf("note = %q", result.Note)
			}
		})
	}
}

// R538 line 8c: a composer that holds exactly deck's own command from an ended
// attempt gets only the Enter.
func TestPushDueSendsOnlyEnterToItsOwnCommand(t *testing.T) {
	r := newDueRig(t)
	r.row("idle")
	r.pane.onTyped = func() { r.pane.override = permissionScreen }
	r.rename("new name")
	r.pane.override = ""
	r.tick()
	r.wantKeys(typePlan, enterPlan)
	r.wantDue("new name", 2)
	if got := r.get(); got.PendingHarnessName != "new name" || !reflect.DeepEqual(got.SentNames, []string{"new name"}) {
		t.Fatalf("pending %q, sent names %q", got.PendingHarnessName, got.SentNames)
	}
}

// R538 line 10 for Claude: a draft that begins like the placeholder is not an
// empty composer, and a half-typed prompt is neither cleared nor sent.
func TestPushDueNeverTouchesADraft(t *testing.T) {
	for name, draft := range map[string]string{
		"a draft that begins like the placeholder": `Try "harder`,
		"a half-typed prompt":                      "please fix the",
		"the command, typed by the user":           typedOne,
		"a single pipe":                            "|",
		"a box border":                             "│",
	} {
		t.Run(name, func(t *testing.T) {
			r := newDueRig(t)
			r.row("idle")
			r.pane.typed = draft
			result := r.rename("new name")
			r.tick()
			r.tick()
			r.wantKeys()
			r.wantDue("new name", 0)
			if result.Sent || r.pane.typed != draft {
				t.Fatalf("sent=%v composer=%q", result.Sent, r.pane.typed)
			}
			// The draft gone, the placeholder drawn faint is an empty composer.
			r.pane.typed = ""
			r.pane.onScreen = func() {
				r.pane.override = composerScreen("\x1b[7mT\x1b[0;2mry \"fix lint errors\"\x1b[0m")
				r.pane.onTyped = func() { r.pane.override = "" }
			}
			r.tick()
			r.wantKeys(typePlan, enterPlan)
		})
	}
}

// R538 lines 8 and 10: the composer is empty after deck's Enter, so the same
// text there later is the user's draft, however long its echo is outstanding.
// Neither a retry nor a message delivery sends it a key.
func TestPushDueNeverSubmitsAMatchingDraftAfterItsOwnEnter(t *testing.T) {
	r := newDueRig(t)
	r.row("idle")
	if result := r.rename("new name"); !result.Sent {
		t.Fatalf("initial rename was not submitted: %+v", result)
	}
	r.wantKeys(typePlan, enterPlan)
	if r.pane.typed != "" {
		t.Fatalf("fixture: the submitted command did not leave the composer: %q", r.pane.typed)
	}
	r.pane.typed = typedOne
	r.expire()
	r.tick()
	r.wantKeys(typePlan, enterPlan)
	r.wantUntouched(ErrUnsentRename, typePlan, enterPlan)
}

// wantUntouched is that neither a retry nor a message delivery changes the
// draft, which reads like deck's command, or sends a key after those sent
// already. A delivery is refused while a
// name deck sent is outstanding; with none the pane is not read for it.
func (r dueRig) wantUntouched(refusal error, sent ...[]string) {
	r.t.Helper()
	r.tick()
	if err := r.letMessageIn(); !errors.Is(err, refusal) {
		r.t.Fatalf("message: err = %v, want %v", err, refusal)
	}
	r.wantKeys(sent...)
	if r.pane.typed != typedOne {
		r.t.Fatalf("composer = %q, want %q", r.pane.typed, typedOne)
	}
}

// leftover is a row whose rename was typed and got no Enter: a dialog opened.
func leftoverRig(t *testing.T) dueRig {
	t.Helper()
	r := newDueRig(t)
	r.svc.TMux.Timeout = 200 * time.Millisecond
	r.pane.id = "%1"
	r.row("idle")
	// A pass has read the conversation: it holds no name yet.
	r.transcript(userTurn)
	r.tick()
	r.pane.onTyped = func() { r.pane.override = permissionScreen }
	r.rename("new name")
	r.pane.override = ""
	r.wantKeys(typePlan)
	return r
}

// transcript appends records to the row's Claude transcript.
func (r dueRig) transcript(records ...string) {
	r.t.Helper()
	nameRig{t: r.t, svc: r.svc, db: r.db, home: r.home}.write(records...)
}

// submits is the user pressing Enter on the composer, and Claude recording the
// rename it then held.
func (r dueRig) submits(name string) {
	r.t.Helper()
	r.pane.typed = ""
	r.transcript(custom(name), agentName(name))
}

// R538 lines 8 and 10: once deck's command has left the composer, the same text
// typed there again is a draft, whatever is still outstanding.
func TestPushDueNeverSubmitsARetypedLeftover(t *testing.T) {
	// renamedAgain makes a later name due, the old command being a stale one.
	renamedAgain := func(r dueRig) {
		r.status("waiting")
		r.rename("newer")
		r.status("idle")
	}
	// read holds the cases that leave no sent name: the message's pane is not
	// read then.
	read := map[string]bool{"the user submitted it and a pass read that": true}
	for name, since := range map[string]func(dueRig){
		"the user submitted it and a pass read that": func(r dueRig) {
			r.submits("new name")
			r.svc.adoptOnTick(context.Background(), r.get())
		},
		"the user submitted it before a newer rename": func(r dueRig) {
			renamedAgain(r)
			r.submits("new name")
			r.svc.adoptOnTick(context.Background(), r.get())
		},
		"the user renamed inside the agent": func(r dueRig) {
			r.submits("theirs")
			r.svc.adoptOnTick(context.Background(), r.get())
		},
		"a retry saw it replaced": func(r dueRig) {
			r.pane.typed = "please fix the"
			r.tick()
		},
		"a retry found the composer empty and its keys got nowhere": func(r dueRig) {
			renamedAgain(r)
			r.pane.typed, r.pane.err = "", context.DeadlineExceeded
			r.tick()
			r.pane.err = nil
		},
		"another pane has it": func(r dueRig) { r.pane.id = "%2" },
		"the session was launched again": func(r dueRig) {
			r.exec(`UPDATE sessions SET launch_lease_owner = 'other#999'`)
			if r.get().LaunchGeneration == "" {
				r.t.Fatal("fixture: no new generation")
			}
		},
		"a message went in after clearing it": func(r dueRig) {
			if err := r.letMessageIn(); err != nil {
				r.t.Fatal(err)
			}
			r.exec(`UPDATE sessions SET push_due_name = NULL, push_sends = 0`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := leftoverRig(t)
			since(r)
			sent := slices.Clone(r.pane.plans)
			r.pane.typed = typedOne
			refusal := ErrUnsentRename
			if read[name] {
				refusal = nil
			}
			r.wantUntouched(refusal, sent...)
		})
	}
	// Also when no pass has read the submitted name before the message does.
	t.Run("the user submitted it and no pass read that", func(t *testing.T) {
		r := leftoverRig(t)
		r.submits("new name")
		r.pane.typed = typedOne
		if err := r.letMessageIn(); !errors.Is(err, ErrUnsentRename) {
			t.Fatalf("err = %v, want ErrUnsentRename", err)
		}
		r.wantKeys(typePlan)
		if r.pane.typed != typedOne {
			t.Fatalf("composer = %q", r.pane.typed)
		}
	})
}

// R538 line 8: an old name deck sent with its Enter is not cleared for a newer
// rename either.
func TestPushDueNeverClearsADraftOfASubmittedName(t *testing.T) {
	r := newDueRig(t)
	r.row("idle")
	r.rename("new name")
	r.status("waiting")
	r.rename("newer")
	r.status("idle")
	r.pane.typed = typedOne
	r.wantUntouched(ErrUnsentRename, typePlan, enterPlan)
	r.wantDue("newer", 0)
}

// R538 line 8c: what deck did leave keeps its Enter, or is cleared for a newer
// name, when the key that would have taken it away never reached the pane.
func TestPushDueKeepsALeftoverTheKeysDidNotReach(t *testing.T) {
	t.Run("an Enter that could not be sent", func(t *testing.T) {
		r := newDueRig(t)
		r.row("idle")
		// The first read after the typed command comes before its Enter.
		r.pane.onTyped = func() { r.pane.onScreen = func() { r.pane.err = context.DeadlineExceeded } }
		r.rename("new name")
		r.wantKeys(typePlan, enterPlan)
		// The Enter did not get there: the command is still in the composer.
		r.pane.err, r.pane.typed = nil, typedOne
		r.pane.plans = nil
		r.tick()
		r.wantKeys(enterPlan)
	})
	t.Run("a newer name that could not be typed", func(t *testing.T) {
		r := leftoverRig(t)
		r.status("waiting")
		r.rename("newer")
		r.status("idle")
		r.pane.err = context.DeadlineExceeded
		r.tick()
		// No key got there: the old command is still in the composer.
		r.pane.err, r.pane.typed = nil, typedOne
		r.pane.plans = nil
		r.tick()
		r.wantKeys([]string{"\x15", "/rename newer"}, enterPlan)
	})
}

// R538 lines 8 and 10: deck proves its own leftover by the pane having had no
// input from a person since it typed. The same text, cleared and typed again
// between two looks of deck's, is that person's draft, and so is one they
// edited and restored.
func TestPushDueNeverSubmitsWhatAPersonMayHaveTyped(t *testing.T) {
	for name, since := range map[string]func(dueRig){
		"cleared and typed again": func(r dueRig) {
			r.pane.person("")
			r.pane.person(typedOne)
		},
		"cleared and pasted in the second deck typed": func(r dueRig) {
			r.pane.input, r.pane.typed = r.get().LeftCommand.TypedAt, typedOne
		},
		"extended and cut back": func(r dueRig) {
			r.pane.person(typedOne + " and mine")
			r.pane.person(typedOne)
		},
		"extended, seen by a retry and cut back": func(r dueRig) {
			r.pane.typed = typedOne + " and mine"
			r.tick()
			r.pane.typed = typedOne
		},
		"a clock that went back": func(r dueRig) {
			r.pane.input, r.pane.typed = -1, typedOne
		},
		"an input time that cannot be read": func(r dueRig) { r.pane.noClock = context.DeadlineExceeded },
	} {
		for due, change := range map[string]func(dueRig){
			"the same name": func(dueRig) {},
			"a newer name":  func(r dueRig) { r.status("waiting"); r.rename("newer"); r.status("idle") },
		} {
			t.Run(name+", due "+due, func(t *testing.T) {
				r := leftoverRig(t)
				change(r)
				since(r)
				r.tick()
				r.wantUntouched(ErrUnsentRename, typePlan)
				if reason := r.get().PushDueReason; !strings.Contains(reason, "unsent text") {
					t.Fatalf("reason = %q", reason)
				}
				// Once the person has sent it or cleared it, the due name goes in.
				r.pane.noClock = nil
				r.pane.person("")
				r.tick()
				if n := len(r.pane.plans); n != 3 {
					t.Fatalf("the due name was not typed after the draft went: %q", r.pane.plans)
				}
			})
		}
	}
	t.Run("while the attempt still waited for its command", func(t *testing.T) {
		r := newDueRig(t)
		r.row("idle")
		r.pane.onTyped = func() { r.pane.typed += " and mine" }
		r.rename("new name")
		r.pane.typed = typedOne
		r.wantUntouched(ErrUnsentRename, typePlan)
	})
	t.Run("while a message waits for the pane to clear", func(t *testing.T) {
		r := leftoverRig(t)
		r.pane.override = permissionScreen
		r.svc.Pause = func(context.Context, time.Duration) error {
			r.pane.override = ""
			r.pane.person(typedOne)
			return nil
		}
		r.wantUntouched(ErrUnsentRename, typePlan)
	})
	t.Run("a message waits at a dialog that may hide the command", func(t *testing.T) {
		r := leftoverRig(t)
		r.pane.person(typedOne)
		r.pane.override = permissionScreen
		r.wantUntouched(ErrUnsentRename, typePlan)
	})
	// A person who typed before deck did has no part in what deck left.
	t.Run("input from before deck typed changes nothing", func(t *testing.T) {
		r := newDueRig(t)
		r.row("idle")
		r.pane.person("")
		r.pane.now++
		r.pane.onTyped = func() { r.pane.override = permissionScreen }
		r.rename("new name")
		r.pane.override = ""
		r.tick()
		r.wantKeys(typePlan, enterPlan)
	})
}

// The agent reporting the name ends the due push.
func TestPushDueEndsWhenTheAgentReportsTheName(t *testing.T) {
	r := newDueRig(t)
	r.row("idle")
	r.rename("new name")
	if _, err := r.svc.AdoptNameWith(context.Background(), "row-a", NameHint{SessionTitle: "new name"}); err != nil {
		t.Fatal(err)
	}
	r.wantDue("", 0)
	if got := r.get(); got.PendingHarnessName != "" || got.Name != "new name" {
		t.Fatalf("pending %q name %q", got.PendingHarnessName, got.Name)
	}
}

// composerLoop is a pane that looks like Claude's composer: the tty echoes what
// is typed after the prompt, Ctrl-U empties the line, and every submitted line
// is appended to the file named by $1.
const composerLoop = `printf '> '; while IFS= read -r line; do printf '%s\n' "$line" >> "$1"; printf '> '; done`

// livePane starts the row's tmux session with composerLoop and returns the
// file of its submitted lines.
func (r dueRig) livePane(session store.Session) string {
	r.t.Helper()
	log := filepath.Join(r.t.TempDir(), "submitted")
	if _, err := r.svc.TMux.Create(context.Background(), tmux.Launch{
		Slug: session.Slug, CWD: session.CWD, Command: []string{"sh", "-c", composerLoop, "sh", log},
	}); err != nil {
		r.t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		screen, err := (tmuxPanePort{r.svc}).Screen(context.Background(), session.Slug)
		if err == nil && (agent.Claude{}).PromptReady(screen) {
			return log
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("the pane never showed its prompt: %q %v", screen, err)
		}
	}
}

func awaitLines(t *testing.T, path string, want ...string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		body, _ := os.ReadFile(path)
		if got := strings.Split(strings.TrimSuffix(string(body), "\n"), "\n"); reflect.DeepEqual(got, want) {
			return
		} else if time.Now().After(deadline) {
			t.Fatalf("submitted lines = %q, want %q", got, want)
		}
	}
}

// R538 for Claude, on a real pane: a rename refused while the row is waiting
// arrives after the answer, by the running deck's tick and not by a hook's
// pass.
func TestPushDueArrivesAfterTheAnswer(t *testing.T) {
	r := newDueRig(t)
	r.svc.NamePane, r.svc.Pause = nil, nil
	log := r.livePane(r.row("waiting"))
	if result := r.rename("new name"); result.Sent {
		t.Fatal("sent to a waiting row")
	}
	ctx := context.Background()
	if err := r.svc.ReconcileWithProbes(ctx, time.Hour); err != nil {
		t.Fatal(err)
	}
	r.status("idle")
	if err := r.svc.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	r.wantDue("new name", 0)
	if err := r.svc.ReconcileWithProbes(ctx, time.Hour); err != nil {
		t.Fatal(err)
	}
	awaitLines(t, log, typedOne)
	r.wantDue("new name", 1)
}

const (
	sendHelperSocket = "DECK_TEST_SEND_SOCKET"
	sendHelperHome   = "DECK_TEST_SEND_HOME"
)

// TestPushDueSendHelper is the second process of the test below: it delivers a
// message the way `-ctl send` does. It does nothing in an ordinary run.
func TestPushDueSendHelper(t *testing.T) {
	home := os.Getenv(sendHelperHome)
	if home == "" {
		return
	}
	db := openTestStore(t, home)
	svc, _, _, _ := newAgentTestService(t, nil, "send-helper")
	svc.Store, svc.TMux = db, tmux.Client{Socket: os.Getenv(sendHelperSocket)}
	if err := os.WriteFile(filepath.Join(home, "sending"), nil, 0o600); err != nil { //nolint:gosec // G703: the directory the parent test passed to this helper
		t.Fatal(err)
	}
	session := mustGet(t, db, "row-a")
	if err := svc.TypeMessage(context.Background(), session, "hello from send", SendChecks{}); err != nil {
		t.Fatal(err)
	}
}

// R538 line 7c: a push and a message delivered by another process to the same
// pane do not mix: the message waits for the attempt.
func TestPushDueAndASendFromAnotherProcessDoNotMix(t *testing.T) {
	r := newDueRig(t)
	r.svc.NamePane, r.svc.Pause = nil, nil
	session := r.row("idle")
	log := r.livePane(session)
	var path string
	if err := r.db.DB().QueryRow(`SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&path); err != nil {
		t.Fatal(err)
	}
	home := filepath.Dir(path)
	helper := exec.Command(os.Args[0], "-test.run=^TestPushDueSendHelper$", "-test.v") //nolint:gosec // G702: this test binary, run again as the second process
	helper.Env = append(os.Environ(), sendHelperHome+"="+home, sendHelperSocket+"="+r.svc.TMux.Socket)
	var out strings.Builder
	helper.Stdout, helper.Stderr = &out, &out
	// The send starts between the typed command and its Enter.
	r.svc.NamePane = &pausingPane{PanePort: tmuxPanePort{r.svc}, afterText: func() {
		if err := helper.Start(); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(filepath.Join(home, "sending")); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the sending process never started")
			}
		}
		// Long enough for a send that does not wait to type.
		time.Sleep(time.Second)
	}}
	if result := r.rename("new name"); !result.Sent {
		t.Fatalf("not sent: %q", result.Note)
	}
	if err := helper.Wait(); err != nil {
		t.Fatalf("send: %v\n%s", err, out.String())
	}
	// The loop does not read a bracketed paste, so its markers are on the line.
	awaitLines(t, log, typedOne, "\x1b[200~hello from send\x1b[201~")
}

// letMessageIn does what a delivery does before it types: the pane is then the
// message's, and the composer as the message would find it.
func (r dueRig) letMessageIn() error {
	r.t.Helper()
	release, err := r.svc.holdPaneForMessage(context.Background(), "row-a", false)
	release()
	return err
}

var clearPlan = []string{"\x15"}

// R538 line 7c: a message never joins the command an ended attempt left in the
// composer, whatever became of its push since, and touches no draft.
func TestMessageNeverJoinsALeftoverRename(t *testing.T) {
	leave := func(t *testing.T, change func(*duePane)) dueRig {
		r := newDueRig(t)
		r.svc.TMux.Timeout = 200 * time.Millisecond
		r.row("idle")
		r.pane.onTyped = func() { change(r.pane) }
		if result := r.rename("new name"); result.Sent {
			t.Fatal("the attempt sent its Enter")
		}
		r.wantKeys(typePlan)
		return r
	}
	dialog := func(p *duePane) { p.override = permissionScreen }

	for name, since := range map[string]func(dueRig){
		"still due":          func(dueRig) {},
		"given up":           func(r dueRig) { r.exec(`UPDATE sessions SET push_sends = 3`) },
		"dropped":            func(r dueRig) { r.exec(`UPDATE sessions SET push_due_name = NULL, push_sends = 0`) },
		"replaced by newer":  func(r dueRig) { r.status("waiting"); r.rename("newer"); r.status("idle") },
		"its deck had died":  func(r dueRig) { r.exec(`UPDATE sessions SET pending_harness_name = 'new name'`) },
		"cleared in 2 steps": func(r dueRig) { r.pane.wrapped = true },
	} {
		t.Run("cleared when "+name, func(t *testing.T) {
			r := leave(t, dialog)
			r.pane.override = ""
			since(r)
			if err := r.letMessageIn(); err != nil {
				t.Fatal(err)
			}
			if r.pane.typed != "" || !reflect.DeepEqual(r.pane.plans[1], clearPlan) {
				t.Fatalf("composer = %q after keys %q", r.pane.typed, r.pane.plans)
			}
		})
	}
	t.Run("a push still due arrives after the message", func(t *testing.T) {
		r := leave(t, dialog)
		r.pane.override = ""
		if err := r.letMessageIn(); err != nil {
			t.Fatal(err)
		}
		r.tick()
		r.wantKeys(typePlan, clearPlan, typePlan, enterPlan)
	})
	t.Run("a command not drawn yet is cleared unseen", func(t *testing.T) {
		r := leave(t, func(p *duePane) { p.override = composerScreen("") })
		if err := r.letMessageIn(); err != nil {
			t.Fatal(err)
		}
		if r.pane.typed != "" {
			t.Fatalf("composer = %q", r.pane.typed)
		}
	})
	for name, change := range map[string]func(*duePane){
		"a dialog hides it":        dialog,
		"the user typed after it":  func(p *duePane) { p.typed += " and mine" },
		"the user edited it":       func(p *duePane) { p.typed = "/rename new" },
		"the user typed before it": func(p *duePane) { p.typed = "and " + p.typed },
	} {
		t.Run("refused when "+name, func(t *testing.T) {
			r := leave(t, dialog)
			r.pane.override = ""
			change(r.pane)
			held := r.pane.typed
			if err := r.letMessageIn(); !errors.Is(err, ErrUnsentRename) {
				t.Fatalf("err = %v, want ErrUnsentRename", err)
			}
			r.wantKeys(typePlan)
			if r.pane.typed != held {
				t.Fatalf("composer = %q, want %q", r.pane.typed, held)
			}
			if locked, err := r.db.LockPane(context.Background(), "row-a", "next", 1, 2); err != nil || !locked {
				t.Fatalf("the refused message kept the pane: %v %v", locked, err)
			}
		})
	}
	t.Run("refused when the command is not among the sent names", func(t *testing.T) {
		r := leave(t, dialog)
		r.pane.override = ""
		r.exec(`UPDATE sessions SET sent_names = '', push_sends = 0`)
		if err := r.letMessageIn(); !errors.Is(err, ErrUnsentRename) {
			t.Fatalf("err = %v, want ErrUnsentRename", err)
		}
		r.wantKeys(typePlan)
	})
	t.Run("a row deck typed nothing into gets no key", func(t *testing.T) {
		for _, draft := range []string{"", "please fix the"} {
			r := newDueRig(t)
			r.row("idle")
			r.pane.typed = draft
			if err := r.letMessageIn(); err != nil {
				t.Fatal(err)
			}
			r.wantKeys()
		}
	})
	t.Run("a pane that cannot be read takes no message", func(t *testing.T) {
		r := leave(t, dialog)
		r.svc.NamePane = nil
		if err := r.letMessageIn(); err == nil {
			t.Fatal("no error for a session with no pane")
		}
	})
}

// R538 line 7c on a real pane: an attempt that ended at a dialog left its
// command in the composer, and a message sent after it arrives on its own.
func TestPushDueMessageAfterAnEndedAttemptArrivesAlone(t *testing.T) {
	r := newDueRig(t)
	r.svc.Pause = nil
	session := r.row("idle")
	log := r.livePane(session)
	pinned, err := (tmuxPanePort{r.svc}).Pin(context.Background(), session.Slug)
	if err != nil {
		t.Fatal(err)
	}
	r.svc.NamePane = &dialogPane{pinnedPane: pinned.(pinnedPane)}
	nextSecond(t, pinned)
	if result := r.rename("new name"); result.Sent {
		t.Fatal("the attempt sent its Enter")
	}
	r.svc.NamePane = nil
	if err := r.svc.TypeMessage(context.Background(), session, "hello from send", SendChecks{}); err != nil {
		t.Fatal(err)
	}
	awaitLines(t, log, "\x1b[200~hello from send\x1b[201~")
	r.tick()
	awaitLines(t, log, "\x1b[200~hello from send\x1b[201~", typedOne)
}

// nextSecond waits until the pane's last input, attaching included, lies in an
// earlier second: only then can deck tell that nobody typed after it.
func nextSecond(t *testing.T, port PanePort) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		input, now, err := port.(inputReader).LastInput(context.Background())
		if err == nil && input.Last < now {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("last input %d, now %d: %v", input.Last, now, err)
		}
	}
}

// R538 lines 8 and 10 on a real pane: a command deck left there gets its Enter
// when nobody touched the pane, and no key once somebody at an attached terminal
// cleared it and typed the same text again.
func TestPushDueTellsItsLeftoverFromTheSameTextTypedAgain(t *testing.T) {
	for _, retyped := range []bool{false, true} {
		t.Run(map[bool]string{false: "left alone", true: "typed again"}[retyped], func(t *testing.T) {
			r := newDueRig(t)
			r.svc.Pause = nil
			session := r.row("idle")
			log := r.livePane(session)
			keyboard := attachKeyboard(t, r.svc.TMux.Socket, session.Slug)
			pinned := r.leaveOnLivePane(session)
			if !retyped {
				r.tick()
				awaitLines(t, log, typedOne)
				return
			}
			left := r.get().LeftCommand
			// The keys arrive one by one, so the clearing is seen before the text is
			// there again.
			keyboard("\x15")
			awaitComposer(t, pinned, "")
			keyboard(typedOne)
			awaitComposer(t, pinned, typedOne)
			if input, _, err := pinned.(inputReader).LastInput(context.Background()); err != nil || left.Untouched(input.Last, input.Record) {
				t.Fatalf("the typed keys do not count: input %+v, left %+v, %v", input, left, err)
			}
			r.tick()
			r.tick()
			if err := r.letMessageIn(); !errors.Is(err, ErrUnsentRename) {
				t.Fatalf("message: %v, want ErrUnsentRename", err)
			}
			awaitComposer(t, pinned, typedOne)
			r.wantDue("new name", 1)
			if body, err := os.ReadFile(log); err == nil {
				t.Fatalf("submitted %q", body)
			}
		})
	}
}

// R538 lines 8 and 10 on a real pane: tmux keeps no trace of a window that was
// shown in another session and is gone from it again, nor of the keys pressed in a
// session that has ended. A draft typed there is still not deck's. A session that
// nobody was attached to takes nothing from what deck left.
func TestPushDueNeverSubmitsADraftTypedWhereTheWindowIsNotAnyMore(t *testing.T) {
	const alias = "=deck_alias"
	for name, tc := range map[string]struct {
		show, hide []string
		untouched  bool
	}{
		"linked and unlinked": {
			show: []string{"link-window", "-s", "WINDOW", "-t", alias + ":9"},
			hide: []string{"unlink-window", "-t", alias + ":9"},
		},
		"linked, and the session killed": {
			show: []string{"link-window", "-s", "WINDOW", "-t", alias + ":9"},
			hide: []string{"kill-session", "-t", alias},
		},
		"the window swapped there and back": {
			show: []string{"swap-window", "-d", "-s", "WINDOW", "-t", alias + ":9"},
			hide: []string{"swap-window", "-d", "-s", "WINDOW", "-t", "HOME"},
		},
		"the pane swapped there and back": {
			show: []string{"swap-pane", "-d", "-s", "PANE", "-t", alias + ":9.0"},
			hide: []string{"swap-pane", "-d", "-s", "PANE", "-t", "HOME"},
		},
		"nobody attached": {untouched: true},
	} {
		t.Run(name, func(t *testing.T) {
			r := newDueRig(t)
			r.svc.Pause = nil
			session := r.row("idle")
			log := r.livePane(session)
			pinned := r.leaveOnLivePane(session)
			home := r.tmux("list-panes", "-t", "=deck_"+session.Slug+":", "-F", "#{session_name}:#{window_index}.#{pane_index}")
			window := r.tmux("list-panes", "-t", "=deck_"+session.Slug+":", "-F", "#{window_id}")
			run := func(args []string) {
				argv := slices.Clone(args)
				for i, arg := range argv {
					argv[i] = strings.NewReplacer("WINDOW", window, "PANE", paneID(pinned), "HOME", home).Replace(arg)
				}
				r.tmux(argv...)
			}
			r.tmux("new-session", "-d", "-s", "deck_alias", "cat")
			if tc.untouched {
				r.tick()
				awaitLines(t, log, typedOne)
				return
			}
			r.tmux("new-window", "-d", "-t", alias+":9", "cat")
			if tc.show[0] == "link-window" {
				r.tmux("kill-window", "-t", alias+":9")
			}
			run(tc.show)
			r.tmux("select-window", "-t", alias+":9")
			keyboard := attachKeyboard(t, r.svc.TMux.Socket, "alias")
			keyboard("\x15")
			awaitComposer(t, pinned, "")
			keyboard(typedOne)
			awaitComposer(t, pinned, typedOne)
			run(tc.hide)
			awaitComposer(t, pinned, typedOne)
			r.tick()
			r.tick()
			// A refused message waits for the whole time of one send: once is enough.
			if name == "linked and unlinked" {
				if err := r.letMessageIn(); !errors.Is(err, ErrUnsentRename) {
					t.Fatalf("message: %v, want ErrUnsentRename", err)
				}
			}
			awaitComposer(t, pinned, typedOne)
			r.wantDue("new name", 1)
			if body, err := os.ReadFile(log); err == nil {
				t.Fatalf("submitted %q", body)
			}
		})
	}
}

// leaveOnLivePane has a rename end at a dialog, its command left in the
// composer of the row's tmux pane, and returns that pane.
func (r *dueRig) leaveOnLivePane(session store.Session) PanePort {
	r.t.Helper()
	pinned, err := (tmuxPanePort{r.svc}).Pin(context.Background(), session.Slug)
	if err != nil {
		r.t.Fatal(err)
	}
	nextSecond(r.t, pinned)
	r.svc.NamePane = &dialogPane{pinnedPane: pinned.(pinnedPane)}
	if result := r.rename("new name"); result.Sent {
		r.t.Fatal("the attempt sent its Enter")
	}
	r.svc.NamePane = nil
	return pinned
}

// tmux runs a command on the rig's private server.
func (r dueRig) tmux(args ...string) string {
	r.t.Helper()
	out, err := exec.Command("tmux", append([]string{"-L", r.svc.TMux.Socket}, args...)...).CombinedOutput()
	if err != nil {
		r.t.Fatalf("tmux %q: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// attachKeyboard attaches a tmux client to the session and returns what types
// at its terminal.
func attachKeyboard(t *testing.T, socket, slug string) func(string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, "tmux", "-L", socket, "attach-session", "-t", "=deck_"+slug)
	cmd.Env = append(os.Environ(), "TERM=xterm-256color")
	terminal, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 24, Cols: 80})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = terminal.Close() })
	go func() { _, _ = io.Copy(io.Discard, terminal) }()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		out, err := exec.CommandContext(ctx, "tmux", "-L", socket, "list-clients", "-F", "#{client_session}").Output()
		if err == nil && strings.TrimSpace(string(out)) == "deck_"+slug {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no client attached: %q %v", out, err)
		}
	}
	return func(keys string) {
		if _, err := terminal.WriteString(keys); err != nil {
			t.Fatal(err)
		}
	}
}

// awaitComposer waits until the pane's composer holds exactly text.
func awaitComposer(t *testing.T, port PanePort, text string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		screen, err := port.Screen(context.Background(), "")
		lines, ok := agent.ReadComposer(agent.Claude{}, screen, paneWidth(port))
		want := agent.ComposerCommand
		if text == "" {
			want = agent.ComposerEmpty
		}
		if err == nil && ok && agent.ComposerHolds(lines, text) == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("composer = %q %v, want %q", lines, err, text)
		}
	}
}

// dialogPane shows a dialog from the first keys on.
type dialogPane struct {
	pinnedPane
	typed bool
}

func (p *dialogPane) Screen(ctx context.Context, slug string) (string, error) {
	if p.typed {
		return permissionScreen, nil
	}
	return p.pinnedPane.Screen(ctx, slug)
}

func (p *dialogPane) SendPlan(ctx context.Context, slug string, plan []string) error {
	p.typed = true
	return p.pinnedPane.SendPlan(ctx, slug, plan)
}

// openTestStore opens the store another test process made under home.
func openTestStore(t *testing.T, home string) *store.Store {
	t.Helper()
	db, err := store.Open(config.Paths{Home: home, LogDir: filepath.Join(home, "log"), StateDB: filepath.Join(home, "state.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// pausingPane acts once, right after the first keys.
type pausingPane struct {
	PanePort
	afterText func()
}

func (p *pausingPane) SendPlan(ctx context.Context, slug string, plan []string) error {
	err := p.PanePort.SendPlan(ctx, slug, plan)
	if hook := p.afterText; hook != nil {
		p.afterText = nil
		hook()
	}
	return err
}
