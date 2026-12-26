package hookrecv

import (
	"context"
	"encoding/json"
	"testing"
)

// R518: a forged SessionStart whose conversation id starts with "-" or holds a
// control character stores no id, for every kind that takes its id from a
// hook. The plain id of the first case shows that the same payload does store.
func TestForgedSessionStartStoresNoDashOrControlID(t *testing.T) {
	ids := []struct{ name, id, stored string }{
		{"plain", "conv-1", "conv-1"},
		{"leading dash", "-x", ""},
		{"long option", "--yolo", ""},
		{"newline", "conv\n1", ""},
		{"escape sequence", "conv\x1b]52;c;eA==\a", ""},
		{"nul", "conv\x00", ""},
		{"delete", "conv\x7f", ""},
		{"c1 control", "conv\u009b", ""},
	}
	for _, kind := range []string{"claude", "codex", "pi", "qwen", "agy"} {
		for _, tc := range ids {
			t.Run(kind+" "+tc.name, func(t *testing.T) {
				db := newHookStore(t)
				createHookSession(t, db, "row-1", kind, "")
				result, err := Receive(context.Background(), db, forgedSessionStart(t, kind, tc.id), "row-1", "", 10)
				if err != nil || result.SessionID != "row-1" || result.Kind != "session_start" {
					t.Fatalf("receive = %#v, %v; want the row's session_start", result, err)
				}
				row, err := db.GetSession(context.Background(), "row-1")
				if err != nil {
					t.Fatal(err)
				}
				if row.ConversationID != tc.stored {
					t.Fatalf("stored conversation id = %q, want %q", row.ConversationID, tc.stored)
				}
			})
		}
	}
}

// forgedSessionStart is a SessionStart of kind naming conversation id.
func forgedSessionStart(t *testing.T, kind, id string) []byte {
	t.Helper()
	payload := map[string]any{"hook_event_name": "SessionStart", "session_id": id, "source": "startup"}
	if kind == "agy" {
		payload = map[string]any{"hookEventName": "SessionStart", "conversationId": id, "rootConversationId": id}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
