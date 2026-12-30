package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/hookrecv"
	"github.com/n-orlov/deck/internal/store"
)

const (
	usedConversationID = freshRelaunchConversationID
	nextConversationID = "0a9b8c7d-6e5f-4d3c-9b2a-1f0e9d8c7b6a"
)

// usedRow is one stored row whose agent's hooks and transcripts the test
// drives, with HOME and Qwen's root private to the test.
type usedRow struct {
	t       *testing.T
	svc     Service
	db      *store.Store
	id, cwd string
	home    string
}

func newUsedRow(t *testing.T, agentName string) usedRow {
	t.Helper()
	r := usedRow{t: t, home: isolateAgentHome(t), cwd: "/work/used", id: "row-1"}
	t.Setenv("QWEN_HOME", "")
	t.Setenv("QWEN_RUNTIME_DIR", "")
	db, err := store.OpenPath(r.home, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.CreateSession(context.Background(), store.CreateSessionInput{
		ID: r.id, Name: "used", CWD: r.cwd, Agent: agentName, CapturedPath: "/bin",
		ConversationID: usedConversationID, StatusAt: 1, CreatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	registry := relaunchRegistry()
	registry.Register(agent.NewQwen())
	registry.Register(agent.NewCopilot())
	registry.Register(agent.NewAgy())
	r.svc, r.db = Service{Store: db, Agents: registry}, db
	return r
}

func (r usedRow) hook(event, conversationID string) {
	r.t.Helper()
	payload, err := json.Marshal(map[string]string{"hook_event_name": event, "session_id": conversationID})
	if err != nil {
		r.t.Fatal(err)
	}
	if _, err := hookrecv.Receive(context.Background(), r.db, payload, r.id, "", 2); err != nil {
		r.t.Fatalf("%s hook: %v", event, err)
	}
}

func (r usedRow) session() store.Session {
	r.t.Helper()
	session, err := r.db.GetSession(context.Background(), r.id)
	if err != nil {
		r.t.Fatal(err)
	}
	return session
}

func (r usedRow) lock() {
	r.t.Helper()
	if err := r.db.SetResumePin(context.Background(), r.id, r.session().ConversationID, "user", 3); err != nil {
		r.t.Fatal(err)
	}
}

// want checks the mark of the conversation a relaunch resumes, and whether it
// is lost.
func (r usedRow) want(step string, used, lost bool) {
	r.t.Helper()
	session := r.session()
	if got := conversationUsed(session); got != used {
		r.t.Fatalf("%s: used = %v, want %v", step, got, used)
	}
	if got := r.svc.ConversationLost(session); got != lost {
		r.t.Fatalf("%s: lost = %v, want %v", step, got, lost)
	}
}

func (r usedRow) claudeTranscript() string {
	return filepath.Join(r.home, ".claude", "projects", "-work-used", usedConversationID+".jsonl")
}

// R542 (a), (b), (c): a conversation is lost only when deck saw a message in it
// and its transcript is not there, for Claude (case 1) and Qwen Code (case 7).
func TestConversationLostNeedsAMessageAndNoTranscript(t *testing.T) {
	for _, agentName := range []string{"claude", "qwen"} {
		for _, event := range []string{"UserPromptSubmit", "Stop"} {
			t.Run(agentName+" "+event, func(t *testing.T) {
				r := newUsedRow(t, agentName)
				r.hook("SessionStart", usedConversationID)
				r.want("(a) never used", false, false)

				transcript := r.claudeTranscript()
				if agentName == "claude" {
					recordClaudeTranscript(t, r.home, r.cwd, usedConversationID)
				} else {
					recordQwenTranscript(t, filepath.Join(r.home, ".qwen"), "-work-used", usedConversationID)
					transcript = filepath.Join(r.home, ".qwen", "projects", "-work-used", "chats", usedConversationID+".jsonl")
				}
				r.hook(event, usedConversationID)
				r.want("(b) used with a transcript", true, false)

				if err := os.Remove(transcript); err != nil {
					t.Fatal(err)
				}
				r.want("(c) used without one", true, true)
			})
		}
	}
}

// R542 (d): a lookup that fails otherwise than "does not exist" is not a loss.
func TestConversationLookupErrorIsNotLost(t *testing.T) {
	for agentName, dir := range map[string]string{"claude": ".claude", "qwen": ".qwen"} {
		t.Run(agentName, func(t *testing.T) {
			r := newUsedRow(t, agentName)
			r.hook("UserPromptSubmit", usedConversationID)
			r.want("before the lookup fails", true, true)
			// A file where the agent keeps a directory: the lookup is not-a-directory.
			if err := os.WriteFile(filepath.Join(r.home, dir), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			r.want("(d) lookup error", true, false)
		})
	}
}

// R542 (e): a locked Claude conversation is resumed with --resume, transcript
// or not, so it is not lost.
func TestLockedClaudeConversationIsNotLost(t *testing.T) {
	r := newUsedRow(t, "claude")
	r.hook("UserPromptSubmit", usedConversationID)
	r.lock()
	r.want("(e) locked Claude", true, false)
	session := r.session()
	session.PermissionProfile = "safe"
	wantArgvHead(t, relaunchArgv(t, r.svc, session), "--resume")
}

// R542 (f): the used mark belongs to an id, so a new id after a used one is
// not used until a message of it.
func TestNewConversationAfterAUsedOneIsNotLost(t *testing.T) {
	for _, agentName := range []string{"claude", "qwen"} {
		t.Run(agentName, func(t *testing.T) {
			r := newUsedRow(t, agentName)
			r.hook("UserPromptSubmit", usedConversationID)
			r.hook("SessionStart", nextConversationID)
			r.want("(f) new id", false, false)
			r.hook("Stop", usedConversationID)
			r.want("a late hook of the old id", false, false)
			r.hook("UserPromptSubmit", nextConversationID)
			r.want("a message of the new id", true, true)
		})
	}
}

// R542 (g): a locked Qwen Code conversation keeps its mark across /clear, and
// is lost once its transcript is gone.
func TestLockedQwenConversationUsedBeforeClearIsLost(t *testing.T) {
	r := newUsedRow(t, "qwen")
	root := filepath.Join(r.home, ".qwen")
	recordQwenTranscript(t, root, "-work-used", usedConversationID)
	r.hook("UserPromptSubmit", usedConversationID)
	r.lock()
	r.hook("SessionEnd", usedConversationID)
	r.hook("SessionStart", nextConversationID)
	r.want("(g) locked, after /clear", true, false)
	if err := os.Remove(filepath.Join(root, "projects", "-work-used", "chats", usedConversationID+".jsonl")); err != nil {
		t.Fatal(err)
	}
	r.want("(g) locked, transcript gone", true, true)
}

// R542: the other kinds lose nothing, and a one-shot "start fresh" resumes
// nothing.
func TestOnlyClaudeAndQwenConversationsAreLost(t *testing.T) {
	for _, agentName := range []string{"codex", "copilot", "pi", "agy"} {
		t.Run(agentName, func(t *testing.T) {
			r := newUsedRow(t, agentName)
			if err := r.db.MarkConversationUsed(context.Background(), r.id, usedConversationID); err != nil {
				t.Fatal(err)
			}
			r.want("used, no transcript", true, false)
		})
	}
	r := newUsedRow(t, "claude")
	r.hook("UserPromptSubmit", usedConversationID)
	if err := r.db.SetResumeStateFreshOnce(context.Background(), r.id, "user", 3); err != nil {
		t.Fatal(err)
	}
	r.want("start fresh", true, false)
}

// relaunchWithTranscript stops a new session of agentName that no hook ever
// reported on, records its transcript, lets arrange change the row, relaunches
// it and returns the row and the service.
func relaunchWithTranscript(t *testing.T, agentName string, configEnv map[string]string, arrange func(*store.Store, store.Session)) (Service, store.Session, string) {
	t.Helper()
	home, cwd, ctx := isolateAgentHome(t), t.TempDir(), context.Background()
	t.Setenv("QWEN_HOME", "")
	t.Setenv("QWEN_RUNTIME_DIR", "")
	stubExecutableOnPath(t, agentName)
	svc, db, _, _ := newAgentTestService(t, configEnv, "used-relaunch")
	svc.Agents.Register(agent.NewQwen())
	created, err := svc.CreateAgent(ctx, AgentCreateInput{Name: "used " + agentName, CWD: cwd, Agent: agentName, PermissionProfile: "safe"})
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}
	if agentName == "claude" {
		recordClaudeTranscript(t, home, cwd, created.ConversationID)
	} else {
		recordQwenTranscript(t, filepath.Join(home, ".qwen"), strings.ReplaceAll(cwd, "/", "-"), created.ConversationID)
	}
	if err := svc.TMux.Kill(ctx, created.Slug); err != nil {
		t.Fatalf("kill original pane: %v", err)
	}
	stopSession(t, db, created.ID)
	arrange(db, created)
	row, err := db.GetSession(ctx, created.ID)
	if err != nil || row.ConversationUsed || row.ResumePinUsed {
		t.Fatalf("before the relaunch: used = %v, locked used = %v, %v; want unused", row.ConversationUsed, row.ResumePinUsed, err)
	}
	if _, _, err := svc.Resume(ctx, created.ID); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if row, err = db.GetSession(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	return svc, row, home
}

func lockCurrent(t *testing.T) func(*store.Store, store.Session) {
	return func(db *store.Store, session store.Session) {
		t.Helper()
		if err := db.SetResumePin(context.Background(), session.ID, session.ConversationID, "user", 3); err != nil {
			t.Fatal(err)
		}
	}
}

// R542: a transcript found when deck looks for it to relaunch marks the
// conversation used, so its later removal is a loss.
func TestRelaunchThatFindsTheTranscriptMarksTheConversationUsed(t *testing.T) {
	notLocked := func(*store.Store, store.Session) {}
	for name, tc := range map[string]struct {
		agent   string
		arrange func(*store.Store, store.Session)
	}{
		"claude":      {"claude", notLocked},
		"qwen":        {"qwen", notLocked},
		"locked qwen": {"qwen", lockCurrent(t)},
	} {
		t.Run(name, func(t *testing.T) {
			svc, row, home := relaunchWithTranscript(t, tc.agent, nil, tc.arrange)
			if !conversationUsed(row) {
				t.Fatal("after the relaunch: unused, want used")
			}
			if err := os.RemoveAll(filepath.Join(home, "."+tc.agent)); err != nil {
				t.Fatal(err)
			}
			if !svc.ConversationLost(row) {
				t.Fatal("the used conversation with no transcript is not lost")
			}
		})
	}
}

// R542, SPEC §9.1 cases 3 and 4: a relaunch that resumes whatever is there
// looks for no transcript, so the one that is there marks nothing.
func TestRelaunchThatDoesNotLookMarksNothing(t *testing.T) {
	t.Run("case 3: locked Claude", func(t *testing.T) {
		_, row, _ := relaunchWithTranscript(t, "claude", nil, lockCurrent(t))
		if row.ConversationUsed || row.ResumePinUsed {
			t.Fatalf("used = %v, locked used = %v; want neither", row.ConversationUsed, row.ResumePinUsed)
		}
	})
	t.Run("case 4: CLAUDE_CONFIG_DIR", func(t *testing.T) {
		_, row, _ := relaunchWithTranscript(t, "claude", map[string]string{"CLAUDE_CONFIG_DIR": t.TempDir()}, func(*store.Store, store.Session) {})
		if row.ConversationUsed {
			t.Fatal("used, want unused: the transcript's location is unknown")
		}
	})
}
