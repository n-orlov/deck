package service

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/audit"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/testexec"
	"github.com/n-orlov/deck/internal/tmux"
	_ "modernc.org/sqlite"
)

func TestReconcilerStopsDisappearedSessionAndDoesNotRelaunchServer(t *testing.T) {
	// The rule is the cadence, not one tuned interval: the same scenario runs at
	// three intervals, each held to its own bound.
	for _, interval := range []time.Duration{250 * time.Millisecond, 150 * time.Millisecond, 400 * time.Millisecond} {
		t.Run(interval.String(), func(t *testing.T) {
			assertReconcilerStopsDisappearedSession(t, interval)
		})
	}
}

func assertReconcilerStopsDisappearedSession(t *testing.T, reconcileInterval time.Duration) {
	t.Helper()
	home, cwd := t.TempDir(), t.TempDir()
	clock, err := config.NewClock("2025-01-02T03:04:05Z", "")
	if err != nil {
		t.Fatal(err)
	}
	paths := config.Paths{Home: home, LogDir: filepath.Join(home, "log"), StateDB: filepath.Join(home, "state.db")}
	db, err := store.Open(paths)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	logger, err := audit.New(paths, clock)
	if err != nil {
		t.Fatal(err)
	}
	socket := "priv-reconcile-" + strings.ReplaceAll(time.Now().Format("150405.000000000"), ".", "")
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() })
	// The client reaches the real tmux through a recorder that logs, for every
	// liveness snapshot (list-panes), when it started and whether it listed
	// alpha. The cadence is judged on those records and not on the wall-clock
	// time the status took to flip: a bound of interval + 3 pass costs left a
	// few milliseconds of slack, and this host's scheduling jitter alone (12
	// parallel copies of this test, or a CI job on the same runner) spent it.
	recorder, snapshots := snapshotRecorder(t, "alpha")
	service := Service{Store: db, TMux: tmux.Client{Binary: recorder, Socket: socket}, Audit: logger, Clock: clock}

	alpha := reconcileSession(t, db, "00000000-0000-4000-8000-000000000021", "alpha", cwd, "shell", "running", "user")
	beta := reconcileSession(t, db, "00000000-0000-4000-8000-000000000022", "beta", cwd, "claude", "waiting", "hook")
	for _, session := range []store.Session{alpha, beta} {
		if _, err := service.TMux.Create(context.Background(), tmux.Launch{Slug: session.Slug, CWD: cwd, Command: []string{"/bin/sh", "-c", "sleep 30"}}); err != nil {
			t.Fatalf("create live tmux session %q: %v", session.Name, err)
		}
	}

	// Warm the private server and the recorder's forks with the same live
	// sessions before the loop starts.
	for i := 0; i < 3; i++ {
		if err := service.Reconcile(context.Background()); err != nil {
			t.Fatalf("warm-up reconcile: %v", err)
		}
	}
	// The stopped transition is judged on when the transaction writing it
	// committed (SQLite's commit hook), and on an independent connection seeing
	// it, never on when this goroutine happened to read the row.
	stopped := recordStoppedWrites(t, db, paths.StateDB)
	warm := len(snapshots())

	// The cadence is judged on the order of events, never on how long a pass
	// took on this host. The loop reports after each pass whether it ran to the
	// end or was skipped (it ran out of its bound or ended in an error); a pass
	// that ran to the end after a snapshot that missed alpha must already have
	// committed alpha stopped, so a reconciler that waits for a second missed
	// snapshot, or leaves the write to a later pass, is caught on the pass that
	// owed it. The anchoring of the ticks themselves is pinned by
	// TestReconcilerCadenceIsAnchoredAtLoopStartNotFirstPassEnd.
	var mu sync.Mutex
	var owed []string
	var completedAfterMiss int
	afterPass := func(skipped bool) {
		if skipped {
			return
		}
		passes := snapshots()[warm:]
		if len(passes) == 0 || !passes[len(passes)-1].absent {
			return
		}
		view, err := stopped.read(alpha.ID)
		mu.Lock()
		defer mu.Unlock()
		completedAfterMiss++
		switch {
		case err != nil:
			owed = append(owed, fmt.Sprintf("independent read: %v", err))
		case !view.stopped || view.status != "stopped":
			owed = append(owed, fmt.Sprintf("a pass ran to the end after a snapshot that missed alpha, yet alpha was %q and not committed stopped", view.status))
		}
	}
	stop := startObservedReconciler(t, service, reconcileInterval, afterPass)
	if err := service.TMux.Kill(context.Background(), alpha.Slug); err != nil {
		t.Fatal(err)
	}
	killedAt := time.Now()
	// This wait only guards a stuck loop: the commit is waited for as state.
	if _, err := stoppedCommitted(stopped, alpha.ID, 12*reconcileInterval); err != nil {
		t.Fatal(err)
	}
	if err := stop(); err != nil {
		t.Fatalf("reconcile loop: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(owed) > 0 {
		t.Fatalf("%d of %d passes that ran to the end after a snapshot that missed alpha left the stop unwritten: %s", len(owed), completedAfterMiss, strings.Join(owed, "; "))
	}
	// Every snapshot that began after the kill returned must have missed alpha:
	// the kill is synchronous, so a snapshot that still lists it would be a
	// stale answer from tmux itself.
	for _, snap := range snapshots()[warm:] {
		if snap.at.After(killedAt) && !snap.absent {
			t.Fatalf("a liveness snapshot that began %s after the kill returned still listed alpha", snap.at.Sub(killedAt))
		}
	}
	rows, err := db.ListSessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if rows[0].Status != "stopped" || rows[0].StatusSource != "tmux" || rows[1].Status != "waiting" || rows[1].StatusSource != "hook" {
		t.Fatalf("reconciled rows = %#v", rows)
	}
	var events int
	if err := db.DB().QueryRow(`SELECT count(*) FROM events WHERE session_id = ? AND kind = 'tmux.session_gone'`, alpha.ID).Scan(&events); err != nil || events != 1 {
		t.Fatalf("disappearance events = %d, %v", events, err)
	}
	if !auditContains(t, logger.Path(), alpha.ID, "tmux.session_gone") {
		t.Fatalf("audit lacks disappearance transition for %q", alpha.ID)
	}

	if err := exec.Command("tmux", "-L", socket, "kill-server").Run(); err != nil {
		t.Fatalf("kill private tmux server: %v", err)
	}
	if err := service.Reconcile(context.Background()); err != nil {
		t.Fatalf("reconcile killed server: %v", err)
	}
	waitForStatus(t, db, beta.ID, "stopped", 100*time.Millisecond)
	if err := exec.Command("tmux", "-L", socket, "list-sessions").Run(); err == nil {
		t.Fatal("reconciliation recreated the killed private tmux server")
	}
}

