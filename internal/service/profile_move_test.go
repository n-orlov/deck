package service

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/audit"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/tmux"
)

// TestResumeThatReadTheRowBeforeAMoveLaunchesNothing: a resume that read the
// source row before the move and asks for the lease after it launches no pane
// (R573).
func TestResumeThatReadTheRowBeforeAMoveLaunchesNothing(t *testing.T) {
	ctx := context.Background()
	cwd := t.TempDir()
	stubExecutableOnPath(t, "claude")
	source, db, _, _ := newAgentTestService(t, nil, "move-race")
	created, err := source.CreateAgent(ctx, AgentCreateInput{Name: "moved", CWD: cwd, Agent: "claude", PermissionProfile: "safe"})
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}
	if err := source.TMux.Kill(ctx, created.Slug); err != nil {
		t.Fatalf("kill original pane: %v", err)
	}
	stopSession(t, db, created.ID)

	session, adapter, early := source.resumeEligibility(ctx, created.ID)
	if early != nil {
		t.Fatalf("the resume before the move: %v", early.err)
	}
	conversationID, freshOnce, err := source.resumeConversationID(session, adapter.Capabilities())
	if err != nil {
		t.Fatal(err)
	}

	paths := config.Paths{Home: t.TempDir()}
	paths.DataDir, paths.LogDir = paths.Home, paths.Home
	paths.StateDB, paths.ConfigFile = paths.Home+"/state.db", paths.Home+"/config.toml"
	targetDB, err := store.Open(paths)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = targetDB.Close() })
	target := source
	target.Store, target.Profile, target.Audit = targetDB, "work", audit.NewDeferred(paths, source.Clock)
	source.Profile = "default"
	moved, err := ProfileMover{Source: source, Target: target}.Move(ctx, session, func(context.Context, store.Session) (*int64, error) { return nil, nil })
	if err != nil || !moved.Moved {
		t.Fatalf("move = %+v, %v", moved, err)
	}

	_, _, verdict := source.leaseRelaunch(ctx, adapter, adapter.Capabilities(), nil, relaunchPlan{session: session, conversationID: conversationID, freshOnce: freshOnce})
	if verdict == nil || verdict.outcome != ResumeNotLeasable || verdict.err == nil || !strings.Contains(verdict.err.Error(), "deleted or moved") {
		t.Fatalf("the lease after the move = %+v, want it refused as moved", verdict)
	}
	live, err := source.TMux.List(ctx)
	if err != nil {
		t.Fatalf("list tmux: %v", err)
	}
	if len(live) != 0 {
		t.Fatalf("live tmux sessions = %#v, want none", live)
	}
}

// newTestMover is a source with one stopped session of kind, whose conversation
// has the id movedID, and an empty target profile "work" on the same tmux
// server. Each profile has its own [env].
func newTestMover(t *testing.T, kind, cwd string, sourceEnv map[string]string) (ProfileMover, store.Session) {
	t.Helper()
	source, db, _, _ := newAgentTestService(t, sourceEnv, "mover-"+kind)
	source.Profile = "default"
	created, err := db.CreateSession(context.Background(), store.CreateSessionInput{
		ID: "id-one", Name: "one", CWD: cwd, Agent: kind, CapturedPath: "/bin", ConversationID: movedID,
		Status: "stopped", StatusSource: "tmux", StatusAt: 1, CreatedAt: 1, NameSource: "user", PermissionProfile: "safe",
	})
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	paths := config.Paths{Home: home, DataDir: home, LogDir: home, StateDB: home + "/state.db", ConfigFile: home + "/config.toml"}
	targetDB, err := store.Open(paths)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = targetDB.Close() })
	target := source
	target.Store, target.Profile, target.ConfigEnv = targetDB, "work", nil
	target.Audit = audit.NewDeferred(paths, source.Clock)
	return ProfileMover{Source: source, Target: target}, created
}

const movedID = "6a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"

func noGroup(context.Context, store.Session) (*int64, error) { return nil, nil }

