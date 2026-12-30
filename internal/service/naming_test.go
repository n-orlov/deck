package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/hookrecv"
	"github.com/n-orlov/deck/internal/store"
)

// namePane is a ready Claude pane with a title of its own.
type namePane struct {
	sendRecorder
	title string
}

func (p *namePane) PaneTitle(context.Context, string) (string, error) { return p.title, nil }

// nameRig is the real Claude adapter over a transcript under a temporary home.
type nameRig struct {
	t    *testing.T
	svc  Service
	db   *store.Store
	pane *namePane
	home string
}

func newNameRig(t *testing.T) nameRig {
	t.Helper()
	home := isolateAgentHome(t)
	svc, db, _, _ := newAgentTestService(t, nil, "naming")
	pane := &namePane{}
	svc.NamePane = pane
	return nameRig{t: t, svc: svc, db: db, pane: pane, home: home}
}

func (r nameRig) row(name, source string) store.Session {
	r.t.Helper()
	session, err := r.db.CreateSession(context.Background(), store.CreateSessionInput{
		ID: "row-a", Name: name, CWD: r.t.TempDir(), Agent: "claude", CapturedPath: "/bin",
		Status: "idle", StatusSource: "hook", StatusAt: 1, CreatedAt: 1,
		ConversationID: "conv-1", NameSource: source,
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return session
}

func (r nameRig) get() store.Session {
	r.t.Helper()
	return mustGet(r.t, r.db, "row-a")
}

// write appends records to the row's present transcript.
func (r nameRig) write(records ...string) {
	r.t.Helper()
	row := r.get()
	dir := filepath.Join(r.home, ".claude", "projects", strings.ReplaceAll(row.CWD, string(filepath.Separator), "-"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		r.t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(dir, row.ConversationID+".jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	for _, record := range records {
		if _, err := f.WriteString(record + "\n"); err != nil {
			r.t.Fatal(err)
		}
	}
}

func custom(name string) string {
	return fmt.Sprintf(`{"type":"custom-title","customTitle":%q}`, name)
}

func aiTitle(name string) string { return fmt.Sprintf(`{"type":"ai-title","aiTitle":%q}`, name) }

const userTurn = `{"type":"user"}`

// pass is one adoption pass over the row.
func (r nameRig) pass() {
	r.t.Helper()
	if _, err := r.svc.AdoptName(context.Background(), "row-a"); err != nil {
		r.t.Fatal(err)
	}
}

func (r nameRig) deckRename(name string) {
	r.t.Helper()
	if _, _, err := r.svc.RenameAndPush(context.Background(), "row-a", name); err != nil {
		r.t.Fatal(err)
	}
}

func (r nameRig) want(name, source, baseline string, read bool) {
	r.t.Helper()
	got := r.get()
	if got.Name != name || got.NameSource != source || got.NameBaseline != baseline || got.NameBaselineRead != read {
		r.t.Fatalf("name=%q source=%q baseline=%q read=%v; want %q %q %q %v",
			got.Name, got.NameSource, got.NameBaseline, got.NameBaselineRead, name, source, baseline, read)
	}
}

func (r nameRig) events(kind, reason string) int {
	r.t.Helper()
	var n int
	if err := r.db.DB().QueryRow(`SELECT count(*) FROM events WHERE session_id = 'row-a' AND kind = ? AND reason LIKE ?`, kind, reason).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return n
}

// TestRenameInTheAgentRenamesAUserRow: R536's rule. A chosen name that is
// neither the baseline nor a sent name renames a user row, as an explicit
// adoption does, and drops the unconfirmed push.
func TestRenameInTheAgentRenamesAUserRow(t *testing.T) {
	r := newNameRig(t)
	r.row("swift-otter", "user")
	r.write(userTurn)
	r.pass()
	r.want("swift-otter", "user", "", true)
	r.deckRename("deck name")
	r.write(custom("claude name"))
	r.pass()
	r.want("claude name", "user", "claude name", true)
	got := r.get()
	if !got.NameAdopted || got.PendingHarnessName != "" || r.events("renamed", "harness:claude") != 1 {
		t.Fatalf("adopted=%v pending=%q events=%d", got.NameAdopted, got.PendingHarnessName, r.events("renamed", "harness:claude"))
	}
	if r.events("harness_rename_failed", "%") != 0 {
		t.Fatal("a dropped push was reported as failed")
	}
}

// R536 line 1: a chosen name equal to the present name renames nothing; every
// observation becomes the baseline, and none never replaces a name.
func TestNamingLine1EqualNameRenamesNothingAndNoneKeepsTheName(t *testing.T) {
	r := newNameRig(t)
	r.row("swift-otter", "derived")
	r.write(custom("swift-otter"))
	r.pass()
	r.want("swift-otter", "derived", "swift-otter", true)
	if r.events("renamed", "%") != 0 {
		t.Fatal("an equal name was recorded as a rename")
	}
	if _, _, ok := claudeObservation(r); !ok {
		t.Fatal("the transcript was not read")
	}
	// A transcript whose tail holds no chosen name answers none.
	row := r.get()
	if err := os.RemoveAll(filepath.Join(r.home, ".claude")); err != nil {
		t.Fatal(err)
	}
	r.write(userTurn)
	r.pass()
	r.want(row.Name, "derived", "swift-otter", true)
}

// claudeObservation reads the row's observation the way a pass does.
func claudeObservation(r nameRig) (chosen, generated string, observed bool) {
	obs := r.svc.readObservation(context.Background(), r.get(), NameHint{})
	return obs.Chosen, obs.Generated, obs.Observed
}

// R536 line 2: a user row's first observation only sets the baseline.
func TestNamingLine2FirstObservationOfAUserRowOnlySetsTheBaseline(t *testing.T) {
	r := newNameRig(t)
	r.row("deck name", "user")
	r.write(custom("old title"))
	r.pass()
	r.want("deck name", "user", "old title", true)
	r.pass()
	r.want("deck name", "user", "old title", true)
	r.write(custom("newer title"))
	r.pass()
	r.want("newer title", "user", "newer title", true)
}

// R536 line 3: a changed conversation id clears the sent names and the
// baseline, and the next pass reads the new conversation's.
func TestNamingLine3ANewConversationStartsItsOwnBaseline(t *testing.T) {
	ctx := context.Background()
	r := newNameRig(t)
	r.row("deck name", "user")
	r.write(custom("first title"))
	r.pass()
	if err := r.db.AddSentName(ctx, "row-a", "second title"); err != nil {
		t.Fatal(err)
	}
	if err := r.db.SetConversationID(ctx, "row-a", "conv-2", "hook", 5); err != nil {
		t.Fatal(err)
	}
	r.want("deck name", "user", "", false)
	if sent := r.get().SentNames; len(sent) != 0 {
		t.Fatalf("sent names = %q after a new conversation", sent)
	}
	// The new conversation's title differs from the old baseline: it is the
	// first observation, not a rename.
	r.write(custom("second title"))
	r.svc.adoptOnTick(ctx, r.get())
	r.want("deck name", "user", "second title", true)
}

// R536 line 4: a rename in deck reads the agent's chosen name first, so a
// rename typed in the agent a moment earlier is older than deck's.
func TestNamingLine4ADeckRenameReadsTheAgentFirst(t *testing.T) {
	r := newNameRig(t)
	r.row("swift-otter", "user")
	r.write(custom("before"))
	r.pass()
	r.write(custom("typed in claude"))
	r.deckRename("typed in deck")
	r.want("typed in deck", "user", "typed in claude", true)
	r.pass()
	r.want("typed in deck", "user", "typed in claude", true)
}

// R536 line 5: a generated title and a pane title never rename a user row.
func TestNamingLine5AGeneratedTitleNeverRenamesAUserRow(t *testing.T) {
	r := newNameRig(t)
	r.row("deck name", "user")
	r.write(userTurn)
	r.pass()
	r.write(aiTitle("generated"))
	r.pass()
	r.want("deck name", "user", "", true)
	if err := os.RemoveAll(filepath.Join(r.home, ".claude")); err != nil {
		t.Fatal(err)
	}
	r.pane.title = "✳ pane title"
	r.pass()
	r.want("deck name", "user", "", true)
}

// R536 line 6: derived and harness rows adopt as before: a generated title, a
// later one, a pane title, and a chosen one, at the first observation too.
func TestNamingLine6DerivedAndHarnessRowsAdoptAsBefore(t *testing.T) {
	r := newNameRig(t)
	r.row("swift-otter", "derived")
	r.pane.title = "✳ pane title"
	r.pass()
	r.want("pane title", "harness", "", false)
	r.write(aiTitle("generated"))
	r.pass()
	r.want("generated", "harness", "", true)
	r.write(aiTitle("generated again"))
	r.pass()
	r.want("generated again", "harness", "", true)
	r.write(custom("chosen"))
	r.pass()
	r.want("chosen", "user", "chosen", true)
}

// R536: a name the harness puts on a hook is a chosen one, on a user row too.
func TestNamingHookTitleRenamesAUserRow(t *testing.T) {
	r := newNameRig(t)
	r.row("deck name", "user")
	r.write(userTurn)
	r.pass()
	if _, err := r.svc.AdoptNameWith(context.Background(), "row-a", NameHint{SessionTitle: "from the hook"}); err != nil {
		t.Fatal(err)
	}
	r.want("from the hook", "user", "from the hook", true)
}

// renamingReader is Claude whose store is read while a deck rename lands.
type renamingReader struct {
	agent.Claude
	during func()
}

func (a renamingReader) ReadName(agent.NameProbeInput) (string, bool, bool) {
	a.during()
	return "read before the rename", true, true
}

// An observation read before a deck rename and committed after it is dropped:
// it neither renames nor moves the baseline.
func TestNamingObservationReadBeforeADeckRenameIsDropped(t *testing.T) {
	r := newNameRig(t)
	r.row("swift-otter", "derived")
	r.svc.Agents.Register(renamingReader{during: func() {
		if err := r.db.RenameSession(context.Background(), "row-a", "deck name", "user", 9); err != nil {
			t.Fatal(err)
		}
	}})
	r.pass()
	r.want("deck name", "user", "", false)
}

// renameDuringStore lands a deck rename between a hook's row lookup and the
// storing of the hook.
type renameDuringStore struct {
	*store.Store
	t *testing.T
}

func (s renameDuringStore) UpdateSessionStatus(ctx context.Context, in store.StatusUpdateInput) error {
	if err := s.RenameSession(ctx, "row-a", "deck name", "user", 9); err != nil {
		s.t.Fatal(err)
	}
	return s.Store.UpdateSessionStatus(ctx, in)
}

func (r nameRig) hook(db hookrecv.Store, payload string) {
	r.t.Helper()
	if err := r.receive(db, payload, func() {}); err != nil {
		r.t.Fatal(err)
	}
}

// receive stores one hook as `deck _hook` does. moved runs between the lookup
// of the hook's row and the change of its conversation.
func (r nameRig) receive(db hookrecv.Store, payload string, moved func()) error {
	r.t.Helper()
	before := func(h hookrecv.AdoptHint) NameHint {
		return NameHint{TranscriptPath: h.TranscriptPath, SessionTitle: h.SessionTitle, Before: &h.Before}
	}
	origin := hookrecv.Origin{
		SessionID: "row-a",
		Adopt: func(ctx context.Context, id string, h hookrecv.AdoptHint) {
			if _, err := r.svc.AdoptNameWith(ctx, id, before(h)); err != nil {
				r.t.Fatal(err)
			}
		},
		Follow: func(ctx context.Context, id, conversation string, h hookrecv.AdoptHint) (bool, error) {
			moved()
			return r.svc.FollowConversationNamed(ctx, id, conversation, before(h))
		},
	}
	_, err := hookrecv.ReceiveFrom(context.Background(), db, []byte(payload), origin, 200)
	return err
}

// A hook's guard values are those of its row's lookup: a rename that lands
// while the hook is stored drops the name the hook carries.
func TestNamingHookGuardIsTakenAtTheRowLookup(t *testing.T) {
	r := newNameRig(t)
	r.row("swift-otter", "derived")
	r.hook(renameDuringStore{Store: r.db, t: t},
		`{"hook_event_name":"UserPromptSubmit","session_id":"conv-1","session_title":"older title"}`)
	r.want("deck name", "user", "", false)
}

const resumedIntoTwo = `{"hook_event_name":"SessionStart","source":"resume","session_id":"conv-2","session_title":"title of two"}`

// A hook that changes the conversation id commits the id and its name
// together, the name as the first observation of the new conversation.
func TestNamingHookThatChangesTheConversationCommitsItsName(t *testing.T) {
	for _, tc := range []struct{ source, wantName, wantSource string }{
		{"derived", "title of two", "user"},
		{"user", "swift-otter", "user"},
	} {
		t.Run(tc.source, func(t *testing.T) {
			r := newNameRig(t)
			r.row("swift-otter", tc.source)
			r.write(custom("title of one"))
			if tc.source == "user" {
				r.pass()
			}
			r.hook(r.db, resumedIntoTwo)
			r.want(tc.wantName, tc.wantSource, "title of two", true)
			if got := r.get().ConversationID; got != "conv-2" {
				t.Fatalf("conversation = %q", got)
			}
			if r.events("set_conversation_id", "hook") != 1 {
				t.Fatal("the conversation change was not recorded once")
			}
		})
	}
}

// The name of a hook that changes the conversation is dropped when any guard
// value moved after the row's lookup, the baseline alone included. The id still
// changes, and the next pass reads the new conversation's name.
func TestNamingHookThatChangesTheConversationIsGuarded(t *testing.T) {
	for what, move := range map[string]func(r nameRig){
		"baseline": func(r nameRig) {
			r.write(custom("swift-otter"))
			r.pass()
			r.want("swift-otter", "derived", "swift-otter", true)
		},
		"deck rename": func(r nameRig) {
			if err := r.db.RenameSession(context.Background(), "row-a", "deck name", "user", 9); err != nil {
				r.t.Fatal(err)
			}
		},
	} {
		t.Run(what, func(t *testing.T) {
			r := newNameRig(t)
			r.row("swift-otter", "derived")
			r.write(userTurn)
			r.pass()
			var present store.Session
			if err := r.receive(r.db, resumedIntoTwo, func() { move(r); present = r.get() }); err != nil {
				t.Fatal(err)
			}
			r.want(present.Name, present.NameSource, "", false)
			if got := r.get().ConversationID; got != "conv-2" {
				t.Fatalf("conversation = %q", got)
			}
		})
	}
}

// When the name of a hook that changes the conversation cannot be written, the
// id is not written either, and the hook reports it.
func TestNamingHookThatChangesTheConversationCommitsNoHalf(t *testing.T) {
	r := newNameRig(t)
	r.row("swift-otter", "derived")
	if _, err := r.db.DB().Exec(`CREATE TRIGGER no_rename BEFORE INSERT ON events WHEN NEW.kind = 'renamed'
		BEGIN SELECT RAISE(ABORT, 'rename refused'); END`); err != nil {
		t.Fatal(err)
	}
	err := r.receive(r.db, resumedIntoTwo, func() {})
	if err == nil || !strings.Contains(err.Error(), "rename refused") {
		t.Fatalf("err = %v, want the refused rename", err)
	}
	r.want("swift-otter", "derived", "", false)
	if got := r.get().ConversationID; got != "conv-1" || r.events("set_conversation_id", "hook") != 0 {
		t.Fatalf("conversation = %q without its name", got)
	}
}

// A title that makes no slug cannot name a row: it renames nothing, is the
// baseline all the same, and does not hold a hook back from its conversation.
func TestNamingTitleWithoutASlugRenamesNothing(t *testing.T) {
	r := newNameRig(t)
	r.row("swift-otter", "user")
	r.write(userTurn)
	r.pass()
	r.write(custom("計画"))
	r.pass()
	r.want("swift-otter", "user", "計画", true)
	r.hook(r.db, strings.ReplaceAll(resumedIntoTwo, "title of two", "計画"))
	r.want("swift-otter", "user", "計画", true)
	if got := r.get().ConversationID; got != "conv-2" {
		t.Fatalf("conversation = %q", got)
	}
}

// R536 (a): a deck rename and then one in Claude shows the second, whether or
// not deck saw the echo of its own in between.
func TestNamingDeckRenameThenAgentRenameShowsTheSecond(t *testing.T) {
	for _, seen := range []bool{true, false} {
		t.Run(fmt.Sprint("echo seen ", seen), func(t *testing.T) {
			r := newNameRig(t)
			r.row("swift-otter", "derived")
			r.write(userTurn)
			r.deckRename("from deck")
			r.write(custom("from deck"))
			if seen {
				r.pass()
				r.want("from deck", "user", "from deck", true)
			}
			r.write(custom("from claude"))
			r.pass()
			r.want("from claude", "user", "from claude", true)
		})
	}
}

// R536 (b): a rename in Claude and then one in deck keeps deck's name after a
// restart of the agent, whether or not the push ever reached it.
func TestNamingAgentRenameThenDeckRenameSurvivesARestart(t *testing.T) {
	ctx := context.Background()
	stubExecutableOnPath(t, "claude")
	r := newNameRig(t)
	created, err := r.svc.CreateAgent(ctx, AgentCreateInput{Name: "first", CWD: t.TempDir(), Agent: "claude", PermissionProfile: "safe"})
	if err != nil {
		t.Fatal(err)
	}
	if got := mustGet(t, r.db, created.ID).SentNames; !slices.Equal(got, []string{"first"}) {
		t.Fatalf("sent names after the launch = %q", got)
	}
	// The rig's helpers address row-a.
	if _, err := r.db.DB().Exec(`UPDATE events SET session_id = NULL; UPDATE sessions SET id = 'row-a' WHERE id = ?`, created.ID); err != nil {
		t.Fatal(err)
	}
	r.write(custom("first"))
	r.pass()
	r.write(custom("from claude"))
	r.pass()
	r.want("from claude", "user", "from claude", true)
	if err := r.svc.Kill(ctx, r.get()); err != nil {
		t.Fatal(err)
	}
	r.deckRename("from deck")
	if _, _, err := r.svc.Resume(ctx, "row-a"); err != nil {
		t.Fatal(err)
	}
	if got := r.get().SentNames; !slices.Equal(got, []string{"from deck"}) {
		t.Fatalf("sent names after the relaunch = %q", got)
	}
	r.pass()
	r.want("from deck", "user", "from claude", true)
	r.write(custom("from deck"))
	r.pass()
	r.want("from deck", "user", "from deck", true)
}

// R536 (c): two quick deck renames keep the second, in whichever order their
// echoes arrive, also when a pass read the old name before either.
func TestNamingTwoQuickDeckRenamesKeepTheSecond(t *testing.T) {
	for _, echoes := range [][]string{{"one", "two"}, {"two", "one"}} {
		t.Run(strings.Join(echoes, " then "), func(t *testing.T) {
			r := newNameRig(t)
			r.row("swift-otter", "user")
			r.write(custom("zero"))
			r.pass()
			r.deckRename("one")
			r.deckRename("two")
			r.pass()
			for _, echo := range echoes {
				r.write(custom(echo))
				r.pass()
			}
			r.want("two", "user", echoes[1], true)
			if got := r.get(); len(got.SentNames) != 0 || r.events("renamed", "harness:claude") != 0 {
				t.Fatalf("sent=%q harness renames=%d", got.SentNames, r.events("renamed", "harness:claude"))
			}
		})
	}
}

// A name sent twice is expected twice: the first observation uses up one of the
// two, the second the other, and the third is a name a person chose.
func TestNamingNameSentTwiceIsUsedUpOncePerObservation(t *testing.T) {
	r := newNameRig(t)
	r.row("swift-otter", "user")
	r.write(userTurn)
	r.pass()
	for _, name := range []string{"x", "y", "x", "z"} {
		r.deckRename(name)
	}
	for i, left := range [][]string{{"y", "x", "z"}, {"x", "z"}, {"z"}} {
		r.write(custom([]string{"x", "y", "x"}[i]))
		r.pass()
		if got := r.get(); got.Name != "z" || !slices.Equal(got.SentNames, left) {
			t.Fatalf("after echo %d: name=%q sent=%q, want z and %q", i, got.Name, got.SentNames, left)
		}
	}
	r.write(custom("elsewhere"))
	r.pass()
	r.write(custom("x"))
	r.pass()
	r.want("x", "user", "x", true)
}

// The first observation of a sent name uses it up, also when it equals the
// baseline and the echo of an earlier name was never seen. A rename in the
// agent and then back to that name therefore shows both.
func TestNamingFirstObservationUsesUpASentNameEqualToTheBaseline(t *testing.T) {
	r := newNameRig(t)
	r.row("swift-otter", "user")
	r.write(custom("x"))
	r.pass()
	for _, name := range []string{"y", "x", "z"} {
		r.deckRename(name)
	}
	r.write(custom("x"))
	r.pass()
	if got := r.get().SentNames; !slices.Equal(got, []string{"y", "z"}) {
		t.Fatalf("sent names = %q, want x used up", got)
	}
	r.write(custom("elsewhere"))
	r.pass()
	r.want("elsewhere", "user", "elsewhere", true)
	r.write(custom("x"))
	r.pass()
	r.want("x", "user", "x", true)
}

// The observation of another sent name does not bring a used one back: x is
// used up by its first observation, y is then seen, and x after that is a
// person's rename.
func TestNamingUsedSentNameStaysUsedAfterAnotherEcho(t *testing.T) {
	r := newNameRig(t)
	r.row("swift-otter", "user")
	r.write(custom("x"))
	r.pass()
	for _, name := range []string{"y", "x", "z"} {
		r.deckRename(name)
	}
	r.write(custom("x"))
	r.pass()
	r.write(custom("y"))
	r.pass()
	r.want("z", "user", "y", true)
	if got := r.get().SentNames; !slices.Equal(got, []string{"z"}) {
		t.Fatalf("sent names = %q, want only z", got)
	}
	r.write(custom("x"))
	r.pass()
	r.want("x", "user", "x", true)
}

// R536 (d): a deck name that starts with "✳ " survives its echo, and the push
// is confirmed by it.
func TestNamingDeckNameWithAGlyphSurvivesItsEcho(t *testing.T) {
	r := newNameRig(t)
	r.row("swift-otter", "user")
	r.write(userTurn)
	r.deckRename("✳ plan")
	r.write(custom("✳ plan"))
	r.pass()
	r.want("✳ plan", "user", "plan", true)
	if got := r.get(); got.PendingHarnessName != "" || len(got.SentNames) != 0 {
		t.Fatalf("pending=%q sent=%q", got.PendingHarnessName, got.SentNames)
	}
}

// R536 (e): after a deck rename whose read failed, the agent's old name does
// not undo it.
func TestNamingDeckRenameAfterAFailedReadStays(t *testing.T) {
	r := newNameRig(t)
	r.row("swift-otter", "user")
	r.write(custom("before"))
	r.pass()
	if err := os.RemoveAll(filepath.Join(r.home, ".claude")); err != nil {
		t.Fatal(err)
	}
	r.deckRename("from deck")
	r.want("from deck", "user", "", false)
	r.write(custom("old title"))
	r.pass()
	r.want("from deck", "user", "old title", true)
}

// R536 (f): a rename in the agent, and then back to the name deck gave, shows
// both.
func TestNamingAgentRenameAndBackShowsBoth(t *testing.T) {
	r := newNameRig(t)
	r.row("swift-otter", "user")
	r.write(userTurn)
	r.deckRename("from deck")
	r.write(custom("from deck"))
	r.pass()
	r.write(custom("elsewhere"))
	r.pass()
	r.want("elsewhere", "user", "elsewhere", true)
	r.write(custom("from deck"))
	r.pass()
	r.want("from deck", "user", "from deck", true)
}

// A push of which nothing was sent takes its sent name back.
func TestNamingPushThatSentNothingTakesItsNameBack(t *testing.T) {
	r := newNameRig(t)
	r.row("swift-otter", "user")
	r.pane.err = errors.New("pane vanished")
	r.deckRename("never typed")
	if sent := r.get().SentNames; len(sent) != 0 {
		t.Fatalf("sent names = %q", sent)
	}
}