func TestReconcilePromotesOnlyLiveStartingShell(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	clock, err := config.NewClock("2025-01-02T03:04:05Z", "")
	if err != nil {
		t.Fatal(err)
	}
	paths := config.Paths{Home: home, LogDir: filepath.Join(home, "log"), StateDB: filepath.Join(home, "state.db")}
	db, err := store.Open(paths)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	logger, err := audit.New(paths, clock)
	if err != nil {
		t.Fatal(err)
	}
	socket := "priv-shell-live-" + strings.ReplaceAll(time.Now().Format("150405.000000000"), ".", "")
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() })
	svc := Service{Store: db, TMux: tmux.Client{Socket: socket}, Audit: logger, Clock: clock}

	shell := reconcileSession(t, db, "00000000-0000-4000-8000-000000000024", "live shell", cwd, "shell", "starting", "tmux")
	claude := reconcileSession(t, db, "00000000-0000-4000-8000-000000000025", "unsignalled agent", cwd, "claude", "starting", "tmux")
	for _, session := range []store.Session{shell, claude} {
		if _, err := svc.TMux.Create(context.Background(), tmux.Launch{Slug: session.Slug, CWD: cwd, Command: []string{"/bin/sh", "-c", "sleep 30"}}); err != nil {
			t.Fatalf("create live tmux session %q: %v", session.Name, err)
		}
	}

	if err := svc.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	gotShell, err := db.GetSession(context.Background(), shell.ID)
	if err != nil {
		t.Fatal(err)
	}
	gotClaude, err := db.GetSession(context.Background(), claude.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotShell.Status != "running" || gotShell.StatusSource != "tmux" || gotShell.StatusReason != "tmux pane is alive" {
		t.Fatalf("live shell verdict = %#v", gotShell)
	}
	if gotClaude.Status != "starting" || gotClaude.StatusSource != "tmux" {
		t.Fatalf("live unsignalled agent verdict = %#v", gotClaude)
	}
	var shellEvents, agentEvents int
	if err := db.DB().QueryRow(`SELECT count(*) FROM events WHERE session_id = ? AND kind = 'tmux.shell_live'`, shell.ID).Scan(&shellEvents); err != nil {
		t.Fatal(err)
	}
	if err := db.DB().QueryRow(`SELECT count(*) FROM events WHERE session_id = ? AND kind = 'tmux.shell_live'`, claude.ID).Scan(&agentEvents); err != nil {
		t.Fatal(err)
	}
	if shellEvents != 1 || agentEvents != 0 || !auditContains(t, logger.Path(), shell.ID, "tmux.shell_live") {
		t.Fatalf("shell promotion evidence: shell events=%d agent events=%d", shellEvents, agentEvents)
	}
}

func TestProbeEligibilityIncludesOnlySignalStatesAtWallClockBoundary(t *testing.T) {
	now := time.UnixMilli(100_000)
	for _, status := range []string{"starting", "running", "waiting"} {
		t.Run(status, func(t *testing.T) {
			row := store.Session{Status: status, StatusAt: now.Add(-45 * time.Second).UnixMilli()}
			if !probeEligible(row, now, 45*time.Second) {
				t.Fatalf("%s row was not eligible at stale_after boundary", status)
			}
			row.StatusAt++
			if probeEligible(row, now, 45*time.Second) {
				t.Fatalf("%s row became eligible one millisecond early", status)
			}
		})
	}
	// Idle rows are eligible at 4 x stale_after (R314); this test used to pin
	// idle as never eligible and is covered by idle_probe_test.go now.
	for _, status := range []string{"error", "stopped"} {
		if probeEligible(store.Session{Status: status, StatusAt: 1}, now, time.Millisecond) {
			t.Fatalf("%s row must never be probe-eligible", status)
		}
	}
}

