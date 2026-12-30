package hookrecv

import (
	"context"
	"fmt"
	"testing"
)

// R542: only a prompt or stop hook of the row's current launch marks the
// conversation it names as used.
func TestOnlyPromptAndStopHooksOfTheCurrentLaunchMarkTheConversationUsed(t *testing.T) {
	cases := []struct {
		name, event, hookToken string
		want                   bool
	}{
		{name: "prompt", event: "UserPromptSubmit", hookToken: "gen-current", want: true},
		{name: "stop", event: "Stop", hookToken: "gen-current", want: true},
		{name: "session start", event: "SessionStart", hookToken: "gen-current"},
		{name: "session end", event: "SessionEnd", hookToken: "gen-current"},
		{name: "prompt of a replaced launch", event: "UserPromptSubmit", hookToken: "gen-killed"},
		{name: "stop of a replaced launch", event: "Stop", hookToken: "gen-killed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := newHookStore(t)
			createHookSession(t, db, "row", "claude", "conversation-1")
			if _, err := db.DB().Exec(`UPDATE sessions SET launch_lease_owner = '4242@boot#gen-current' WHERE id = 'row'`); err != nil {
				t.Fatal(err)
			}
			raw := []byte(fmt.Sprintf(`{"hook_event_name":%q,"session_id":"conversation-1"}`, tc.event))
			if _, err := Receive(context.Background(), db, raw, "row", tc.hookToken, 20); err != nil {
				t.Fatalf("receive: %v", err)
			}
			row, err := db.GetSession(context.Background(), "row")
			if err != nil {
				t.Fatal(err)
			}
			if row.ConversationUsed != tc.want {
				t.Fatalf("conversation used = %v, want %v", row.ConversationUsed, tc.want)
			}
		})
	}
}
