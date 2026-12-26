package store

import (
	"context"
	"testing"
)

// R522: the write that moves an answered dialog's row on applies only to a row
// still waiting for the reason it names, and it is the one tmux write that
// leaves `waiting`.
func TestAnsweredDialogTransitionIsConditionalOnStatusAndReason(t *testing.T) {
	for name, tc := range map[string]struct {
		status, reason, expected string
		want                     string
	}{
		"still waiting for folder trust": {status: "waiting", reason: "folder trust", expected: "folder trust", want: "starting"},
		"waiting for something else":     {status: "waiting", reason: "permission prompt", expected: "folder trust", want: "waiting"},
		"a hook moved it":                {status: "idle", reason: "folder trust", expected: "folder trust", want: "idle"},
		"tmux cannot leave waiting":      {status: "waiting", reason: "folder trust", want: "waiting"},
	} {
		t.Run(name, func(t *testing.T) {
			db := openRepeatStore(t)
			ctx := context.Background()
			if _, err := db.CreateSession(ctx, CreateSessionInput{
				ID: "s", Name: "s", CWD: "/work", Agent: "claude", CapturedPath: "/bin",
				Status: tc.status, StatusSource: "probe", StatusAt: 100, CreatedAt: 100,
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := db.db.ExecContext(ctx, `UPDATE sessions SET status_reason = ? WHERE id = 's'`, tc.reason); err != nil {
				t.Fatal(err)
			}
			if err := db.UpdateSessionStatus(ctx, StatusUpdateInput{
				SessionID: "s", Status: "starting", Source: "tmux", At: 200,
				ExpectedStatus: "waiting", ExpectedReason: tc.expected, NoEvent: true,
			}); err != nil {
				t.Fatal(err)
			}
			row, err := db.GetSession(ctx, "s")
			if err != nil || row.Status != tc.want {
				t.Fatalf("status = %q, %v, want %q", row.Status, err, tc.want)
			}
		})
	}
}

// R522: the first message is pending only while its `ctl.new` records one, no
// launch.ready follows it and no turn has ended.
func TestFirstMessagePending(t *testing.T) {
	message := `{"bytes":2,"sha256":"000000000000"}`
	for name, tc := range map[string]struct {
		events []string
		bare   bool
		want   bool
	}{
		"created with a message":    {events: []string{"launch.ready", "ctl.new"}, want: true},
		"created without a message": {events: []string{"ctl.new"}, bare: true},
		"not created by -ctl":       {events: []string{"launch.ready"}},
		"resumed since":             {events: []string{"ctl.new", "launch.ready"}},
		"a turn has ended":          {events: []string{"ctl.new", "stop"}},
		"a turn has failed":         {events: []string{"ctl.new", "stop_failure"}},
		"a session that only asked": {events: []string{"ctl.new", "probe.waiting", "ctl.answer"}, want: true},
	} {
		t.Run(name, func(t *testing.T) {
			db := openRepeatStore(t)
			ctx := context.Background()
			if _, err := db.CreateSession(ctx, CreateSessionInput{
				ID: "s", Name: "s", CWD: "/work", Agent: "claude", CapturedPath: "/bin",
				Status: "starting", StatusSource: "user", StatusAt: 1, CreatedAt: 1,
			}); err != nil {
				t.Fatal(err)
			}
			for i, kind := range tc.events {
				payload := ""
				if kind == "ctl.new" && !tc.bare {
					payload = message
				}
				if err := db.RecordSessionEventPayload(ctx, "s", kind, "", payload, int64(10+i)); err != nil {
					t.Fatal(err)
				}
			}
			got, err := db.FirstMessagePending(ctx, "s")
			if err != nil || got != tc.want {
				t.Fatalf("pending = %v, %v, want %v", got, err, tc.want)
			}
		})
	}
}

// A closed store reports the failure rather than "nothing pending".
func TestFirstMessagePendingReportsAReadFailure(t *testing.T) {
	db := openRepeatStore(t)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.FirstMessagePending(context.Background(), "s"); err == nil {
		t.Fatal("a closed store was read")
	}
}
