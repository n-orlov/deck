package service

import (
	"context"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/tmux"
)

// SPEC §7 ("Crash detection is not instantaneous when unattended") and §10.4:
// status detection and event dispatch part ways for a `-ctl wait`. A wait that
// records a process death writes the verdict to the row only and spawns no
// event hook, even with one configured; because the row is then terminal, a
// later TUI reconcile (or a `_hook` liveness pass, which runs the same
// Reconcile) records no event for that death either, so its hook is never
// offered. The control at the end shows the same death recorded by the TUI's
// reconcile does dispatch, so the silence is the wait's, not the fixture's.
func TestSessionWatchRecordsADeathWithoutEverOfferingItsEventHook(t *testing.T) {
	cases := []struct {
		name       string
		storedKind string
		crash      bool
		wantStatus string
	}{
		// A retained failed pane: error with pane_exit_status and crash_tail.
		{name: "retained crash", storedKind: "tmux.pane_dead", crash: true, wantStatus: "error"},
		// A tmux session that disappeared cleanly: stopped, which would offer `ended`.
		{name: "clean disappearance", storedKind: "tmux.session_gone", wantStatus: "stopped"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			svc, db, _, _ := newAgentTestService(t, nil, "watch-hook-"+tc.storedKind)
			log, _ := withEventHook(&svc, tc.storedKind)
			session := goneRow(t, db, "00000000-0000-4000-8000-0000000007a1", "claude", "running")
			if tc.crash {
				cwd := t.TempDir()
				if _, err := svc.TMux.Create(ctx, tmux.Launch{Slug: session.Slug, CWD: cwd, Command: []string{"/bin/sh", "-c", "echo boom; exit 1"}}); err != nil {
					t.Fatal(err)
				}
				waitForDeadPane(t, svc.TMux, session.Slug, 1)
			}

			watch := &SessionWatch{Service: svc, SessionID: session.ID, StaleAfter: 45 * time.Second, CaptureMinInterval: time.Second}
			after, err := watch.Pass(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if after.Status != tc.wantStatus {
				t.Fatalf("the wait left status %q, want %q", after.Status, tc.wantStatus)
			}
			if tc.crash && (after.PaneExitStatus == nil || *after.PaneExitStatus != 1 || after.CrashTail == "") {
				t.Fatalf("the wait did not store the crash on the row: %#v", after)
			}
			if n := countEvents(t, db, session.ID); n != 0 {
				t.Fatalf("the wait wrote %d events rows for the death, want none", n)
			}
			if got := log.count(); got != 0 {
				t.Fatalf("the wait spawned the event hook %d times (%v), want never", got, log.kinds)
			}

			// A TUI opened later finds the row settled: no event, no offer, ever.
			if err := svc.Reconcile(ctx); err != nil {
				t.Fatal(err)
			}
			if n := countEvents(t, db, session.ID); n != 0 {
				t.Fatalf("a later TUI reconcile wrote %d events rows for the death the wait recorded", n)
			}
			if got := log.count(); got != 0 {
				t.Fatalf("a later TUI reconcile offered the event hook %v for the death the wait recorded", log.kinds)
			}

			// Control: the same death recorded first by the TUI's reconcile dispatches.
			control := goneRow(t, db, "00000000-0000-4000-8000-0000000007a2", "claude", "running")
			if tc.crash {
				cwd := t.TempDir()
				if _, err := svc.TMux.Create(ctx, tmux.Launch{Slug: control.Slug, CWD: cwd, Command: []string{"/bin/sh", "-c", "echo boom; exit 1"}}); err != nil {
					t.Fatal(err)
				}
				waitForDeadPane(t, svc.TMux, control.Slug, 1)
			}
			if err := svc.Reconcile(ctx); err != nil {
				t.Fatal(err)
			}
			if n := countEvents(t, db, control.ID); n != 1 {
				t.Fatalf("the TUI reconcile wrote %d events rows for the control's death, want 1", n)
			}
			if got := log.count(); got != 1 {
				t.Fatalf("the TUI reconcile offered the event hook %d times for the control, want once", got)
			}
		})
	}
}
