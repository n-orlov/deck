package store

import (
	"context"
	"path/filepath"
	"testing"
)

// R434: a first turn has begun at the session's first user_prompt_submitted and
// ended at a stop or stop_failure after it; nothing else (another session's
// events, a session_start, a superseded hook's own event kind, a stop that
// precedes the prompt) says so.
func TestFirstTurnProgressReadsOnlyTheSessionsOwnPromptAndStop(t *testing.T) {
	type event struct{ session, kind string }
	cases := []struct {
		name   string
		events []event
		want   TurnProgress
	}{
		{"no events", nil, TurnProgress{}},
		{"a session start alone", []event{{"s", "session_start"}}, TurnProgress{}},
		{"a prompt alone began the turn", []event{{"s", "user_prompt_submitted"}}, TurnProgress{Began: true, BeganAt: 10}},
		{"copilot order: prompt then session start", []event{{"s", "user_prompt_submitted"}, {"s", "session_start"}}, TurnProgress{Began: true, BeganAt: 10}},
		{"a stop after the prompt ended it", []event{{"s", "session_start"}, {"s", "user_prompt_submitted"}, {"s", "stop"}}, TurnProgress{Began: true, BeganAt: 10, Ended: true}},
		{"a stop_failure after the prompt ended it", []event{{"s", "user_prompt_submitted"}, {"s", "stop_failure"}}, TurnProgress{Began: true, BeganAt: 10, Ended: true}},
		{"a stop before the prompt ended nothing", []event{{"s", "stop"}, {"s", "user_prompt_submitted"}}, TurnProgress{Began: true, BeganAt: 10}},
		{"another session's prompt and stop count for nothing", []event{{"other", "user_prompt_submitted"}, {"other", "stop"}}, TurnProgress{}},
		{"another session's stop does not end this turn", []event{{"s", "user_prompt_submitted"}, {"other", "stop"}}, TurnProgress{Began: true, BeganAt: 10}},
		{"a superseded stop does not end the turn", []event{{"s", "user_prompt_submitted"}, {"s", "stop_superseded"}}, TurnProgress{Began: true, BeganAt: 10}},
		{"a notification does not end the turn", []event{{"s", "user_prompt_submitted"}, {"s", "notification"}}, TurnProgress{Began: true, BeganAt: 10}},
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
			for _, id := range []string{"s", "other"} {
				if _, err := db.CreateSession(ctx, CreateSessionInput{
					ID: id, Name: id, CWD: "/work", Agent: "claude", CapturedPath: "/bin",
					Status: "idle", StatusSource: "hook", StatusAt: 1, CreatedAt: 1,
				}); err != nil {
					t.Fatal(err)
				}
			}
			for i, e := range tc.events {
				at := int64(10)
				if e.kind != "user_prompt_submitted" {
					at = int64(20 + i)
				}
				if err := db.RecordSessionEvent(ctx, e.session, e.kind, "", at); err != nil {
					t.Fatal(err)
				}
			}
			got, err := db.FirstTurnProgress(ctx, "s")
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("FirstTurnProgress = %+v, want %+v", got, tc.want)
			}
		})
	}
}
