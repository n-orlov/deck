package service

import (
	"context"
	"strings"
	"testing"
)

// TestResumeOfATombstonedOrUnfinishedRowSaysWhyAndLaunchesNothing: a row that
// may not be launched at all (R573) is never reported as starting elsewhere.
func TestResumeOfATombstonedOrUnfinishedRowSaysWhyAndLaunchesNothing(t *testing.T) {
	cwd := t.TempDir()
	stubExecutableOnPath(t, "claude")
	service, db, _, _ := newAgentTestService(t, nil, "resume-barred")
	created, err := service.CreateAgent(context.Background(), AgentCreateInput{
		Name: "moved", CWD: cwd, Agent: "claude", PermissionProfile: "safe",
	})
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}
	if err := service.TMux.Kill(context.Background(), created.Slug); err != nil {
		t.Fatalf("kill original pane: %v", err)
	}
	stopSession(t, db, created.ID)

	for _, tc := range []struct{ statement, says string }{
		{`UPDATE sessions SET unfinished_from = 'work'`, `its move from profile "work" is unfinished`},
		{`UPDATE sessions SET unfinished_from = NULL, deleted_at = 1`, `it has been deleted or moved to another profile`},
	} {
		if _, err := db.DB().Exec(tc.statement); err != nil {
			t.Fatal(err)
		}
		_, outcome, err := service.Resume(context.Background(), created.ID)
		if outcome != ResumeNotLeasable || err == nil || !strings.Contains(err.Error(), tc.says) {
			t.Fatalf("resume = %v, %v; want ResumeNotLeasable saying %q", outcome, err, tc.says)
		}
		live, err := service.TMux.List(context.Background())
		if err != nil {
			t.Fatalf("list tmux: %v", err)
		}
		if len(live) != 0 {
			t.Fatalf("live tmux sessions = %#v, want none", live)
		}
	}
}
