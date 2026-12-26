package service

import (
	"context"
	"strings"
	"testing"
)

// R518: a stored conversation id or lock that starts with "-" or holds a
// control character is refused with the unknown/rejected id error before a
// resume command is built, and nothing is launched.
func TestResumeRefusesAStoredDashOrControlID(t *testing.T) {
	for _, tc := range []struct{ name, kind, set, id string }{
		{"codex stored id", "codex", "conversation_id = ?", "-x"},
		{"codex lock", "codex", "conversation_id = 'conv-1', resume_state = 'pinned', resume_pin = ?", "--yolo"},
		{"claude stored id", "claude", "conversation_id = ?", "conv\n1"},
		{"pi lock", "pi", "resume_state = 'pinned', resume_pin = ?", "conv\x1b[2J"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateAgentHome(t)
			stubExecutableOnPath(t, tc.kind)
			svc, db, logger, _ := newAgentTestService(t, nil, "rejected-id-"+strings.ReplaceAll(tc.name, " ", "-"))
			created, err := svc.CreateAgent(context.Background(), AgentCreateInput{
				Name: tc.name, CWD: t.TempDir(), Agent: tc.kind, PermissionProfile: "safe",
			})
			if err != nil {
				t.Fatalf("create: %v", err)
			}
			if _, err := db.DB().Exec(`UPDATE sessions SET `+tc.set+` WHERE id = ?`, tc.id, created.ID); err != nil {
				t.Fatal(err)
			}
			endSession(t, svc, db, created, "stopped")
			_, before := lastLaunchArgv(t, logger.Path())

			_, _, err = svc.Resume(context.Background(), created.ID)
			if err == nil || !strings.Contains(err.Error(), "unknown/rejected conversation id") {
				t.Fatalf("resume error = %v; want the unknown/rejected conversation id refusal", err)
			}
			if argv, after := lastLaunchArgv(t, logger.Path()); after != before {
				t.Fatalf("launch records went from %d to %d: %q", before, after, argv)
			}
			live, err := svc.TMux.Exists(context.Background(), created.Slug)
			if err != nil || live {
				t.Fatalf("tmux session exists = %v, %v; want none", live, err)
			}
			row, err := db.GetSession(context.Background(), created.ID)
			if err != nil || row.Status != "error" {
				t.Fatalf("row status = %q, %v; want error", row.Status, err)
			}
		})
	}
}
