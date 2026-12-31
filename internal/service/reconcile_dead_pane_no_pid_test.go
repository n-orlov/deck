package service

import (
	"context"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/testexec"
)

// TestReconcileCollectsADeadPaneThatReportsNoPID runs one pass over the line
// tmux 3.8 prints for a retained dead pane (dead=1, pane_pid empty, status 3)
// beside a live session, through a stand-in tmux, so it does not depend on the
// installed version.
func TestReconcileCollectsADeadPaneThatReportsNoPID(t *testing.T) {
	svc, db, _, fake := newFakeTMuxRepairService(t, "dead-no-pid")
	ctx := context.Background()
	create := func(id, name string) store.Session {
		session, err := db.CreateSession(ctx, store.CreateSessionInput{
			ID: id, Name: name, CWD: t.TempDir(),
			Agent: "claude", CapturedPath: "/bin", Status: "running", StatusSource: "hook", StatusAt: 1, CreatedAt: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		return session
	}
	crashed := create("00000000-0000-4000-8000-000000000051", "crashed")
	live := create("00000000-0000-4000-8000-000000000052", "live")
	// A stopped row under a live pane is repaired only if the pass reaches it.
	if err := db.UpdateSessionStatus(ctx, store.StatusUpdateInput{
		SessionID: live.ID, Status: "stopped", Reason: "killed by user", Source: "user",
		At: 2, EventKind: "user.kill", KilledByUser: true,
	}); err != nil {
		t.Fatal(err)
	}
	body := strings.NewReplacer("@LOG@", fake.logPath, "@DEAD@", crashed.Slug, "@LIVE@", live.Slug).Replace(`#!/bin/sh
printf '%s\n' "$*" >> '@LOG@'
for arg in "$@"; do
	case "$arg" in
	list-panes)
		printf '%s\n' 'deck_@DEAD@|%1||1|3||80|24|1' 'deck_@LIVE@|%2|4242|0|||80|24|1'
		exit 0
		;;
	capture-pane)
		printf 'boom\n'
		exit 0
		;;
	esac
done
exit 0
`)
	if err := testexec.WriteFile(fake.script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := svc.Reconcile(ctx); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	got, err := db.GetSession(ctx, crashed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "error" || got.PaneExitStatus == nil || *got.PaneExitStatus != 3 || !strings.Contains(got.CrashTail, "boom") {
		t.Fatalf("crashed row = %#v, want error with exit status 3 and its tail", got)
	}
	repaired, err := db.GetSession(ctx, live.ID)
	if err != nil {
		t.Fatal(err)
	}
	if repaired.Status != "starting" || repaired.StatusSource != "tmux" || repaired.PaneExitStatus != nil {
		t.Fatalf("live row = %#v, want it repaired to starting from tmux", repaired)
	}
	var kills []string
	for _, call := range fake.calls(t) {
		if strings.Contains(call, "kill-session") {
			kills = append(kills, call)
		}
	}
	if len(kills) != 1 || !strings.Contains(kills[0], "deck_"+crashed.Slug) {
		t.Fatalf("kill-session calls = %q, want one, for the crashed session", kills)
	}
}