func TestTUIProbeReconcileUsesWallClockStalenessAndHookPrecedence(t *testing.T) {
	cwd := t.TempDir()
	svc, db, _, _ := newAgentTestService(t, nil, "probe-reconcile")
	clock, err := config.NewClock("2025-01-02T03:04:05Z", "45s")
	if err != nil {
		t.Fatal(err)
	}
	svc.Clock = clock
	now := svc.Clock.Now().UnixMilli()
	session, err := db.CreateSession(context.Background(), store.CreateSessionInput{
		ID: "00000000-0000-4000-8000-000000000026", Name: "sampled claude", CWD: cwd,
		Agent: "claude", CapturedPath: "/bin", Status: "starting", StatusSource: "tmux", StatusAt: now, CreatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := os.ReadFile(filepath.Join("..", "agent", "testdata", "probes", "claude", "waiting.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.TMux.Create(context.Background(), tmux.Launch{
		Slug: session.Slug, CWD: cwd,
		Command: []string{"/bin/sh", "-c", `printf '%s' "$1"; sleep 30`, "probe-fixture", string(fixture)},
	}); err != nil {
		t.Fatal(err)
	}

	const staleAfter = 45 * time.Second
	if err := svc.ReconcileWithProbes(context.Background(), staleAfter); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetSession(context.Background(), session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "starting" || got.StatusSource != "tmux" {
		t.Fatalf("early probe changed row = %#v", got)
	}
	var probeEvents int
	if err := db.DB().QueryRow(`SELECT count(*) FROM events WHERE session_id = ? AND kind LIKE 'probe.%'`, session.ID).Scan(&probeEvents); err != nil || probeEvents != 0 {
		t.Fatalf("early probe events = %d, %v; want 0", probeEvents, err)
	}

	// Advance the frozen wall clock on demand instead of sleeping 45 seconds.
	// The liveness-only path used by deck _hook must still decline pane sampling
	// even when an adapter and a classifiable fixture are present.
	if err := db.UpdateSessionStatus(context.Background(), store.StatusUpdateInput{
		SessionID: session.ID, Status: "running", Source: "hook", At: now, EventKind: "test.hook",
	}); err != nil {
		t.Fatal(err)
	}
	if got := svc.Clock.Advance().UnixMilli(); got != now+staleAfter.Milliseconds() {
		t.Fatalf("advanced wall clock = %d, want %d", got, now+staleAfter.Milliseconds())
	}
	if err := svc.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err = db.GetSession(context.Background(), session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "running" || got.StatusSource != "hook" {
		t.Fatalf("liveness-only reconcile probed = %#v", got)
	}

	if err := svc.ReconcileWithProbes(context.Background(), staleAfter); err != nil {
		t.Fatal(err)
	}
	got, err = db.GetSession(context.Background(), session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "waiting" || got.StatusSource != "probe" || got.StatusReason != "permission prompt" {
		t.Fatalf("stale hook correction = %#v", got)
	}
	if err := db.DB().QueryRow(`SELECT count(*) FROM events WHERE session_id = ? AND kind = 'probe.waiting'`, session.ID).Scan(&probeEvents); err != nil || probeEvents != 1 {
		t.Fatalf("probe evidence = %d, %v; want 1", probeEvents, err)
	}
}

type racingProbeAdapter struct {
	agent.Adapter
	probe func() (string, string)
}

func (a racingProbeAdapter) Probe(string) (string, string) { return a.probe() }

func TestRecordedProbeLosesToHookThatBecomesFreshDuringClassification(t *testing.T) {
	cwd := t.TempDir()
	svc, db, _, _ := newAgentTestService(t, nil, "probe-race")
	now := svc.Clock.Now().UnixMilli()
	session, err := db.CreateSession(context.Background(), store.CreateSessionInput{
		ID: "00000000-0000-4000-8000-000000000027", Name: "raced probe", CWD: cwd,
		Agent: "claude", CapturedPath: "/bin", Status: "running", StatusSource: "hook", StatusAt: now - 60_000, CreatedAt: now - 60_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.TMux.Create(context.Background(), tmux.Launch{Slug: session.Slug, CWD: cwd, Command: []string{"/bin/sh", "-c", "echo pane; sleep 30"}}); err != nil {
		t.Fatal(err)
	}
	svc.Agents.Register(racingProbeAdapter{Adapter: agent.NewClaude(), probe: func() (string, string) {
		if err := db.UpdateSessionStatus(context.Background(), store.StatusUpdateInput{
			SessionID: session.ID, Status: "idle", Source: "hook", At: now, EventKind: "test.fresh_hook",
		}); err != nil {
			t.Fatal(err)
		}
		return "waiting", "permission prompt"
	}})
	if err := svc.ReconcileWithProbes(context.Background(), 45*time.Second); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetSession(context.Background(), session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "idle" || got.StatusSource != "hook" || got.StatusAt != now {
		t.Fatalf("fresh hook lost precedence = %#v", got)
	}
	var events int
	if err := db.DB().QueryRow(`SELECT count(*) FROM events WHERE session_id = ? AND kind = 'probe.waiting'`, session.ID).Scan(&events); err != nil || events != 1 {
		t.Fatalf("losing probe evidence = %d, %v; want 1", events, err)
	}
}

// TestProbeReconcileTreatsAVanishedPaneAsARemovalRace pins GH #36 / R140's
// probe-capture half: a probe-eligible pane that vanishes between
// reconcile's own single tmux List call (which is what supplies
// observed.Panes[0].ID for every row in the same pass) and that row's own
// later CapturePane must not fail the whole reconcile -- it is a removal
// race, exactly like a session/window disappearing already is, and the
// row's stored status must be left untouched for a later pass to pick up.
//
// The race is manufactured at a real synchronization point the production
// code itself provides, not by sleep-timed guessing: a second,
// earlier-created probe-eligible "trigger" row is classified (its own
// adapter.Probe call, deliberately hooked here) strictly AFTER reconcile's
// one-shot List call has already captured the target's live pane id, and
// strictly BEFORE the per-row loop reaches the target's own row (store.
// ListSessions orders by created_at). The trigger's Probe callback kills
// the target's real pane at exactly that moment, using the target's own
// pane id captured at creation time -- so by the time reconcile calls
// CapturePane for the target, tmux's own "can't find pane: <id>" is a
// genuine result of a real removal, not a simulated error.
func TestProbeReconcileTreatsAVanishedPaneAsARemovalRace(t *testing.T) {
	cwd := t.TempDir()
	svc, db, _, socket := newAgentTestService(t, nil, "probe-vanish")
	clock, err := config.NewClock("2025-01-02T03:04:05Z", "45s")
	if err != nil {
		t.Fatal(err)
	}
	svc.Clock = clock
	now := svc.Clock.Now().UnixMilli()
	const staleAfter = 45 * time.Second
	stale := now - staleAfter.Milliseconds()

	// The trigger is created (and therefore listed) before the target, so
	// store.ListSessions -- and the per-row loop that walks its result --
	// reaches it first.
	trigger, err := db.CreateSession(context.Background(), store.CreateSessionInput{
		ID: "00000000-0000-4000-8000-000000000028", Name: "race trigger", CWD: cwd,
		Agent: "claude", CapturedPath: "/bin", Status: "running", StatusSource: "hook", StatusAt: stale, CreatedAt: now - 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.TMux.Create(context.Background(), tmux.Launch{Slug: trigger.Slug, CWD: cwd, Command: []string{"/bin/sh", "-c", "echo trigger; sleep 30"}}); err != nil {
		t.Fatal(err)
	}

	target, err := db.CreateSession(context.Background(), store.CreateSessionInput{
		ID: "00000000-0000-4000-8000-000000000029", Name: "vanishing target", CWD: cwd,
		Agent: "claude", CapturedPath: "/bin", Status: "running", StatusSource: "hook", StatusAt: stale, CreatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	targetPane, err := svc.TMux.Create(context.Background(), tmux.Launch{Slug: target.Slug, CWD: cwd, Command: []string{"/bin/sh", "-c", "echo target; sleep 30"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(targetPane.Panes) != 1 {
		t.Fatalf("target panes = %#v, want exactly 1", targetPane.Panes)
	}
	targetPaneID := targetPane.Panes[0].ID

	svc.Agents.Register(racingProbeAdapter{Adapter: agent.NewClaude(), probe: func() (string, string) {
		if err := exec.Command("tmux", "-L", socket, "kill-pane", "-t", targetPaneID).Run(); err != nil {
			t.Fatalf("kill target pane mid-probe: %v", err)
		}
		return "", ""
	}})

	if err := svc.ReconcileWithProbes(context.Background(), staleAfter); err != nil {
		t.Fatalf("probe reconcile returned an error for a pane removal race: %v", err)
	}

	got, err := db.GetSession(context.Background(), target.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "running" || got.StatusSource != "hook" || got.StatusAt != stale {
		t.Fatalf("vanished-pane race changed the target row = %#v", got)
	}
	var probeEvents int
	if err := db.DB().QueryRow(`SELECT count(*) FROM events WHERE session_id = ? AND kind LIKE 'probe.%'`, target.ID).Scan(&probeEvents); err != nil || probeEvents != 0 {
		t.Fatalf("target probe events = %d, %v; want 0", probeEvents, err)
	}
}

func TestProbeReconcileNeverProbesShell(t *testing.T) {
	cwd := t.TempDir()
	svc, db, _, _ := newAgentTestService(t, nil, "shell-no-probe")
	now := svc.Clock.Now().UnixMilli()
	session, err := db.CreateSession(context.Background(), store.CreateSessionInput{
		ID: "00000000-0000-4000-8000-000000000028", Name: "unprobeable shell", CWD: cwd,
		Agent: "shell", CapturedPath: "/bin", Status: "running", StatusSource: "tmux", StatusAt: now - 60_000, CreatedAt: now - 60_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.TMux.Create(context.Background(), tmux.Launch{Slug: session.Slug, CWD: cwd, Command: []string{"/bin/sh", "-c", "echo 'API Error:'; sleep 30"}}); err != nil {
		t.Fatal(err)
	}
	calls := 0
	svc.Agents.Register(racingProbeAdapter{Adapter: agent.NewShell(), probe: func() (string, string) {
		calls++
		return "error", "must not run"
	}})
	if err := svc.ReconcileWithProbes(context.Background(), 45*time.Second); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("shell Probe called %d times, want 0", calls)
	}
	got, err := db.GetSession(context.Background(), session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "running" || got.StatusSource != "tmux" {
		t.Fatalf("shell changed by probe reconcile = %#v", got)
	}
}

// TestProbeMissRecordsSampleAgeWithoutTouchingStatus proves a total probe
// miss (no probeRule matches the sampled pane at all) is recorded as pure
// diagnostic evidence — the row's status/status_source/status_at (SPEC §7)
// are completely untouched — while last_probe_at still advances so the `i`
// detail dialog can later tell "sampled, no rule matched" apart from "never
// sampled" (task 009). SPEC §7 amendment (steer 3e-001, R59): "a diagnostic
// sampling result is a column, not an event" — a probe miss must NOT append
// to events at all, so this asserts both halves together: last_probe_at
// advances AND the session's total events count is unchanged across the
// miss (asserting only the count-unchanged half would also pass if
// RecordProbeMiss were deleted outright, which would break the `i` dialog —
// hence the last_probe_at assertion is required too).
func TestProbeMissRecordsSampleAgeWithoutTouchingStatus(t *testing.T) {
	cwd := t.TempDir()
	svc, db, _, _ := newAgentTestService(t, nil, "probe-miss")
	now := svc.Clock.Now().UnixMilli()
	session, err := db.CreateSession(context.Background(), store.CreateSessionInput{
		ID: "00000000-0000-4000-8000-000000000029", Name: "unclassifiable claude", CWD: cwd,
		Agent: "claude", CapturedPath: "/bin", Status: "running", StatusSource: "hook", StatusAt: now - 60_000, CreatedAt: now - 60_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Text that matches none of Claude's probe rules at all.
	if _, err := svc.TMux.Create(context.Background(), tmux.Launch{Slug: session.Slug, CWD: cwd, Command: []string{"/bin/sh", "-c", "echo 'nothing recognisable here'; sleep 30"}}); err != nil {
		t.Fatal(err)
	}
	eventsBefore, err := countSessionEvents(db, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.ReconcileWithProbes(context.Background(), 45*time.Second); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetSession(context.Background(), session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "running" || got.StatusSource != "hook" || got.StatusAt != now-60_000 {
		t.Fatalf("probe miss changed status/source/at = %#v", got)
	}
	if got.LastProbeAt != now {
		t.Fatalf("last_probe_at = %d, want %d", got.LastProbeAt, now)
	}
	eventsAfter, err := countSessionEvents(db, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if eventsAfter != eventsBefore {
		t.Fatalf("session events count = %d after probe miss, want unchanged from %d (a probe miss must never append to events, SPEC §7 amendment)", eventsAfter, eventsBefore)
	}
	var missEvents int
	if err := db.DB().QueryRow(`SELECT count(*) FROM events WHERE session_id = ? AND kind = 'probe.miss'`, session.ID).Scan(&missEvents); err != nil {
		t.Fatal(err)
	}
	if missEvents != 0 {
		t.Fatalf("probe.miss events = %d, want 0 (a diagnostic sampling result is a column, not an event)", missEvents)
	}
}

func countSessionEvents(db *store.Store, sessionID string) (int, error) {
	var n int
	err := db.DB().QueryRow(`SELECT count(*) FROM events WHERE session_id = ?`, sessionID).Scan(&n)
	return n, err
}

func TestReconcilerCapturesAndCollectsCrashFirstWriterOnly(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	clock, err := config.NewClock("2025-01-02T03:04:05Z", "")
	if err != nil {
		t.Fatal(err)
	}
	paths := config.Paths{Home: home, LogDir: filepath.Join(home, "log"), StateDB: filepath.Join(home, "state.db")}
	db, err := store.Open(paths)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	logger, err := audit.New(paths, clock)
	if err != nil {
		t.Fatal(err)
	}
	socket := "priv-crash-" + strings.ReplaceAll(time.Now().Format("150405.000000000"), ".", "")
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() })
	// Both reconcilers must take their liveness snapshot while the corpse is
	// still retained, so the race is over crash capture / first-write (what
	// this test names), never over a snapshot taken after the other's
	// collection kill. A tmux wrapper holds kill-session until both racing
	// list-panes snapshots are taken -- each is counted only after tmux returns
	// it, so the kill cannot precede either snapshot -- and every other command
	// passes straight through to real tmux, so capture, kill and the retained
	// corpse are all genuine.
	barrier := t.TempDir()
	lists := filepath.Join(barrier, "lists")
	wrapper := filepath.Join(barrier, "tmux")
	script := strings.ReplaceAll(`#!/bin/sh
lists='__LISTS__'
case "$3" in
  list-panes)
    out=$(tmux "$@")
    rc=$?
    printf 'x\n' >> "$lists"
    [ -n "$out" ] && printf '%s\n' "$out"
    exit $rc ;;
  kill-session)
    i=0
    while :; do
      n=$(wc -l < "$lists" 2>/dev/null); n=$((n + 0))
      [ "$n" -ge 2 ] && break
      i=$((i+1)); [ "$i" -gt 400 ] && break
      sleep 0.01
    done ;;
esac
exec tmux "$@"
`, "__LISTS__", lists)
	if err := testexec.WriteFile(wrapper, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	svc := Service{Store: db, TMux: tmux.Client{Socket: socket, Binary: wrapper}, Audit: logger, Clock: clock}

	session, err := db.CreateSession(context.Background(), store.CreateSessionInput{
		ID: "00000000-0000-4000-8000-000000000023", Name: "crasher", CWD: cwd,
		Agent: "claude", CapturedPath: "/bin", Status: "running", StatusSource: "hook", StatusAt: 1, CreatedAt: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	// More than 200 uniquely numbered lines pin both tail direction and cap.
	// SGR is interpreted by tmux and must not survive the plain crash capture.
	command := `i=1; while [ "$i" -le 207 ]; do printf 'line-%03d\n' "$i"; i=$((i+1)); done; printf '\033[31mdanger\033[0m\n'; exit 23`
	if _, err := svc.TMux.Create(context.Background(), tmux.Launch{Slug: session.Slug, CWD: cwd, Command: []string{"/bin/sh", "-c", command}}); err != nil {
		t.Fatal(err)
	}
	waitForDeadPane(t, svc.TMux, session.Slug, 23)

	// Independent clients race without a collection lease. Either may win the
	// durable artifact and either may find that the other's idempotent kill won.
	secondDB, err := store.Open(paths)
	if err != nil {
		t.Fatal(err)
	}
	defer secondDB.Close()
	second := svc
	second.Store = secondDB
	// Only the racing passes' snapshots count toward the kill barrier; the
	// setup's own list-panes calls (create, waitForDeadPane) are discarded.
	if err := os.WriteFile(lists, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, reconciler := range []Service{svc, second} {
		wg.Add(1)
		go func(reconciler Service) {
			defer wg.Done()
			errs <- reconciler.Reconcile(context.Background())
		}(reconciler)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent reconcile: %v", err)
		}
	}

	got, err := db.GetSession(context.Background(), session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "error" || got.StatusSource != "tmux" || got.PaneExitStatus == nil || *got.PaneExitStatus != 23 {
		t.Fatalf("crash verdict = %#v", got)
	}
	lines := strings.Split(got.CrashTail, "\n")
	if len(lines) != 200 || lines[0] != "line-011" || !strings.Contains(got.CrashTail, "danger") || !strings.Contains(lines[len(lines)-1], "Pane is dead (status 23") {
		t.Fatalf("crash tail has %d lines, first=%q last=%q", len(lines), lines[0], lines[len(lines)-1])
	}
	if strings.ContainsRune(got.CrashTail, '\x1b') {
		t.Fatalf("crash tail contains ANSI escape: %q", got.CrashTail)
	}
	live, err := svc.TMux.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(live) != 0 {
		t.Fatalf("dead tmux session was not collected: %#v", live)
	}

	// A later pass sees the deliberately absent tmux session but preserves the
	// terminal crash verdict and first writer's artifact.
	if err := svc.Reconcile(context.Background()); err != nil {
		t.Fatalf("repeat reconcile: %v", err)
	}
	after, err := db.GetSession(context.Background(), session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != "error" || after.PaneExitStatus == nil || *after.PaneExitStatus != 23 || after.CrashTail != got.CrashTail {
		t.Fatalf("repeat reconcile changed crash artifact: %#v", after)
	}
}

// TestReconcileAbsenceFromAStaleSnapshotKeepsAStoredCrash makes the
// crash-collection race deterministic. A pass that read its rows before the
// other client's crash write committed and listed tmux after that client's
// collection kill holds a stale "running" row and sees no session; its
// absence stop describes the collection, so the stored crash verdict, tail and
// exit status must stand.
func TestReconcileAbsenceFromAStaleSnapshotKeepsAStoredCrash(t *testing.T) {
	cwd := t.TempDir()
	svc, db, _, _ := newAgentTestService(t, nil, "stale-absence")
	session, err := db.CreateSession(context.Background(), store.CreateSessionInput{
		ID: "00000000-0000-4000-8000-000000000024", Name: "crasher", CWD: cwd,
		Agent: "claude", CapturedPath: "/bin", Status: "running", StatusSource: "hook", StatusAt: 1, CreatedAt: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	stale, err := db.GetSession(context.Background(), session.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The other client's collection: crash verdict stored, session killed.
	exit := 23
	if err := db.UpdateSessionStatus(context.Background(), store.StatusUpdateInput{
		SessionID: session.ID, Status: "error", Reason: "tmux pane exited with status 23", Source: "tmux",
		At: svc.Clock.Now().UnixMilli(), EventKind: "tmux.pane_dead", PaneExitStatus: &exit, CrashTail: "line-1\nline-2",
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.reconcileRow(context.Background(), stale, map[string]tmux.Session{}, 0); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetSession(context.Background(), session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "error" || got.StatusSource != "tmux" || got.PaneExitStatus == nil || *got.PaneExitStatus != 23 || got.CrashTail != "line-1\nline-2" {
		t.Fatalf("stale absence pass changed the stored crash verdict: %#v", got)
	}
}

func TestReconcileWithinBoundsAStalledTmuxCommand(t *testing.T) {
	home := t.TempDir()
	clock, err := config.NewClock("2025-01-02T03:04:05Z", "")
	if err != nil {
		t.Fatal(err)
	}
	paths := config.Paths{Home: home, LogDir: filepath.Join(home, "log"), StateDB: filepath.Join(home, "state.db")}
	db, err := store.Open(paths)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	logger, err := audit.New(paths, clock)
	if err != nil {
		t.Fatal(err)
	}
	stalled := filepath.Join(home, "stalled-tmux")
	if err := testexec.WriteFile(stalled, []byte("#!/bin/sh\nexec sleep 10\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	svc := Service{Store: db, TMux: tmux.Client{Binary: stalled, Socket: "stalled", Timeout: time.Hour}, Audit: logger, Clock: clock}

	started := time.Now()
	err = svc.ReconcileWithin(context.Background(), 30*time.Millisecond)
	elapsed := time.Since(started)
	if err == nil {
		t.Fatal("bounded reconcile unexpectedly succeeded")
	}
	// R164: deadline, not a budget. ReconcileWithin's 30ms argument is the
	// poll/wait bound under test -- this only proves the stalled tmux exec
	// (`sleep 10`) got cancelled by that bound instead of being awaited in
	// full. The 1s check has ~30x slack over the 30ms bound being tested, so
	// it is not a tight performance assertion that -race overhead could trip.
	if elapsed >= time.Second {
		t.Fatalf("stalled tmux held liveness pass for %s, want < 1s", elapsed)
	}
}

func TestCrashTailStripsControlsAndKeepsLast200Lines(t *testing.T) {
	var captured strings.Builder
	for i := 1; i <= 202; i++ {
		fmt.Fprintf(&captured, "line-%03d\n", i)
	}
	captured.WriteString("\x1b[31mred\x1b[0m\x00\n\x1b]0;hostile title\x07safe\x7f\n")
	got := crashTail([]byte(captured.String()), 200)
	lines := strings.Split(got, "\n")
	if len(lines) != 200 || lines[0] != "line-005" || lines[198] != "red" || lines[199] != "safe" {
		t.Fatalf("sanitized tail (%d lines): first=%q final=%q", len(lines), lines[0], lines[len(lines)-2:])
	}
	if strings.ContainsAny(got, "\x00\x1b\x7f") {
		t.Fatalf("sanitized tail retained controls: %q", got)
	}
}

func waitForDeadPane(t *testing.T, client tmux.Client, slug string, status int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		sessions, err := client.List(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, session := range sessions {
			if session.Name != "deck_"+slug {
				continue
			}
			for _, pane := range session.Panes {
				if pane.Dead && pane.DeadStatus != nil && *pane.DeadStatus == status {
					return
				}
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("session %q did not retain dead pane with status %d", slug, status)
}

func reconcileSession(t *testing.T, db *store.Store, id, name, cwd, agent, status, source string) store.Session {
	t.Helper()
	session, err := db.CreateSession(context.Background(), store.CreateSessionInput{ID: id, Name: name, CWD: cwd, Agent: agent, CapturedPath: "/bin", Status: status, StatusSource: source, StatusAt: 1, CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	return session
}

// startReconciler runs RunReconciler in the background and returns its stop
// function. Stop cancels and joins the loop; it is also registered as a test
// cleanup, so a failed assertion (t.Fatal) on any path still cancels and joins
// the goroutine before the test completes and nothing can report after that.
// snapshot is one liveness snapshot (list-panes) taken through snapshotRecorder.
type snapshot struct {
	at     time.Time
	absent bool // the session whose slug the recorder watches was not listed
}

// snapshotRecorder writes a tmux wrapper script that forwards every call to the
// real tmux and, for each list-panes call, appends when it started and whether
// its output named slug. The returned function reads the records so far.
func snapshotRecorder(t *testing.T, slug string) (binary string, snapshots func() []snapshot) {
	t.Helper()
	dir := t.TempDir()
	logPath := filepath.Join(dir, "snapshots")
	atPath := filepath.Join(dir, "at")
	outPath := filepath.Join(dir, "out")
	binary = filepath.Join(dir, "tmux-recorder")
	script := strings.NewReplacer("@LOG@", logPath, "@SLUG@", slug, "@AT@", atPath, "@OUT@", outPath).Replace(`#!/bin/sh
listing=0
for arg in "$@"; do
	[ "$arg" = list-panes ] && listing=1
done
if [ "$listing" = 0 ]; then
	exec tmux "$@"
fi
# One fork each for the clock, tmux and a single awk pass that echoes the
# output, decides presence and appends the record -- no command-substitution
# subshells, so the wrapper stays inside the client's command budget under
# the nightly -race fleet load.
date +%s%N > '@AT@'
tmux "$@" > '@OUT@'
rc=$?
read -r at < '@AT@'
awk -v at="$at" -v slug='@SLUG@' -v rec='@LOG@' '
	BEGIN { seen = "absent" }
	index($0, slug) { seen = "present" }
	{ print }
	END { printf "%s %s\n", at, seen >> rec }
' '@OUT@'
exit $rc
`)
	if err := testexec.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return binary, func() []snapshot {
		raw, err := os.ReadFile(logPath)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		var out []snapshot
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			var ns int64
			var seen string
			if _, err := fmt.Sscanf(line, "%d %s", &ns, &seen); err == nil {
				out = append(out, snapshot{at: time.Unix(0, ns), absent: seen == "absent"})
			}
		}
		return out
	}
}

func startReconciler(t *testing.T, service Service, interval time.Duration) (stop func() error) {
	t.Helper()
	return startObservedReconciler(t, service, interval, nil)
}

// startObservedReconciler is startReconciler with the loop's per-pass observer.
func startObservedReconciler(t *testing.T, service Service, interval time.Duration, afterPass func(skipped bool)) (stop func() error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- service.runReconciler(ctx, interval, afterPass) }()
	var once sync.Once
	var result error
	stop = func() error {
		once.Do(func() {
			cancel()
			result = <-done
		})
		return result
	}
	t.Cleanup(func() {
		if err := stop(); err != nil {
			t.Errorf("reconcile loop exited early: %v", err)
		}
	})
	return stop
}

func waitForStatus(t *testing.T, db *store.Store, id, want string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		rows, err := db.ListSessions(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.ID == id && row.Status == want {
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("session %q did not become %q within %s", id, want, timeout)
}

func auditContains(t *testing.T, path, sessionID, event string) bool {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		if strings.Contains(scanner.Text(), `"session_id":"`+sessionID+`"`) && strings.Contains(scanner.Text(), `"event":"`+event+`"`) {
			return true
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return false
}

// CallThatRanOut names the call and drops whatever a tmux command printed
// after its cause (pane text lives there), whatever wrapped the cause.
func TestBoundExceededErrorNamesTheCallAndDropsTrailingOutput(t *testing.T) {
	cause := errors.New("signal: killed")
	wrapped := fmt.Errorf("list tmux sessions for reconciliation: %w", fmt.Errorf("tmux -L s list-panes -a: %w: %s", cause, "PANE-TEXT"))
	got := (&BoundExceededError{Budget: time.Second, Err: wrapped}).CallThatRanOut()
	if want := "list tmux sessions for reconciliation: tmux -L s list-panes -a: signal: killed"; got != want {
		t.Fatalf("CallThatRanOut = %q, want %q", got, want)
	}
	flat := &BoundExceededError{Err: errors.New("plain failure")}
	if got := flat.CallThatRanOut(); got != "plain failure" || flat.Error() != "plain failure" {
		t.Fatalf("flat error: CallThatRanOut = %q, Error = %q", got, flat.Error())
	}
}

func TestReconcileWithinReportsOnlyItsOwnBoundAsBoundExceeded(t *testing.T) {
	svc := Service{Store: nil}
	if err := svc.ReconcileWithin(context.Background(), time.Second); err == nil {
		t.Fatal("misconfigured pass unexpectedly succeeded")
	} else if ranOut := (*BoundExceededError)(nil); errors.As(err, &ranOut) {
		t.Fatalf("a configuration error was reported as running out of the bound: %v", err)
	}
}

// R466 (#136): at the pass's deadline only a timeout-shaped error is running
// out of the bound; one test case per shape, and a failure that is none of them.
func TestTimeoutShapedErrorsAreTheOnesAtTheDeadlineThatRanOutOfTheBound(t *testing.T) {
	killed := func() error {
		cmd := exec.Command("/bin/sleep", "10")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		_ = cmd.Process.Kill()
		err := cmd.Wait()
		return fmt.Errorf("tmux -L s list-panes: %w: ", err)
	}()
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"context deadline exceeded", fmt.Errorf("list sessions: %w", context.DeadlineExceeded), true},
		{"bounded begin busy", fmt.Errorf("begin: %w", busyError(t)), true},
		{"tmux child killed", killed, true},
		{"killed child's output pipe still held after the grace", fmt.Errorf("tmux -L s list-panes: %w: ", exec.ErrWaitDelay), true},
		{"database closed", errors.New("sql: database is closed"), false},
		{"tmux exit status 1", fmt.Errorf("tmux: %w", exitStatusOne(t)), false},
		{"no tmux binary", &exec.Error{Name: "tmux", Err: exec.ErrNotFound}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := timeoutShaped(tc.err); got != tc.want {
				t.Fatalf("timeoutShaped(%v) = %v, want %v", tc.err, got, tc.want)
			}
			spent, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
			defer cancel()
			<-spent.Done()
			if got := ranOutOfBound(context.Background(), spent, tc.err); got != tc.want {
				t.Fatalf("ranOutOfBound at the deadline = %v, want %v", got, tc.want)
			}
		})
	}
}

func exitStatusOne(t *testing.T) error {
	t.Helper()
	err := exec.Command("/bin/sh", "-c", "exit 1").Run()
	if err == nil {
		t.Fatal("exit 1 succeeded")
	}
	return err
}

// busyError is the error SQLite gives a write whose lock wait ran out.
func busyError(t *testing.T) error {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "busy.db")
	open := func() *sql.Conn {
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		conn, err := db.Conn(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return conn
	}
	holder, other := open(), open()
	ctx := context.Background()
	if _, err := holder.ExecContext(ctx, "CREATE TABLE t(x)"); err != nil {
		t.Fatal(err)
	}
	if _, err := holder.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	if _, err := other.ExecContext(ctx, "PRAGMA busy_timeout=1"); err != nil {
		t.Fatal(err)
	}
	_, err := other.ExecContext(ctx, "BEGIN IMMEDIATE")
	if err == nil || !store.IsBusy(err) {
		t.Fatalf("second writer err = %v, want SQLite busy", err)
	}
	return err
}
