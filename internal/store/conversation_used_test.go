package store

import (
	"context"
	"testing"
)

// R542: the two used marks follow the ids the row holds. A new current id is
// not used until deck sees a message of it; the locked conversation keeps its
// own mark.
func TestUsedMarksFollowTheConversationIDs(t *testing.T) {
	st, session := namingStore(t, "conv-a")
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	want := func(step string, current, locked bool) {
		t.Helper()
		row := namingRead(t, st)
		if row.ConversationUsed != current || row.ResumePinUsed != locked {
			t.Fatalf("%s: used (current, locked) = (%v, %v), want (%v, %v)", step, row.ConversationUsed, row.ResumePinUsed, current, locked)
		}
	}
	want("new row", false, false)
	must(st.MarkConversationUsed(ctx, session.ID, "conv-other"))
	want("a mark for an id the row does not hold", false, false)
	must(st.MarkConversationUsed(ctx, session.ID, "conv-a"))
	want("a message", true, false)
	must(st.SetResumePin(ctx, session.ID, "conv-a", "user", 2))
	want("locking the used conversation", true, true)
	must(st.SetConversationID(ctx, session.ID, "conv-b", "hook", 3))
	want("a new id", false, true)
	must(st.SetConversationID(ctx, session.ID, "conv-b", "hook", 4))
	want("the same id again", false, true)
	must(st.SetConversationID(ctx, session.ID, "conv-a", "hook", 5))
	want("back to the locked id", true, true)
	_, err := st.SetConversationIDNamed(ctx, session.ID, "conv-c", "hook", namingRead(t, st).NameGuard(), chosen("named"), 6)
	must(err)
	want("a new id with its name", false, true)
	must(st.MarkConversationUsed(ctx, session.ID, "conv-c"))
	must(st.SetResumePin(ctx, session.ID, "conv-a", "user", 7))
	want("locking the locked id again", true, true)
	must(st.SetResumePin(ctx, session.ID, "conv-new-pin", "user", 8))
	want("locking an id with no message", true, false)
	must(st.SetResumeStateAuto(ctx, session.ID, "user", 9))
	want("unlocking", true, false)
	must(st.ForgetConversationID(ctx, session.ID, "conv-c", "resume", 10))
	want("forgetting the id", false, false)
}

// R542: the mark rides the hook's status write and lands also when the verdict
// does not.
func TestStatusUpdateMarksTheNamedConversationUsed(t *testing.T) {
	st, session := namingStore(t, "conv-a")
	err := st.UpdateSessionStatus(context.Background(), StatusUpdateInput{
		SessionID: session.ID, Status: "idle", Source: "hook", At: 2, EventKind: "stop",
		UsedConversationID: "conv-a", AllowedCurrentStatuses: []string{"no-such-status"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if row := namingRead(t, st); !row.ConversationUsed {
		t.Fatal("the conversation is not marked used")
	}
}
