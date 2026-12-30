package service

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/hookrecv"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/testexec"
)

// lostRow is a stopped Claude session whose used conversation has no
// transcript, on its own tmux server.
type lostRow struct {
	t                     *testing.T
	svc                   Service
	db                    *store.Store
	id, slug, socket      string
	home, cwd, stateDB    string
	conversation, tmuxBin string
}

func newLostRow(t *testing.T, used bool) *lostRow {
	t.Helper()
	r := &lostRow{t: t, home: isolateAgentHome(t), cwd: t.TempDir()}
	bin := t.TempDir()
	if err := testexec.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nsleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	tmuxBin, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	r.tmuxBin = tmuxBin
	r.svc, r.db, _, r.socket = newAgentTestService(t, nil, "lost-row")
	r.stateDB = filepath.Join(r.svc.DeckHome, "state.db")
	ctx := context.Background()
	created, err := r.svc.CreateAgent(ctx, AgentCreateInput{Name: "lost", CWD: r.cwd, Agent: "claude", PermissionProfile: "safe"})
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}
	r.id, r.slug, r.conversation = created.ID, created.Slug, created.ConversationID
	if err := r.svc.TMux.Kill(ctx, created.Slug); err != nil {
		t.Fatalf("kill original pane: %v", err)
	}
	stopSession(t, r.db, created.ID)
	if used {
		if err := r.db.MarkConversationUsed(ctx, r.id, r.conversation); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func (r *lostRow) row() store.Session {
	r.t.Helper()
	session, err := r.db.GetSession(context.Background(), r.id)
	if err != nil {
		r.t.Fatal(err)
	}
	return session
}

// startCommand is the running pane's command line, or "" with no pane.
func (r *lostRow) startCommand() string {
	out, err := exec.Command(r.tmuxBin, "-L", r.socket, "list-panes", "-t", "=deck_"+r.slug+":", "-F", "#{pane_start_command}").Output()
	if err != nil {
		return ""
	}
	return string(out)
}

func (r *lostRow) wantStarted(flag string) {
	r.t.Helper()
	command := r.startCommand()
	other := map[string]string{"--resume": "--session-id", "--session-id": "--resume"}[flag]
	if !strings.Contains(command, flag) || strings.Contains(command, other) {
		r.t.Fatalf("pane command = %q, want %s and no %s", command, flag, other)
	}
}

func (r *lostRow) lostEvents() int {
	r.t.Helper()
	events, err := r.db.ListEvents(context.Background(), 1000)
	if err != nil {
		r.t.Fatal(err)
	}
	n := 0
	for _, event := range events {
		if event.SessionID == r.id && event.Kind == store.ConversationLostEvent {
			n++
		}
	}
	return n
}

// refused resumes with no yes and returns the refusal, having launched nothing.
func (r *lostRow) refused(ctx context.Context) *ConversationLostError {
	r.t.Helper()
	before := r.row()
	_, outcome, err := r.svc.Resume(ctx, r.id)
	var lost *ConversationLostError
	if !errors.As(err, &lost) || !errors.Is(err, ErrConversationLost) || outcome != ResumeNotLeasable {
		r.t.Fatalf("resume = (%v, %v), want ResumeNotLeasable and a lost conversation", outcome, err)
	}
	after := r.row()
	if after.Status != before.Status || after.LaunchGeneration != before.LaunchGeneration || r.startCommand() != "" {
		r.t.Fatalf("a refused resume launched or changed the row: %+v, pane %q", after, r.startCommand())
	}
	return lost
}

func yes(lost *ConversationLostError) (context.Context, *BlankConsent) {
	consent := &BlankConsent{Checked: lost.Decision}
	return WithBlankConsent(context.Background(), consent), consent
}

func (r *lostRow) resume(ctx context.Context) {
	r.t.Helper()
	if _, outcome, err := r.svc.Resume(ctx, r.id); err != nil || outcome != ResumeStarted {
		r.t.Fatalf("resume = (%v, %v), want ResumeStarted", outcome, err)
	}
}

func (r *lostRow) stop() {
	r.t.Helper()
	if err := r.svc.TMux.Kill(context.Background(), r.slug); err != nil {
		r.t.Fatal(err)
	}
	stopSession(r.t, r.db, r.id)
}

// R543 line 4: a blank start keeps the id, counts it unused until a message
// of the new launch, writes one event, and is not asked about twice.
func TestBlankStartKeepsTheIDUnusedAndSaysOnceThatTheConversationWasLost(t *testing.T) {
	r := newLostRow(t, true)
	ctx, consent := yes(r.refused(context.Background()))
	r.resume(ctx)
	r.wantStarted("--session-id")
	row := r.row()
	if !consent.Started || row.ConversationID != r.conversation || row.ConversationUsed || r.lostEvents() != 1 {
		t.Fatalf("started=%v id=%q used=%v events=%d, want a blank start of %q, unused, one event",
			consent.Started, row.ConversationID, row.ConversationUsed, r.lostEvents(), r.conversation)
	}
	r.stop()
	r.resume(context.Background())
	if r.lostEvents() != 1 {
		t.Fatalf("events = %d after a second relaunch, want 1", r.lostEvents())
	}
}

const hookDuringLaunchEnv = "TEST_HOOK_DURING_LAUNCH_DB"

// TestHookDuringLaunchHelper is not a test: the tmux wrapper below runs it as
// the hook process of the pane it has just created.
func TestHookDuringLaunchHelper(t *testing.T) {
	path := os.Getenv(hookDuringLaunchEnv)
	if path == "" {
		t.Skip("runs only as the hook process of another test")
	}
	db, err := store.OpenPath(filepath.Dir(path), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	payload := `{"hook_event_name":"UserPromptSubmit","session_id":"` + os.Getenv("TEST_HOOK_CONVERSATION") + `"}`
	id := os.Getenv("TEST_HOOK_ROW")
	session, err := db.GetSession(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hookrecv.Receive(context.Background(), db, []byte(payload), id, session.LaunchGeneration, session.StatusAt+1); err != nil {
		t.Fatal(err)
	}
}

// wrapTMux puts a shell script in tmux's place; body uses $real for tmux.
func (r *lostRow) wrapTMux(body string) {
	r.t.Helper()
	path := filepath.Join(r.t.TempDir(), "tmux-wrapper")
	if err := testexec.WriteFile(path, []byte("#!/bin/sh\nreal='"+r.tmuxBin+"'\n"+body), 0o755); err != nil {
		r.t.Fatal(err)
	}
	r.svc.TMux.Binary = path
}

// R543 line 4: a message that arrives while the launch is still being recorded
// counts, so the conversation of the blank start is used.
func TestMessageDuringTheRecordingOfABlankStartCounts(t *testing.T) {
	r := newLostRow(t, true)
	ctx, _ := yes(r.refused(context.Background()))
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "helper.log")
	r.wrapTMux(`"$real" "$@"
status=$?
case " $* " in *" new-session "*)
	` + hookDuringLaunchEnv + `='` + r.stateDB + `' TEST_HOOK_ROW='` + r.id + `' TEST_HOOK_CONVERSATION='` + r.conversation + `' \
		'` + self + `' -test.run='^TestHookDuringLaunchHelper$' -test.v >'` + log + `' 2>&1 ;;
esac
exit $status
`)
	r.resume(ctx)
	out, err := os.ReadFile(log)
	if err != nil || !strings.Contains(string(out), "--- PASS: TestHookDuringLaunchHelper") {
		t.Fatalf("the hook did not run during the launch: %v\n%s", err, out)
	}
	if row := r.row(); !row.ConversationUsed || r.lostEvents() != 1 {
		t.Fatalf("used=%v events=%d, want used (the message counts) and one event", row.ConversationUsed, r.lostEvents())
	}
}

// R543 line 4: a blank start that fails changes neither the used mark nor the
// events.
func TestFailedBlankStartChangesNeitherTheMarkNorTheEvents(t *testing.T) {
	r := newLostRow(t, true)
	ctx, consent := yes(r.refused(context.Background()))
	if err := r.db.SetSessionEnvValue(context.Background(), r.id, "PATH", t.TempDir(), "user", 4); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.svc.Resume(ctx, r.id); err == nil || !strings.Contains(err.Error(), "not found on PATH") {
		t.Fatalf("resume = %v, want the launch to fail", err)
	}
	if row := r.row(); consent.Started || !row.ConversationUsed || r.lostEvents() != 0 || !r.svc.ConversationLost(row) {
		t.Fatalf("started=%v used=%v events=%d, want the conversation still lost and no event", consent.Started, row.ConversationUsed, r.lostEvents())
	}
}

// R543 line 5: a conversation that was never used starts again without a
// question.
func TestNeverUsedConversationStartsAgainWithoutAQuestion(t *testing.T) {
	r := newLostRow(t, false)
	r.resume(context.Background())
	r.wantStarted("--session-id")
	if r.lostEvents() != 0 {
		t.Fatalf("events = %d, want none", r.lostEvents())
	}
}

// R543: a yes holds for the checked conversation id; when the id has changed
// deck decides again and asks about the new one.
func TestYesDoesNotHoldForAnotherConversationID(t *testing.T) {
	r := newLostRow(t, true)
	ctx, consent := yes(r.refused(context.Background()))
	r.becomesOther()
	again := r.refused(ctx)
	if consent.Started || again.Decision.subject.conversationID != otherConversation {
		t.Fatalf("asked about %q, want %q", again.Decision.subject.conversationID, otherConversation)
	}
}

// R543: when the launch generation has changed after the yes, deck decides
// again, and what it finds now is what it does.
func TestChangedLaunchGenerationMakesDeckDecideAgain(t *testing.T) {
	r := newLostRow(t, true)
	ctx, consent := yes(r.refused(context.Background()))
	lease, err := r.db.AcquireLaunchLease(context.Background(), r.id, "another", 0, 4)
	if err != nil || lease.Outcome != store.LaunchLeaseAcquired {
		t.Fatalf("lease = (%+v, %v)", lease, err)
	}
	if _, err := r.db.ReleaseLaunchLease(context.Background(), r.id, lease.HeldBy); err != nil {
		t.Fatal(err)
	}
	stopSession(t, r.db, r.id)
	recordClaudeTranscript(t, r.home, r.cwd, r.conversation)
	r.resume(ctx)
	r.wantStarted("--resume")
	if consent.Started || r.lostEvents() != 0 {
		t.Fatalf("started=%v events=%d, want a resume", consent.Started, r.lostEvents())
	}
}

// R543: when the used state has changed after the yes, deck decides again.
func TestChangedUsedStateMakesDeckDecideAgain(t *testing.T) {
	r := newLostRow(t, true)
	ctx, consent := yes(r.refused(context.Background()))
	// Another deck's blank start of the same id leaves it unused.
	if err := r.db.BeginBlankStart(context.Background(), r.id, r.conversation); err != nil {
		t.Fatal(err)
	}
	if err := r.db.CompleteBlankStart(context.Background(), r.id, r.conversation, 4); err != nil {
		t.Fatal(err)
	}
	recordClaudeTranscript(t, r.home, r.cwd, r.conversation)
	r.resume(ctx)
	r.wantStarted("--resume")
	if consent.Started || r.lostEvents() != 1 {
		t.Fatalf("started=%v events=%d, want a resume and only the other deck's event", consent.Started, r.lostEvents())
	}
}

// R543: resume or blank is decided before the pane is killed. A transcript
// that goes missing after that does not turn the resume into a blank start.
func TestTranscriptMissingAfterTheCheckStillResumes(t *testing.T) {
	r := newLostRow(t, true)
	recordClaudeTranscript(t, r.home, r.cwd, r.conversation)
	r.resume(context.Background())
	transcripts := filepath.Join(r.home, ".claude")
	r.wrapTMux(`case " $* " in *" kill-session "*) rm -rf '` + transcripts + `' ;; esac
exec "$real" "$@"
`)
	if _, outcome, err := r.svc.Restart(context.Background(), r.id); err != nil || outcome != ResumeStarted {
		t.Fatalf("restart = (%v, %v), want ResumeStarted", outcome, err)
	}
	if _, err := os.Stat(transcripts); !os.IsNotExist(err) {
		t.Fatalf("the transcript is still there (%v): the restart killed no pane", err)
	}
	r.wantStarted("--resume")
}

// R543: a locked Qwen conversation is the one asked about, and its blank start
// leaves the locked mark unused.
func TestBlankStartOfALockedQwenConversationClearsItsOwnMark(t *testing.T) {
	r := newUsedRow(t, "qwen")
	ctx := context.Background()
	r.hook("UserPromptSubmit", usedConversationID)
	r.lock()
	if err := r.db.BeginBlankStart(ctx, r.id, usedConversationID); err != nil {
		t.Fatal(err)
	}
	r.want("in flight", true, true)
	if err := r.db.CompleteBlankStart(ctx, r.id, usedConversationID, 4); err != nil {
		t.Fatal(err)
	}
	r.want("after the blank start", false, false)
}

const otherConversation = "0a9b8c7d-6e5f-4d3c-9b2a-1f0e9d8c7b6a"

// becomesOther gives the row another used conversation, which is lost too.
func (r *lostRow) becomesOther() {
	r.t.Helper()
	if err := r.db.SetConversationID(context.Background(), r.id, otherConversation, "user", 4); err != nil {
		r.t.Fatal(err)
	}
	if err := r.db.MarkConversationUsed(context.Background(), r.id, otherConversation); err != nil {
		r.t.Fatal(err)
	}
}

// TestRowBecomesOtherHelper is not a test: the tmux wrapper below runs it as
// the other process that changes the row.
func TestRowBecomesOtherHelper(t *testing.T) {
	path := os.Getenv(hookDuringLaunchEnv)
	if path == "" {
		t.Skip("runs only as the other process of another test")
	}
	db, err := store.OpenPath(filepath.Dir(path), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	(&lostRow{t: t, db: db, id: os.Getenv("TEST_HOOK_ROW")}).becomesOther()
}

// R543: a restart decides again when the conversation id changes while deck
// asks tmux for the pane, and refuses with the pane running and the row as it
// is. It has a yes, but for the conversation the row had before.
func TestRestartDecidesAfterItsLastLookAtThePane(t *testing.T) {
	r, lost := liveLostRow(t)
	pane := r.panePID()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "helper.log")
	r.wrapTMux(`"$real" "$@"
status=$?
case " $* " in *" has-session "*)
	` + hookDuringLaunchEnv + `='` + r.stateDB + `' TEST_HOOK_ROW='` + r.id + `' \
		'` + self + `' -test.run='^TestRowBecomesOtherHelper$' -test.v >'` + log + `' 2>&1 ;;
esac
exit $status
`)
	ctx, _ := yes(lost)
	before := r.row()
	_, outcome, err := r.svc.Restart(ctx, r.id)
	if out, readErr := os.ReadFile(log); readErr != nil || !strings.Contains(string(out), "--- PASS: TestRowBecomesOtherHelper") {
		t.Fatalf("the row did not change during the restart: %v\n%s", readErr, out)
	}
	if !errors.As(err, &lost) || outcome != ResumeNotLeasable || lost.Decision.subject.conversationID != otherConversation {
		t.Fatalf("restart = (%v, %v), want the other conversation asked about", outcome, err)
	}
	after := r.row()
	if after.Status != before.Status || after.LaunchGeneration != before.LaunchGeneration || pane == "" || r.panePID() != pane {
		t.Fatalf("the refused restart left %q (was %q), pane %q (was %q)", after.Status, before.Status, r.panePID(), pane)
	}
}

// panePID is the running pane's process id, or "" with no pane.
func (r *lostRow) panePID() string {
	out, err := exec.Command(r.tmuxBin, "-L", r.socket, "list-panes", "-t", "=deck_"+r.slug+":", "-F", "#{pane_pid}").Output()
	if err != nil {
		return ""
	}
	return string(out)
}

// consentRead is a context that runs then on the n-th read of its consent.
type consentRead struct {
	context.Context
	n    *int
	then func()
}

func (c consentRead) Value(key any) any {
	if key == (blankConsentKey{}) {
		if *c.n--; *c.n == 0 {
			c.then()
		}
	}
	return c.Context.Value(key)
}

// R543: a row that changes between the last look at it and the lease is
// decided again. A resume reads its consent twice before the lease: for the
// decision it was given for, and, after that last look, to see that it holds.
func TestRowChangedRightBeforeTheLeaseMakesDeckDecideAgain(t *testing.T) {
	r := newLostRow(t, true)
	ctx, consent := yes(r.refused(context.Background()))
	reads := 2
	_, outcome, err := r.svc.Resume(consentRead{Context: ctx, n: &reads, then: r.becomesOther}, r.id)
	var lost *ConversationLostError
	if !errors.As(err, &lost) || outcome != ResumeNotLeasable || lost.Decision.subject.conversationID != otherConversation {
		t.Fatalf("resume = (%v, %v), want the other conversation asked about", outcome, err)
	}
	if row := r.row(); consent.Started || row.Status != "stopped" || r.startCommand() != "" {
		t.Fatalf("started=%v, row %q, pane %q; want nothing launched", consent.Started, row.Status, r.startCommand())
	}
}

// liveLostRow is a lostRow whose conversation was used and lost while its pane
// runs, and the refusal of a first restart, which left that pane.
func liveLostRow(t *testing.T) (*lostRow, *ConversationLostError) {
	t.Helper()
	r := newLostRow(t, false)
	r.resume(context.Background())
	if err := r.db.MarkConversationUsed(context.Background(), r.id, r.conversation); err != nil {
		t.Fatal(err)
	}
	pane := r.panePID()
	_, _, err := r.svc.Restart(context.Background(), r.id)
	var lost *ConversationLostError
	if !errors.As(err, &lost) || pane == "" || r.panePID() != pane {
		t.Fatalf("restart = %v, pane %q (was %q); want a lost conversation and the pane running", err, r.panePID(), pane)
	}
	return r, lost
}

// R543: a row whose conversation id changes between the last look of the
// decision and the kill is decided again, with the pane still running. A
// restart reads its consent twice before the kill, the second time after that
// last look.
func TestRowChangedRightBeforeTheKillMakesDeckDecideAgain(t *testing.T) {
	r, lost := liveLostRow(t)
	ctx, consent := yes(lost)
	pane, before, reads := r.panePID(), r.row(), 2
	_, outcome, err := r.svc.Restart(consentRead{Context: ctx, n: &reads, then: r.becomesOther}, r.id)
	if !errors.As(err, &lost) || outcome != ResumeNotLeasable || lost.Decision.subject.conversationID != otherConversation {
		t.Fatalf("restart = (%v, %v), want the other conversation asked about", outcome, err)
	}
	after := r.row()
	if consent.Started || after.Status != before.Status || after.StatusSeq != before.StatusSeq || r.panePID() != pane {
		t.Fatalf("started=%v, row %q (was %q), pane %q (was %q); want nothing killed", consent.Started, after.Status, before.Status, r.panePID(), pane)
	}
}

// R543: the same for the used state and the launch generation. The transcript
// is there by then, so what deck decides now is a resume, and it decides that
// before the kill: each decision of a restart looks at the pane first.
func TestUsedStateOrGenerationChangedRightBeforeTheKillMakesDeckDecideAgain(t *testing.T) {
	for name, change := range map[string]string{
		"used state": "conversation_used = 0",
		"generation": "launch_lease_owner = '1@boot#another'",
	} {
		t.Run(name, func(t *testing.T) {
			r, lost := liveLostRow(t)
			ctx, consent := yes(lost)
			looks := filepath.Join(t.TempDir(), "looks")
			r.wrapTMux(`case " $* " in
*" has-session "*) echo look >>'` + looks + `' ;;
*" kill-session "*) mv '` + looks + `' '` + looks + `.killed' ;;
esac
exec "$real" "$@"
`)
			reads := 2
			_, outcome, err := r.svc.Restart(consentRead{Context: ctx, n: &reads, then: func() {
				if _, err := r.db.DB().Exec(`UPDATE sessions SET `+change+` WHERE id = ?`, r.id); err != nil {
					t.Error(err)
				}
				recordClaudeTranscript(t, r.home, r.cwd, r.conversation)
			}}, r.id)
			if err != nil || outcome != ResumeStarted {
				t.Fatalf("restart = (%v, %v), want ResumeStarted", outcome, err)
			}
			r.wantStarted("--resume")
			if consent.Started || r.lostEvents() != 0 {
				t.Fatalf("started=%v events=%d, want a resume", consent.Started, r.lostEvents())
			}
			if out, err := os.ReadFile(looks + ".killed"); err != nil || strings.Count(string(out), "look") != 2 {
				t.Fatalf("decisions before the kill = %q (%v), want 2", out, err)
			}
		})
	}
}

// R543: a lost conversation is refused before anything that fails the launch
// and puts the row in error, a missing working directory included.
func TestLostConversationIsRefusedBeforeAMissingWorkingDirectory(t *testing.T) {
	r := newLostRow(t, true)
	if err := os.RemoveAll(r.cwd); err != nil {
		t.Fatal(err)
	}
	ctx, consent := yes(r.refused(context.Background()))
	if _, _, err := r.svc.Resume(ctx, r.id); err == nil || !strings.Contains(err.Error(), "is missing or not a directory") {
		t.Fatalf("resume with a yes = %v, want the missing directory", err)
	}
	if row := r.row(); consent.Started || row.Status != "error" || !row.ConversationUsed || r.lostEvents() != 0 {
		t.Fatalf("started=%v status=%q used=%v events=%d, want a failed launch that is still lost", consent.Started, row.Status, row.ConversationUsed, r.lostEvents())
	}
}
