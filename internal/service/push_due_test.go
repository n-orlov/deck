package service

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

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
}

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
}

// newDueRig is the real Claude adapter over a fake pane and an empty home.
func newDueRig(t *testing.T) dueRig {
	t.Helper()
	isolateAgentHome(t)
	svc, db, _, _ := newAgentTestService(t, nil, "due")
	pane := &duePane{}
	svc.NamePane = pane
	svc.Pause = func(context.Context, time.Duration) error { return nil }
	return dueRig{t: t, svc: svc, db: db, pane: pane}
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
		"a dialog":      {func(p *duePane) { p.override = permissionScreen }, "dialog appeared before Enter"},
		"another line":  {func(p *duePane) { p.typed += " and mine" }, "input line changed before Enter"},
		"never written": {func(p *duePane) { p.override = composerScreen("") }, "did not show the typed command in time"},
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
	if err := svc.TypeMessage(context.Background(), session, "hello from send"); err != nil {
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