// TestMoveClosesADeadPaneAndKeepsTheTranscript: the move finds the
// conversation where the agent keeps it, closes the tmux session an ended
// process left, leaves the transcript as it is, and says when the target
// would not find it (R572).
func TestMoveClosesADeadPaneAndKeepsTheTranscript(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, kind, variable string
		left                 bool
		transcript           func(root, cwd string) string
	}{
		{"claude, config dir of the source only", "claude", "CLAUDE_CONFIG_DIR", true, func(root, cwd string) string {
			return filepath.Join(root, "projects", agent.ClaudeProjectDir(cwd), movedID+".jsonl")
		}},
		{"codex home of the source only", "codex", "CODEX_HOME", true, func(root, _ string) string {
			return filepath.Join(root, "sessions", "2027", "01", "02", "rollout-x-"+movedID+".jsonl")
		}},
		{"shell", "shell", "UNUSED", false, func(root, _ string) string { return filepath.Join(root, "x") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CLAUDE_CONFIG_DIR", "")
			t.Setenv("CODEX_HOME", "")
			t.Setenv("HOME", t.TempDir())
			root, cwd := t.TempDir(), t.TempDir()
			path := tc.transcript(root, cwd)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			mover, session := newTestMover(t, tc.kind, cwd, map[string]string{tc.variable: root})
			client := mover.Source.TMux
			if _, err := client.Create(ctx, tmux.Launch{Slug: session.Slug, CWD: cwd, Command: []string{"/bin/sh", "-c", "sleep 0.2; exit 3"}}); err != nil {
				t.Fatalf("make a pane: %v", err)
			}
			waitForDeadPane(t, client, session.Slug, 3)
			if err := mover.Check(ctx, session); err != nil {
				t.Fatalf("check: %v", err)
			}
			moved, err := mover.Move(ctx, session, noGroup)
			if err != nil || !moved.Moved || moved.ConversationLeft != tc.left {
				t.Fatalf("move = %+v, %v, want the conversation left: %v", moved, err, tc.left)
			}
			if exists, err := client.Exists(ctx, session.Slug); err != nil || exists {
				t.Fatalf("the dead pane is still there (%v)", err)
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != "{}\n" {
				t.Fatalf("transcript = %q, %v", data, err)
			}
			arrived, err := mover.Target.Store.GetSession(ctx, session.ID)
			if err != nil || arrived.ConversationUsed != tc.left {
				t.Fatalf("arrived used = %v, %v, want %v", arrived.ConversationUsed, err, tc.left)
			}
			if finished, err := mover.Finish(ctx); err != nil || len(finished) != 0 {
				t.Fatalf("finish after a complete move = %v, %v", finished, err)
			}
		})
	}
}

// TestMoveCheckRefusesALivePane: a stopped row whose pane is up is refused
// before anything moves (R572).
func TestMoveCheckRefusesALivePane(t *testing.T) {
	ctx := context.Background()
	cwd := t.TempDir()
	mover, session := newTestMover(t, "shell", cwd, nil)
	if _, err := mover.Source.TMux.Create(ctx, tmux.Launch{Slug: session.Slug, CWD: cwd, Command: []string{"sleep", "60"}}); err != nil {
		t.Fatalf("make a pane: %v", err)
	}
	if err := mover.Check(ctx, session); !errors.Is(err, store.ErrMoveRefused) || !strings.Contains(err.Error(), "live pane") {
		t.Fatalf("check = %v, want the live pane refused", err)
	}
	moved, err := mover.Move(ctx, session, noGroup)
	if !errors.Is(err, store.ErrMoveRefused) || moved.Moved {
		t.Fatalf("move = %+v, %v, want it refused under the lock", moved, err)
	}
	session.Status = "running"
	if err := mover.Check(ctx, session); !errors.Is(err, store.ErrMoveRefused) {
		t.Fatalf("check of a running row = %v", err)
	}
}

// TestMoveLooksUnderTheHomeOfTheSourceTmuxServer: with no HOME in the session
// or in [env], a pane has its tmux server's, and that is where the move looks
// for the conversation of each profile (R572).
func TestMoveLooksUnderTheHomeOfTheSourceTmuxServer(t *testing.T) {
	ctx := context.Background()
	t.Setenv("HOME", t.TempDir())
	serverHome, cwd := t.TempDir(), t.TempDir()
	dir := filepath.Join(serverHome, ".claude", "projects", agent.ClaudeProjectDir(cwd))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, movedID+".jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	mover, session := newTestMover(t, "claude", cwd, nil)
	socket := mover.Source.TMux.Socket
	if _, err := mover.Source.TMux.Create(ctx, tmux.Launch{Slug: "bystander", CWD: cwd, Command: []string{"/bin/sh", "-c", "exec sleep 60"}}); err != nil {
		t.Fatalf("start the source's server: %v", err)
	}
	if out, err := exec.Command("tmux", "-L", socket, "set-environment", "-g", "HOME", serverHome).CombinedOutput(); err != nil {
		t.Fatalf("set the server's HOME: %v: %s", err, out)
	}
	mover.Target.TMux = tmux.Client{Socket: socket + "_work"}

	moved, err := mover.Move(ctx, session, noGroup)
	if err != nil || !moved.Moved || !moved.ConversationLeft {
		t.Fatalf("move = %+v, %v, want the conversation left behind", moved, err)
	}
	arrived, err := mover.Target.Store.GetSession(ctx, session.ID)
	if err != nil || !arrived.ConversationUsed {
		t.Fatalf("arrival used mark = %v, %v, want set", arrived.ConversationUsed, err)
	}
}
