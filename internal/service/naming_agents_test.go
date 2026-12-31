package service

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/hookrecv"
	"github.com/n-orlov/deck/internal/store"
)

// agentRig is one row of a kind over its real adapter: a recorded pane and,
// per kind, the agent's own name store or hooks.
type agentRig struct {
	nameRig
	kind, agentHome string
}

const copilotConversation = "0b6f1c1e-5d1a-4a53-9a43-3f1d2b0c7a11"

// newAgentRig makes row-a, a running row of kind bound to conversationID.
func newAgentRig(t *testing.T, kind, name, source, conversationID string) agentRig {
	t.Helper()
	stubExecutableOnPath(t, kind)
	home := isolateAgentHome(t)
	agentHome := t.TempDir()
	env := map[string]string{"CODEX_HOME": agentHome, "COPILOT_HOME": agentHome}
	svc, db, _, _ := newAgentTestService(t, env, kind+"-naming")
	screen := ""
	if kind == "codex" {
		screen = codexFixture(t, "starting")
	}
	pane := &codexPane{t: t, screen: screen}
	svc.NamePane, svc.Pause = pane, pane.pause
	svc.Agents.Register(agent.NewCopilot())
	if _, err := db.CreateSession(context.Background(), store.CreateSessionInput{
		ID: "row-a", Name: name, CWD: t.TempDir(), Agent: kind, CapturedPath: os.Getenv("PATH"),
		Status: "idle", StatusSource: "hook", StatusAt: 1, CreatedAt: 1,
		ConversationID: conversationID, NameSource: source,
	}); err != nil {
		t.Fatal(err)
	}
	return agentRig{nameRig: nameRig{t: t, svc: svc, db: db, home: home}, kind: kind, agentHome: agentHome}
}

// codexName sets the thread's name in Codex's database; nil is an unnamed one.
func (r agentRig) codexName(name any) {
	r.t.Helper()
	setCodexThreadName(r.t, r.agentHome, r.get().ConversationID, name)
}

