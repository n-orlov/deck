package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

const leaseTestNow int64 = 1_735_789_245_000

func newLeaseTestSession(t *testing.T, store *Store, id, status string) {
	t.Helper()
	ctx := context.Background()
	if _, err := store.CreateSession(ctx, CreateSessionInput{
		ID: id, Name: "lease-" + id, CWD: "/work/" + id, Agent: "claude", CapturedPath: "/bin",
		Status: status, StatusAt: 1, CreatedAt: 1,
	}); err != nil {
		t.Fatalf("create lease test session: %v", err)
	}
}

func setRawLease(t *testing.T, store *Store, id, owner string, until int64) {
	t.Helper()
	if _, err := store.DB().Exec(`UPDATE sessions SET launch_lease_owner = ?, launch_lease_until = ? WHERE id = ?`,
		owner, until, id); err != nil {
		t.Fatalf("set raw lease fixture: %v", err)
	}
}

func TestAcquireLaunchLeaseRequiresTimestamp(t *testing.T) {
	home := t.TempDir()
	store, err := OpenPath(home, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const id = "00000000-0000-4000-8000-000000000100"
	newLeaseTestSession(t, store, id, "stopped")

	_, err = store.AcquireLaunchLease(context.Background(), id, "12345@boot-a", 30*time.Second, 0)
	if err == nil || err.Error() != "launch lease timestamp is required" {
		t.Fatalf("missing timestamp error = %v; want launch lease timestamp is required", err)
	}
	got, err := store.GetSession(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "stopped" {
		t.Fatalf("status = %q after rejected missing timestamp; want stopped", got.Status)
	}
}

func TestAcquireLaunchLeaseFreshSucceeds(t *testing.T) {
	home := t.TempDir()
	store, err := OpenPath(home, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const id = "00000000-0000-4000-8000-000000000101"
	newLeaseTestSession(t, store, id, "stopped")

	owner := "12345@boot-a"
	result, err := store.AcquireLaunchLease(context.Background(), id, owner, time.Second*30, leaseTestNow)
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != LaunchLeaseAcquired {
		t.Fatalf("outcome = %v; want acquired", result.Outcome)
	}
	got, err := store.GetSession(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "starting" {
		t.Fatalf("status = %q; want starting", got.Status)
	}
	var eventCount int
	var eventAt, leaseUntil int64
	if err := store.DB().QueryRow(`SELECT COUNT(*), at FROM events WHERE session_id = ? AND kind = 'launch_lease_acquired'`, id).
		Scan(&eventCount, &eventAt); err != nil {
		t.Fatal(err)
	}
	if eventCount != 1 {
		t.Fatalf("launch_lease_acquired events = %d; want 1", eventCount)
	}
	if eventAt != leaseTestNow {
		t.Fatalf("launch_lease_acquired at = %d; want explicit timestamp %d", eventAt, leaseTestNow)
	}
	if err := store.DB().QueryRow(`SELECT launch_lease_until FROM sessions WHERE id = ?`, id).Scan(&leaseUntil); err != nil {
		t.Fatal(err)
	}
	if want := leaseTestNow + (30 * time.Second).Milliseconds(); leaseUntil != want {
		t.Fatalf("launch_lease_until = %d; want %d derived from explicit timestamp", leaseUntil, want)
	}
}

func TestAcquireLaunchLeaseLiveOwnerInTTLIsNotBreakable(t *testing.T) {
	home := t.TempDir()
	store, err := OpenPath(home, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const id = "00000000-0000-4000-8000-000000000102"
	newLeaseTestSession(t, store, id, "stopped")

	// This test process itself is guaranteed alive, and its own boot id is
	// whatever CurrentLaunchLeaseOwner reports, so a lease "owned" by this
	// process is a live, in-boot owner by construction.
	liveOwner := CurrentLaunchLeaseOwner()
	future := leaseTestNow + time.Minute.Milliseconds()
	setRawLease(t, store, id, liveOwner, future)

	result, err := store.AcquireLaunchLease(context.Background(), id, "99999@boot-other", time.Second*30, leaseTestNow)
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != LaunchLeaseHeldElsewhere {
		t.Fatalf("outcome = %v; want held elsewhere", result.Outcome)
	}
	if result.HeldBy != liveOwner {
		t.Fatalf("held by = %q; want %q", result.HeldBy, liveOwner)
	}
	got, err := store.GetSession(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "stopped" {
		t.Fatalf("status = %q; want unchanged stopped", got.Status)
	}
}

func TestAcquireLaunchLeaseNonStoppedIsDistinctFromHeldLease(t *testing.T) {
	home := t.TempDir()
	store, err := OpenPath(home, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const id = "00000000-0000-4000-8000-000000000106"
	newLeaseTestSession(t, store, id, "waiting")

	result, err := store.AcquireLaunchLease(context.Background(), id, "99999@boot-other", 30*time.Second, leaseTestNow)
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != LaunchLeaseNotLeasable {
		t.Fatalf("outcome = %v; want not leasable", result.Outcome)
	}
	if result.HeldStatus != "waiting" {
		t.Fatalf("held status = %q; want waiting", result.HeldStatus)
	}
	if result.Outcome == LaunchLeaseHeldElsewhere {
		t.Fatal("non-stopped row was misreported as a live held lease")
	}
}

func TestAcquireLaunchLeaseExpiredTTLIsBreakable(t *testing.T) {
	home := t.TempDir()
	store, err := OpenPath(home, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const id = "00000000-0000-4000-8000-000000000103"
	newLeaseTestSession(t, store, id, "stopped")

	liveOwner := CurrentLaunchLeaseOwner()
	past := leaseTestNow - time.Minute.Milliseconds()
	setRawLease(t, store, id, liveOwner, past)

	newOwner := "22222@boot-new"
	result, err := store.AcquireLaunchLease(context.Background(), id, newOwner, time.Second*30, leaseTestNow)
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != LaunchLeaseAcquired {
		t.Fatalf("outcome = %v; want acquired despite live owner, because TTL expired", result.Outcome)
	}
	got, err := store.GetSession(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "starting" {
		t.Fatalf("status = %q; want starting", got.Status)
	}
}

func TestAcquireLaunchLeaseDeadPIDIsBreakable(t *testing.T) {
	home := t.TempDir()
	store, err := OpenPath(home, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const id = "00000000-0000-4000-8000-000000000104"
	newLeaseTestSession(t, store, id, "stopped")

	// A pid this large is never a real process; boot id matches the current
	// boot deliberately so only the pid liveness check is exercised.
	deadOwner := "9999999@" + currentBootIDForTest()
	future := leaseTestNow + time.Minute.Milliseconds()
	setRawLease(t, store, id, deadOwner, future)

	newOwner := "33333@boot-new"
	result, err := store.AcquireLaunchLease(context.Background(), id, newOwner, time.Second*30, leaseTestNow)
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != LaunchLeaseAcquired {
		t.Fatalf("outcome = %v; want acquired, dead pid should be breakable", result.Outcome)
	}
}

func TestAcquireLaunchLeaseNeverWedgesTheRow(t *testing.T) {
	home := t.TempDir()
	store, err := OpenPath(home, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const id = "00000000-0000-4000-8000-000000000105"
	newLeaseTestSession(t, store, id, "stopped")

	liveOwner := CurrentLaunchLeaseOwner()
	future := leaseTestNow + time.Minute.Milliseconds()
	setRawLease(t, store, id, liveOwner, future)

	// First attempt is correctly refused (live, in-TTL owner).
	blocked, err := store.AcquireLaunchLease(context.Background(), id, "44444@boot-x", time.Second*30, leaseTestNow)
	if err != nil {
		t.Fatal(err)
	}
	if blocked.Outcome != LaunchLeaseHeldElsewhere {
		t.Fatalf("outcome = %v; want held elsewhere", blocked.Outcome)
	}

	// Simulate the holder legitimately releasing the lease (ReleaseLaunchLease
	// does this for real when a launch concludes, R75) — a subsequent
	// legitimate acquire by a different owner must still work; the row must not
	// stay wedged just because it was once refused.
	setRawLease(t, store, id, "", 0)
	newOwner := "55555@boot-y"
	retry, err := store.AcquireLaunchLease(context.Background(), id, newOwner, time.Second*30, leaseTestNow)
	if err != nil {
		t.Fatal(err)
	}
	if retry.Outcome != LaunchLeaseAcquired {
		t.Fatalf("retry outcome = %v; want acquired, row must not be wedged", retry.Outcome)
	}
	got, err := store.GetSession(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "starting" {
		t.Fatalf("status = %q; want starting", got.Status)
	}
}

// TestAcquireLaunchLeaseClearsTheReplacedPanesCrashVerdict pins the column
// write itself (#9): a resume that is about to create a NEW pane must not carry
// the PREVIOUS pane's exit status and crash tail forward, on the same rationale
// as the killed_by_user clear beside it. Both columns have control-flow
// meaning, so a stale value is not a harmless leftover: it removes the row from
// reconciliation and drops the new pane's hooks.
func TestAcquireLaunchLeaseClearsTheReplacedPanesCrashVerdict(t *testing.T) {
	home := t.TempDir()
	store, err := OpenPath(home, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	const id = "00000000-0000-4000-8000-000000000107"
	newLeaseTestSession(t, store, id, "running")

	exit := 137
	if err := store.UpdateSessionStatus(ctx, StatusUpdateInput{
		SessionID: id, Status: "error", Reason: "tmux pane exited with status 137",
		Source: "tmux", At: leaseTestNow - 2, EventKind: "tmux.pane_dead",
		PaneExitStatus: &exit, CrashTail: "agent: killed",
	}); err != nil {
		t.Fatalf("store the crash verdict: %v", err)
	}
	if err := store.UpdateSessionStatus(ctx, StatusUpdateInput{
		SessionID: id, Status: "stopped", Reason: "killed by user",
		Source: "user", At: leaseTestNow - 1, EventKind: "killed", KilledByUser: true,
	}); err != nil {
		t.Fatalf("kill the crashed row: %v", err)
	}
	before, err := store.GetSession(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if before.Status != "stopped" || !before.KilledByUser || before.PaneExitStatus == nil || before.CrashTail == "" {
		t.Fatalf("fixture is not discriminating: %#v", before)
	}

	result, err := store.AcquireLaunchLease(ctx, id, "12345@boot-a", 30*time.Second, leaseTestNow)
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != LaunchLeaseAcquired {
		t.Fatalf("outcome = %v; want acquired", result.Outcome)
	}
	got, err := store.GetSession(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "starting" || got.KilledByUser {
		t.Fatalf("resumed row = status %q killed_by_user %v; want starting/false", got.Status, got.KilledByUser)
	}
	if got.PaneExitStatus != nil {
		t.Fatalf("pane_exit_status = %d after resume; want it cleared with the pane it described", *got.PaneExitStatus)
	}
	if got.CrashTail != "" {
		t.Fatalf("crash_tail = %q after resume; want it cleared with the pane it described", got.CrashTail)
	}
	// Read the raw columns too: GetSession maps SQL NULL to nil/"", so this
	// distinguishes "cleared" from "scanned as empty".
	var rawExit sql.NullInt64
	var rawTail sql.NullString
	if err := store.DB().QueryRow(`SELECT pane_exit_status, crash_tail FROM sessions WHERE id = ?`, id).Scan(&rawExit, &rawTail); err != nil {
		t.Fatal(err)
	}
	if rawExit.Valid || rawTail.Valid {
		t.Fatalf("raw columns after resume: pane_exit_status valid=%v crash_tail valid=%v; want both NULL", rawExit.Valid, rawTail.Valid)
	}
}

func currentBootIDForTest() string {
	return bootID()
}

// R486: the id-less acquisition also leases an `error` row that holds no
// conversation id, and nothing else beyond what the plain one leases.
func TestAcquireRelaunchLeaseOfAnIDlessError(t *testing.T) {
	home := t.TempDir()
	store, err := OpenPath(home, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	for i, tc := range []struct {
		status, conversationID string
		plain, idless          LaunchLeaseOutcome
	}{
		{"stopped", "", LaunchLeaseAcquired, LaunchLeaseAcquired},
		{"error", "", LaunchLeaseNotLeasable, LaunchLeaseAcquired},
		{"error", "conv-1", LaunchLeaseNotLeasable, LaunchLeaseNotLeasable},
		{"running", "", LaunchLeaseNotLeasable, LaunchLeaseNotLeasable},
		{"starting", "", LaunchLeaseNotLeasable, LaunchLeaseNotLeasable},
	} {
		for name, acquire := range map[string]func(context.Context, string, string, time.Duration, int64) (LaunchLeaseResult, error){
			"plain": store.AcquireLaunchLease,
			"idless": func(ctx context.Context, id, owner string, ttl time.Duration, at int64) (LaunchLeaseResult, error) {
				checked, err := store.GetSession(ctx, id)
				if err != nil {
					return LaunchLeaseResult{}, err
				}
				return store.AcquireRelaunchLease(ctx, checked, owner, ttl, at, true)
			},
		} {
			want := tc.plain
			if name == "idless" {
				want = tc.idless
			}
			id := fmt.Sprintf("00000000-0000-4000-8000-%06d%06d", i, len(name))
			newLeaseTestSession(t, store, id, tc.status)
			if _, err := store.DB().Exec(`UPDATE sessions SET conversation_id = NULLIF(?, '') WHERE id = ?`, tc.conversationID, id); err != nil {
				t.Fatal(err)
			}
			result, err := acquire(ctx, id, CurrentLaunchLeaseOwner(), time.Minute, leaseTestNow)
			if err != nil || result.Outcome != want {
				t.Errorf("%s %s/%q = %+v, %v; want outcome %v", name, tc.status, tc.conversationID, result, err, want)
				continue
			}
			row, err := store.GetSession(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			wantStatus := tc.status
			if want == LaunchLeaseAcquired {
				wantStatus = "starting"
			}
			if row.Status != wantStatus {
				t.Errorf("%s %s/%q left status %q, want %q", name, tc.status, tc.conversationID, row.Status, wantStatus)
			}
		}
	}
}

// relaunchChanges are updates of a row between a relaunch decision and its use;
// all but the first two change what the decision was made on.
var relaunchChanges = []string{
	"", // unchanged
	"name = 'renamed'",
	"conversation_id = 'conv-2'",
	"conversation_used = 1",
	"resume_pin = 'conv-3', resume_state = 'pinned'",
	"resume_pin_used = 1",
	"resume_state = 'fresh-once'",
	"launch_lease_owner = '1@boot#another'",
}

// R543: a relaunch takes the lease only while the row is the one it was
// decided on; a row that changed since is refused and not modified.
func TestAcquireRelaunchLeaseRefusesARowThatChanged(t *testing.T) {
	home := t.TempDir()
	store, err := OpenPath(home, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	for i, change := range relaunchChanges {
		id := fmt.Sprintf("00000000-0000-4000-9000-%012d", i)
		newLeaseTestSession(t, store, id, "stopped")
		checked, err := store.GetSession(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		want := LaunchLeaseAcquired
		if i > 1 {
			want = LaunchLeaseRowChanged
		}
		if change != "" {
			if _, err := store.DB().Exec(`UPDATE sessions SET `+change+` WHERE id = ?`, id); err != nil {
				t.Fatal(err)
			}
		}
		result, err := store.AcquireRelaunchLease(ctx, checked, CurrentLaunchLeaseOwner(), time.Minute, leaseTestNow, false)
		if err != nil || result.Outcome != want {
			t.Errorf("after %q: %+v, %v; want outcome %v", change, result, err, want)
		}
		row, err := store.GetSession(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if refused := want == LaunchLeaseRowChanged; refused != (row.Status == "stopped") {
			t.Errorf("after %q: the row is %q", change, row.Status)
		}
	}
}
