package service

import (
	"context"
	"slices"
	"testing"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/store"
)

// lastLaunchArgv is the argv of the newest launch record, and how many launch
// records there are.
func lastLaunchArgv(t *testing.T, path string) (argv []string, launches int) {
	t.Helper()
	for _, record := range auditRecords(t, path) {
		if record["event"] == "launch" {
			launches++
			argv = jsonStrings(record["argv"])
		}
	}
	return argv, launches
}

// endSession kills the row's pane and writes the verdict reconcile leaves for
// an ended process: `stopped` for a clean exit, `error` with a pane exit
// status for a crash.
func endSession(t *testing.T, svc Service, db *store.Store, session store.Session, status string) {
	t.Helper()
	if err := svc.TMux.Kill(context.Background(), session.Slug); err != nil {
		t.Fatalf("kill original pane: %v", err)
	}
	update := store.StatusUpdateInput{SessionID: session.ID, Status: status, Source: "tmux", At: svc.Clock.Now().UnixMilli()}
	if status == "error" {
		exit := 1
		update.PaneExitStatus, update.CrashTail = &exit, "npm error code EACCES"
	}
	if err := db.UpdateSessionStatus(context.Background(), update); err != nil {
		t.Fatalf("mark session %s: %v", status, err)
	}
}

// R486: an ended Codex row that never got a conversation id is relaunched by a
// plain launch, from `stopped` and from `error` alike.
func TestResumeLaunchesAnIDlessCodexRowPlainly(t *testing.T) {
	for _, status := range []string{"stopped", "error"} {
		t.Run(status, func(t *testing.T) {
			isolateAgentHome(t)
			stubExecutableOnPath(t, "codex")
			svc, db, logger, _ := newAgentTestService(t, nil, "idless-codex-"+status)
			created, err := svc.CreateAgent(context.Background(), AgentCreateInput{
				Name: "codex " + status, CWD: t.TempDir(), Agent: "codex", PermissionProfile: "edits",
				LaunchArgs: []string{"--model", "gpt-test"},
			})
			if err != nil {
				t.Fatalf("create agent: %v", err)
			}
			endSession(t, svc, db, created, status)

			session, outcome, err := svc.Resume(context.Background(), created.ID)
			if err != nil || outcome != ResumeStarted {
				t.Fatalf("resume = %v, %v; want ResumeStarted", outcome, err)
			}
			row, err := db.GetSession(context.Background(), created.ID)
			if err != nil {
				t.Fatal(err)
			}
			if session.Status != "starting" || row.Status != "starting" {
				t.Fatalf("status = %q, stored %q; want starting", session.Status, row.Status)
			}
			if row.PaneExitStatus != nil || row.CrashTail != "" || row.ConversationID != "" {
				t.Fatalf("row kept the ended pane's verdict or gained an id: %+v", row)
			}
			argv, launches := lastLaunchArgv(t, logger.Path())
			want := []string{"codex", "-a", "never", "-s", "workspace-write", "--model", "gpt-test"}
			if launches != 2 || len(argv) < len(want) || !slices.Equal(argv[:len(want)], want) {
				t.Fatalf("launch records = %d, argv = %#v; want 2 and it to start with %#v", launches, argv, want)
			}
			if slices.Contains(argv, "resume") || slices.Contains(argv, "--") {
				t.Fatalf("argv = %#v, want a plain launch: no resume and no prompt", argv)
			}
		})
	}
}

// R486 opens `error` only to an id-less row of a kind that mints its own id:
// every other error row is refused as before, with nothing launched.
func TestResumeStillRefusesOtherErrorRows(t *testing.T) {
	for _, tc := range []struct{ name, kind, conversationID string }{
		{"claude", "claude", ""},
		{"shell", "shell", ""},
		{"codex with an id", "codex", "conv-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateAgentHome(t)
			stubExecutableOnPath(t, tc.kind)
			svc, db, logger, _ := newAgentTestService(t, nil, "refused-"+tc.kind+tc.conversationID)
			var created store.Session
			var err error
			if tc.kind == "shell" {
				created, err = svc.CreateShell(context.Background(), ShellCreateInput{Name: tc.name, CWD: t.TempDir()})
			} else {
				created, err = svc.CreateAgent(context.Background(), AgentCreateInput{
					Name: tc.name, CWD: t.TempDir(), Agent: tc.kind, PermissionProfile: "safe",
				})
			}
			if err != nil {
				t.Fatalf("create: %v", err)
			}
			if tc.conversationID != "" {
				if _, err := db.DB().Exec(`UPDATE sessions SET conversation_id = ? WHERE id = ?`, tc.conversationID, created.ID); err != nil {
					t.Fatal(err)
				}
			}
			endSession(t, svc, db, created, "error")
			_, before := lastLaunchArgv(t, logger.Path())

			session, outcome, err := svc.Resume(context.Background(), created.ID)
			if err != nil || outcome != ResumeNotLeasable || session.Status != "error" {
				t.Fatalf("resume = %v, %v, status %q; want ResumeNotLeasable on an untouched error row", outcome, err, session.Status)
			}
			if _, after := lastLaunchArgv(t, logger.Path()); after != before {
				t.Fatalf("launch records went from %d to %d", before, after)
			}
		})
	}
}

// R486 does not depend on a home directory: an id-less Codex row has no
// transcript to look for.
func TestResumeArgvIDlessCodexWithUnknownHomeLaunches(t *testing.T) {
	t.Setenv("HOME", "")
	session := claudeRelaunchSession(t.TempDir())
	session.Agent, session.ConversationID = "codex", ""
	want := []string{"codex", "-a", "on-request", "-s", "workspace-write"}
	if got := relaunchArgv(t, Service{}, session); !slices.Equal(got, want) {
		t.Fatalf("argv = %#v, want %#v", got, want)
	}
}

func TestCanResume(t *testing.T) {
	exit := 1
	minting := relaunchCaps(t, "codex")
	assigning := relaunchCaps(t, "claude")
	for _, tc := range []struct {
		name    string
		session store.Session
		codex   bool
		claude  bool
	}{
		{"stopped", store.Session{Status: "stopped"}, true, true},
		{"stopped with an id", store.Session{Status: "stopped", ConversationID: "c"}, true, true},
		{"crashed", store.Session{Status: "error", PaneExitStatus: &exit}, true, false},
		{"launch failed", store.Session{Status: "error", StatusSource: "tmux"}, true, false},
		{"set by the user", store.Session{Status: "error", StatusSource: "user"}, true, false},
		{"crashed with an id", store.Session{Status: "error", PaneExitStatus: &exit, ConversationID: "c"}, false, false},
		{"live hook error", store.Session{Status: "error", StatusSource: "hook"}, false, false},
		{"live probe error", store.Session{Status: "error", StatusSource: "probe"}, false, false},
		{"running", store.Session{Status: "running", StatusSource: "tmux"}, false, false},
	} {
		if got := CanResume(tc.session, minting); got != tc.codex {
			t.Errorf("%s: CanResume(codex) = %v, want %v", tc.name, got, tc.codex)
		}
		if got := CanResume(tc.session, assigning); got != tc.claude {
			t.Errorf("%s: CanResume(claude) = %v, want %v", tc.name, got, tc.claude)
		}
	}
}

func relaunchCaps(t *testing.T, kind string) agent.Caps {
	t.Helper()
	adapter, ok := relaunchRegistry().Lookup(kind)
	if !ok {
		t.Fatalf("no adapter for %q", kind)
	}
	return adapter.Capabilities()
}