// copilotName writes the conversation's workspace.yaml. marker is the
// user_named line, "" for a file without one.
func (r agentRig) copilotName(name, marker string) {
	r.t.Helper()
	id := r.get().ConversationID
	dir := filepath.Join(r.agentHome, "session-state", id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		r.t.Fatal(err)
	}
	body := fmt.Sprintf("id: %s\nname: %q\n%s\n", id, name, marker)
	if err := os.WriteFile(filepath.Join(dir, "workspace.yaml"), []byte(body), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// piHook delivers one Pi payload through the real receiver, wired to the
// service as `deck _hook` wires it.
func (r agentRig) piHook(fields string) {
	r.t.Helper()
	ctx := context.Background()
	hint := func(h hookrecv.AdoptHint) NameHint {
		return NameHint{SessionTitle: h.SessionTitle, NoName: h.NoName, Before: &h.Before}
	}
	row := r.get()
	origin := hookrecv.Origin{
		SessionID: row.ID, LaunchGeneration: row.LaunchGeneration,
		Adopt: func(ctx context.Context, id string, h hookrecv.AdoptHint) {
			if _, err := r.svc.AdoptNameWith(ctx, id, hint(h)); err != nil {
				r.t.Error(err)
			}
		},
		Follow: func(ctx context.Context, id, conversationID string, h hookrecv.AdoptHint) (bool, error) {
			return r.svc.FollowConversationNamed(ctx, id, conversationID, hint(h))
		},
	}
	payload := `{"session_id":"` + row.ConversationID + `",` + fields + `}`
	if _, err := hookrecv.ReceiveFrom(ctx, r.db, []byte(payload), origin, r.svc.Clock.Now().UnixMilli()); err != nil {
		r.t.Fatal(err)
	}
}

func (r agentRig) piStart(name string) {
	r.t.Helper()
	fields := `"hook_event_name":"SessionStart","source":"startup"`
	if name != "" {
		fields += fmt.Sprintf(`,"session_name":%q`, name)
	}
	r.piHook(fields)
}

func (r agentRig) piName(name string) {
	r.t.Helper()
	r.piHook(fmt.Sprintf(`"hook_event_name":"session_info_changed","name":%q,"cleared":%v`, name, name == ""))
}

// restart stops the row, renames it in deck while it is stopped and resumes it.
func (r agentRig) restart(name string) {
	r.t.Helper()
	ctx := context.Background()
	if err := r.svc.Kill(ctx, r.get()); err != nil {
		r.t.Fatal(err)
	}
	r.deckRename(name)
	if _, _, err := r.svc.Resume(ctx, "row-a"); err != nil {
		r.t.Fatal(err)
	}
}

// Codex: a rename in deck and then one in Codex shows the second.
func TestNamingCodexDeckRenameThenAgentRenameShowsTheSecond(t *testing.T) {
	r := newAgentRig(t, "codex", "swift-otter", "user", "conv-1")
	r.codexName(nil)
	r.pass()
	r.deckRename("from deck")
	r.codexName("from deck")
	r.pass()
	r.want("from deck", "user", "from deck", true)
	r.codexName("from codex")
	r.pass()
	r.want("from codex", "user", "from codex", true)
}

// Codex: a rename in Codex and then one in deck keeps deck's name after a
// restart of Codex, which still holds the older name.
func TestNamingCodexAgentRenameThenDeckRenameSurvivesARestart(t *testing.T) {
	r := newAgentRig(t, "codex", "swift-otter", "user", "conv-1")
	r.codexName("swift-otter")
	r.pass()
	r.codexName("from codex")
	r.pass()
	r.want("from codex", "user", "from codex", true)
	r.restart("from deck")
	r.pass()
	r.want("from deck", "user", "from codex", true)
}

// Codex (a): a user row renamed in Codex takes the new name.
func TestNamingCodexRenameInCodexRenamesAUserRow(t *testing.T) {
	r := newAgentRig(t, "codex", "deck name", "user", "conv-1")
	r.codexName("deck name")
	r.pass()
	r.codexName("typed in codex")
	r.pass()
	r.want("typed in codex", "user", "typed in codex", true)
	if !r.get().NameAdopted || r.events("renamed", "harness:codex") != 1 {
		t.Fatalf("adopted=%v renamed events=%d", r.get().NameAdopted, r.events("renamed", "harness:codex"))
	}
}

// Codex (b): an unnamed thread's first title is a generated one. The row stays
// harness and the title is the baseline; a later name is a person's.
func TestNamingCodexFirstTitleOfAnUnnamedThread(t *testing.T) {
	r := newAgentRig(t, "codex", "swift-otter", "derived", "conv-1")
	r.codexName(nil)
	r.pass()
	r.want("swift-otter", "derived", "", true)
	r.codexName("Write flaky test haiku")
	r.pass()
	r.want("Write flaky test haiku", "harness", "Write flaky test haiku", true)
	r.pass()
	r.want("Write flaky test haiku", "harness", "Write flaky test haiku", true)
	r.codexName("release prep")
	r.pass()
	r.want("release prep", "user", "release prep", true)

	// A user row never takes the generated one, and keeps it as baseline.
	u := newAgentRig(t, "codex", "deck name", "user", "conv-1")
	u.codexName(nil)
	u.pass()
	u.codexName("Generated")
	u.pass()
	u.want("deck name", "user", "Generated", true)
}

// Codex (c): the first conversation id of a launch that had none takes over
// the sent names and the push that is due or unconfirmed.
func TestNamingCodexFirstConversationIDKeepsSentNamesAndPush(t *testing.T) {
	ctx := context.Background()
	r := newAgentRig(t, "codex", "swift-otter", "user", "")
	r.deckRename("deck name")
	if _, err := r.db.DB().Exec(`UPDATE sessions SET push_due_name = 'deck name', push_sends = 1 WHERE id = 'row-a'`); err != nil {
		t.Fatal(err)
	}
	if err := r.db.SetConversationID(ctx, "row-a", "conv-1", "hook", 5); err != nil {
		t.Fatal(err)
	}
	got := r.get()
	var due string
	if err := r.db.DB().QueryRow(`SELECT COALESCE(push_due_name, '') FROM sessions WHERE id = 'row-a'`).Scan(&due); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.SentNames, []string{"deck name"}) || got.PendingHarnessName != "deck name" || due != "deck name" {
		t.Fatalf("sent=%q pending=%q due=%q", got.SentNames, got.PendingHarnessName, due)
	}
	// The first read of the thread is deck's echo, not a generated title: it
	// uses the sent name up and confirms the push.
	r.codexName("deck name")
	r.pass()
	r.want("deck name", "user", "deck name", true)
	if got := r.get(); len(got.SentNames) != 0 || got.PendingHarnessName != "" {
		t.Fatalf("sent=%q pending=%q after the echo", got.SentNames, got.PendingHarnessName)
	}
}

// Copilot: a rename in deck that never reached Copilot and then one in Copilot
// shows the second.
func TestNamingCopilotDeckRenameThenAgentRenameShowsTheSecond(t *testing.T) {
	r := newAgentRig(t, "copilot", "swift-otter", "user", copilotConversation)
	r.copilotName("a generated title", "user_named: false")
	r.pass()
	r.deckRename("from deck")
	r.copilotName("from copilot", "user_named: true")
	r.pass()
	r.want("from copilot", "user", "from copilot", true)
}

// Copilot: a rename in Copilot and then one in deck keeps deck's name after a
// restart of Copilot, which still holds the older name.
func TestNamingCopilotAgentRenameThenDeckRenameSurvivesARestart(t *testing.T) {
	r := newAgentRig(t, "copilot", "swift-otter", "user", copilotConversation)
	r.copilotName("a generated title", "user_named: false")
	r.pass()
	r.copilotName("from copilot", "user_named: true")
	r.pass()
	r.want("from copilot", "user", "from copilot", true)
	r.restart("from deck")
	r.pass()
	r.want("from deck", "user", "from copilot", true)
}

// Copilot without user_named never renames a user row.
func TestNamingCopilotWithoutUserNamedNeverRenamesAUserRow(t *testing.T) {
	r := newAgentRig(t, "copilot", "deck name", "user", copilotConversation)
	for _, name := range []string{"first title", "second title"} {
		r.copilotName(name, "user_named: false")
		r.pass()
		r.want("deck name", "user", "", true)
	}
	r.copilotName("unmarked title", "")
	r.pass()
	r.want("deck name", "user", "", true)
	if r.events("renamed", "%") != 0 {
		t.Fatal("a generated title renamed a user row")
	}
}

// Pi: a rename in deck that never reached Pi and then one in Pi shows the
// second.
func TestNamingPiDeckRenameThenAgentRenameShowsTheSecond(t *testing.T) {
	r := newAgentRig(t, "pi", "swift-otter", "user", "conv-1")
	r.piStart("")
	r.deckRename("from deck")
	r.piName("from pi")
	r.want("from pi", "user", "from pi", true)
}

// Pi: a rename in Pi and then one in deck keeps deck's name after a restart of
// Pi, whether Pi starts with the older name or the one the launch passed.
func TestNamingPiAgentRenameThenDeckRenameSurvivesARestart(t *testing.T) {
	for _, reported := range []string{"from pi", "from deck"} {
		t.Run(reported, func(t *testing.T) {
			r := newAgentRig(t, "pi", "swift-otter", "user", "conv-1")
			r.piStart("")
			r.piName("from pi")
			r.want("from pi", "user", "from pi", true)
			r.restart("from deck")
			r.piStart(reported)
			r.want("from deck", "user", reported, true)
		})
	}
}

// A Pi SessionStart without a name, and a cleared name, are the observation
// none: it is a baseline, and never replaces a name.
func TestNamingPiSessionStartWithoutNameIsNone(t *testing.T) {
	r := newAgentRig(t, "pi", "deck name", "user", "conv-1")
	r.piStart("")
	r.want("deck name", "user", "", true)
	r.piName("from pi")
	r.want("from pi", "user", "from pi", true)
	r.piStart("")
	r.piName("")
	r.want("from pi", "user", "from pi", true)

	// A new conversation's SessionStart commits its none with the id.
	ctx := context.Background()
	row := r.get()
	origin := hookrecv.Origin{
		SessionID: row.ID, LaunchGeneration: row.LaunchGeneration,
		Follow: func(ctx context.Context, id, conversationID string, h hookrecv.AdoptHint) (bool, error) {
			return r.svc.FollowConversationNamed(ctx, id, conversationID, NameHint{NoName: h.NoName, Before: &h.Before})
		},
	}
	payload := `{"session_id":"conv-2","hook_event_name":"SessionStart","source":"new"}`
	if _, err := hookrecv.ReceiveFrom(ctx, r.db, []byte(payload), origin, 200); err != nil {
		t.Fatal(err)
	}
	r.want("from pi", "user", "", true)
}
