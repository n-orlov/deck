package store

import (
	"context"
	"testing"
)

// R554: every write about a command deck types checks, in its own transaction,
// what its writer must still hold.
func TestCommandGuardRefusesWhatItsWriterNoLongerHolds(t *testing.T) {
	const at, until = 1000, 2000
	guards := map[string]CommandGuard{
		"kept push":            {Claimed: true, Named: true},
		"launch name":          {Named: true, Launched: true, Generation: "gen-1"},
		"clearing for message": {},
	}
	// refused names the guards a change takes the write away from.
	changes := map[string]struct {
		change  string
		refused []string
	}{
		"nothing":            {`UPDATE sessions SET name = name`, nil},
		"claim run out":      {`UPDATE sessions SET push_claim_until = 1000`, []string{"kept push"}},
		"claim taken over":   {`UPDATE sessions SET push_claim_owner = 'b'`, []string{"kept push"}},
		"hold run out":       {`UPDATE sessions SET pane_lock_until = 1000`, []string{"kept push", "launch name", "clearing for message"}},
		"hold taken over":    {`UPDATE sessions SET pane_lock_owner = 'b'`, []string{"kept push", "launch name", "clearing for message"}},
		"hold given back":    {`UPDATE sessions SET pane_lock_owner = NULL`, []string{"kept push", "launch name", "clearing for message"}},
		"renamed":            {`UPDATE sessions SET rename_revision = rename_revision + 1`, []string{"kept push", "launch name"}},
		"launched once more": {`UPDATE sessions SET launch_lease_owner = 'me#gen-2'`, []string{"launch name"}},
	}
	for name, tc := range changes {
		for writer, guard := range guards {
			t.Run(name+"/"+writer, func(t *testing.T) {
				ctx := context.Background()
				st, session := namingStore(t, "c1")
				exec := func(query string, args ...any) {
					t.Helper()
					if _, err := st.DB().Exec(query, args...); err != nil {
						t.Fatal(err)
					}
				}
				exec(`UPDATE sessions SET push_due_name = 'two', launch_lease_owner = 'me#gen-1'`)
				claim := PushClaim{SessionID: session.ID, Owner: "a", Revision: session.RenameRevision, At: at, Until: until}
				if claimed, err := st.ClaimPush(ctx, claim); err != nil || !claimed {
					t.Fatalf("claim = %v, %v", claimed, err)
				}
				exec(tc.change)
				allowed := true
				for _, refused := range tc.refused {
					allowed = allowed && refused != writer
				}
				guard.SessionID, guard.Owner, guard.At, guard.Revision = session.ID, "a", at, session.RenameRevision
				left := LeftCommand{Command: "/rename two"}
				kept, err := st.SetLeftCommand(ctx, guard, left)
				if err != nil || kept != allowed {
					t.Fatalf("kept = %v, %v; want %v", kept, err, allowed)
				}
				if got := namingRead(t, st).LeftCommand; (got == left) != allowed {
					t.Fatalf("kept command = %+v, allowed %v", got, allowed)
				}
			})
		}
	}
}

// R554: a send is begun and cancelled only under the kept push's guard.
func TestPushSendIsBegunAndCancelledOnlyWhileHeld(t *testing.T) {
	const at, until = 1000, 2000
	for name, change := range map[string]string{
		"claim run out": `UPDATE sessions SET push_claim_until = 1000`,
		"hold run out":  `UPDATE sessions SET pane_lock_until = 1000`,
		"renamed":       `UPDATE sessions SET rename_revision = rename_revision + 1`,
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			st, session := namingStore(t, "c1")
			exec := func(query string) {
				t.Helper()
				if _, err := st.DB().Exec(query); err != nil {
					t.Fatal(err)
				}
			}
			exec(`UPDATE sessions SET push_due_name = 'two'`)
			send := PushSend{
				PushClaim:    PushClaim{SessionID: session.ID, Owner: "a", Revision: session.RenameRevision, At: at, Until: until},
				Conversation: "c1", SentName: "two",
				Left:  LeftCommand{Command: "/rename two"},
				Prior: LeftCommand{Command: "/rename earlier"},
			}
			if claimed, err := st.ClaimPush(ctx, send.PushClaim); err != nil || !claimed {
				t.Fatalf("claim = %v, %v", claimed, err)
			}
			held := `UPDATE sessions SET push_claim_until = 2000, pane_lock_until = 2000, rename_revision = 0`
			exec(change)
			if began, err := st.BeginPushSend(ctx, send); err != nil || began {
				t.Fatalf("began = %v, %v", began, err)
			}
			if got := namingRead(t, st); got.PushSends != 0 || got.LeftCommand != (LeftCommand{}) || len(got.SentNames) != 0 {
				t.Fatalf("a refused send wrote: sends %d, left %+v, sent %q", got.PushSends, got.LeftCommand, got.SentNames)
			}
			exec(held)
			if began, err := st.BeginPushSend(ctx, send); err != nil || !began {
				t.Fatalf("began while held = %v, %v", began, err)
			}
			exec(change)
			if err := st.CancelPushSend(ctx, send); err != nil {
				t.Fatal(err)
			}
			got := namingRead(t, st)
			if got.PushSends != 1 || got.PendingHarnessName != "two" || got.LeftCommand != send.Left {
				t.Fatalf("a refused cancel wrote: sends %d, pending %q, left %+v", got.PushSends, got.PendingHarnessName, got.LeftCommand)
			}
		})
	}
}
