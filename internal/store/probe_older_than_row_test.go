package store

import (
	"context"
	"path/filepath"
	"testing"
)

// R434, SPEC §7: a probe is dated by the moment its capture was issued, so one
// that commits after the row took newer evidence read the pane before it and
// must not replace that evidence; its event is still recorded under its own
// sample time. A probe at or after the row's moment is the newest evidence and
// wins as before.
func TestProbeOlderThanTheRowLosesToIt(t *testing.T) {
	cases := []struct {
		name           string
		rowStatus      string
		rowSource      string
		rowAt          int64
		probe          string
		probeAt        int64
		wantStatus     string
		wantSource     string
		wantAt         int64
		wantProbeEvent bool
	}{
		{"a startup running probe does not replace the turn's idle probe", "idle", "probe", 5200, "running", 2000, "idle", "probe", 5200, true},
		{"an older idle probe does not replace a newer running probe", "running", "probe", 5200, "idle", 2000, "running", "probe", 5200, true},
		{"an older probe does not replace a stale hook verdict", "idle", "hook", 5200, "running", 2000, "idle", "hook", 5200, true},
		{"a newer probe replaces the row", "idle", "probe", 5200, "running", 5300, "running", "probe", 5300, true},
		{"a probe in the row's own millisecond replaces it", "idle", "probe", 5200, "running", 5200, "running", "probe", 5200, true},
		{"a newer probe replaces a stale hook verdict", "idle", "hook", 5200, "running", 9000000, "running", "probe", 9000000, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			home := t.TempDir()
			db, err := OpenPath(home, filepath.Join(home, "state.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			if _, err := db.CreateSession(ctx, CreateSessionInput{
				ID: "s", Name: "s", CWD: "/work", Agent: "claude", CapturedPath: "/bin",
				Status: tc.rowStatus, StatusSource: tc.rowSource, StatusAt: tc.rowAt, CreatedAt: 1,
			}); err != nil {
				t.Fatal(err)
			}
			if err := db.UpdateSessionStatus(ctx, StatusUpdateInput{
				SessionID: "s", Status: tc.probe, Reason: "probe", Source: "probe", At: tc.probeAt,
				StaleAfter: 1000, EventKind: "probe." + tc.probe,
			}); err != nil {
				t.Fatal(err)
			}
			var status, source string
			var at int64
			if err := db.db.QueryRowContext(ctx, `SELECT status, status_source, status_at FROM sessions WHERE id = 's'`).Scan(&status, &source, &at); err != nil {
				t.Fatal(err)
			}
			if status != tc.wantStatus || source != tc.wantSource || at != tc.wantAt {
				t.Errorf("row = %s/%s at %d, want %s/%s at %d", status, source, at, tc.wantStatus, tc.wantSource, tc.wantAt)
			}
			var events int
			if err := db.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE session_id = 's' AND kind = ? AND at = ?`,
				"probe."+tc.probe, tc.probeAt).Scan(&events); err != nil {
				t.Fatal(err)
			}
			if (events == 1) != tc.wantProbeEvent {
				t.Errorf("probe events at %d = %d, want recorded=%v", tc.probeAt, events, tc.wantProbeEvent)
			}
		})
	}
}
