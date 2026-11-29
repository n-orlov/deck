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
	// at 0 dates an event by the fixture's default: the prompt at 10, every
	// other event at 20 plus its index.
	type event struct {
		session, kind string
		at            int64
	}
	cases := []struct {
		name   string
		events []event
		want   TurnProgress
	}{
		{"no events", nil, TurnProgress{}},
		{"a session start alone", []event{{"s", "session_start", 0}}, TurnProgress{}},
		{"a prompt alone began the turn", []event{{"s", "user_prompt_submitted", 0}}, TurnProgress{Began: true, BeganAt: 10, Prompted: true}},
		{"copilot order: prompt then session start", []event{{"s", "user_prompt_submitted", 0}, {"s", "session_start", 0}}, TurnProgress{Began: true, BeganAt: 10, Prompted: true}},
		{"a stop after the prompt ended it", []event{{"s", "session_start", 0}, {"s", "user_prompt_submitted", 0}, {"s", "stop", 0}}, TurnProgress{Began: true, BeganAt: 10, Ended: true, Prompted: true}},
		{"a stop_failure after the prompt ended it", []event{{"s", "user_prompt_submitted", 0}, {"s", "stop_failure", 0}}, TurnProgress{Began: true, BeganAt: 10, Ended: true, Prompted: true}},
		{"a stop before the prompt ended nothing", []event{{"s", "stop", 5}, {"s", "user_prompt_submitted", 0}}, TurnProgress{Began: true, BeganAt: 10, Prompted: true}},
		// A stop is dated when its hook arrived, so one dated before the prompt
		// belongs to an earlier moment however late it committed.
		{"a stop dated before the prompt but committed after it ended nothing", []event{{"s", "user_prompt_submitted", 0}, {"s", "stop", 5}}, TurnProgress{Began: true, BeganAt: 10, Prompted: true}},
		{"a stop_failure dated before the prompt but committed after it ended nothing", []event{{"s", "user_prompt_submitted", 0}, {"s", "stop_failure", 5}}, TurnProgress{Began: true, BeganAt: 10, Prompted: true}},
		{"a stop dated before the prompt does not hide a later genuine stop", []event{{"s", "user_prompt_submitted", 0}, {"s", "stop", 5}, {"s", "stop", 30}}, TurnProgress{Began: true, BeganAt: 10, Ended: true, Prompted: true}},
		{"a stop dated in the prompt's own millisecond and committed after it ended it", []event{{"s", "user_prompt_submitted", 0}, {"s", "stop", 10}}, TurnProgress{Began: true, BeganAt: 10, Ended: true, Prompted: true}},
		{"a stop dated just after the prompt ended it", []event{{"s", "user_prompt_submitted", 0}, {"s", "stop", 11}}, TurnProgress{Began: true, BeganAt: 10, Ended: true, Prompted: true}},
		{"a stop dated before a recorded probe.running but committed after it ended nothing", []event{{"s", "probe.running", 30}, {"s", "stop", 25}}, TurnProgress{Began: true, BeganAt: 30, RanAt: 30}},
		{"another session's late stop dated before the prompt changes nothing", []event{{"s", "user_prompt_submitted", 0}, {"other", "stop", 5}}, TurnProgress{Began: true, BeganAt: 10, Prompted: true}},
		{"another session's prompt and stop count for nothing", []event{{"other", "user_prompt_submitted", 0}, {"other", "stop", 0}}, TurnProgress{}},
		{"another session's stop does not end this turn", []event{{"s", "user_prompt_submitted", 0}, {"other", "stop", 0}}, TurnProgress{Began: true, BeganAt: 10, Prompted: true}},
		{"a superseded stop does not end the turn", []event{{"s", "user_prompt_submitted", 0}, {"s", "stop_superseded", 0}}, TurnProgress{Began: true, BeganAt: 10, Prompted: true}},
		{"a notification does not end the turn", []event{{"s", "user_prompt_submitted", 0}, {"s", "notification", 0}}, TurnProgress{Began: true, BeganAt: 10, Prompted: true}},
		{"a recorded probe.running began the turn", []event{{"s", "session_start", 0}, {"s", "probe.running", 0}}, TurnProgress{Began: true, BeganAt: 21, RanAt: 21}},
		{"a stop after a recorded probe.running ended it", []event{{"s", "probe.running", 0}, {"s", "stop", 0}}, TurnProgress{Began: true, BeganAt: 20, Ended: true, RanAt: 20}},
		{"a probe.idle is not a stop", []event{{"s", "probe.running", 0}, {"s", "probe.idle", 0}}, TurnProgress{Began: true, BeganAt: 20, RanAt: 20}},
		{"a stop with no sign before it began and ended a turn", []event{{"s", "session_start", 0}, {"s", "stop", 0}}, TurnProgress{Began: true, BeganAt: 21, Ended: true}},
		{"another session's probe.running counts for nothing", []event{{"other", "probe.running", 0}}, TurnProgress{}},
		{"a probe.running before the prompt is not the turn at work and does not begin it", []event{{"s", "probe.running", 5}, {"s", "user_prompt_submitted", 0}}, TurnProgress{Began: true, BeganAt: 10, Prompted: true}},
		// A probe is dated by the moment its capture was issued (SPEC §7): one
		// recorded after the prompt from a capture begun before it, or in the
		// prompt's own millisecond, is a start-up sample.
		{"a probe.running recorded after the prompt but sampled before it is not the turn at work", []event{{"s", "user_prompt_submitted", 0}, {"s", "probe.running", 5}}, TurnProgress{Began: true, BeganAt: 10, Prompted: true}},
		{"a probe.running sampled in the prompt's millisecond is not the turn at work", []event{{"s", "user_prompt_submitted", 0}, {"s", "probe.running", 10}}, TurnProgress{Began: true, BeganAt: 10, Prompted: true}},
		{"a probe.running sampled after the prompt but recorded before it is the turn at work", []event{{"s", "probe.running", 11}, {"s", "user_prompt_submitted", 0}}, TurnProgress{Began: true, BeganAt: 10, Prompted: true, RanAt: 11}},
		{"a probe.running after the prompt is the turn at work", []event{{"s", "user_prompt_submitted", 0}, {"s", "probe.running", 0}}, TurnProgress{Began: true, BeganAt: 10, Prompted: true, RanAt: 21}},
		{"another session's prompt does not make this one prompted", []event{{"other", "user_prompt_submitted", 0}, {"s", "probe.running", 0}}, TurnProgress{Began: true, BeganAt: 21, RanAt: 21}},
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
				if e.at != 0 {
					at = e.at
				}
				if err := db.RecordSessionEvent(ctx, e.session, e.kind, "", at); err != nil {
					t.Fatal(err)
				}
			}
			got, err := db.FirstTurnProgress(ctx, "s", 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("FirstTurnProgress = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// R434: a caller whose own probe records no event passes the moment it saw the
// row running; that is the turn's start unless an event shows an earlier one,
// and only a stop at or after it ends the turn.
func TestFirstTurnProgressTakesTheCallersProbeSeenStart(t *testing.T) {
	type event struct {
		kind string
		at   int64
	}
	cases := []struct {
		name   string
		events []event
		seen   int64
		// seenLast is the caller's latest seen-running millisecond; 0 is seen.
		seenLast int64
		want     TurnProgress
	}{
		{"seen running, nothing recorded", nil, 30, 0, TurnProgress{Began: true, BeganAt: 30, RanAt: 30}},
		{"seen running, then a stop", []event{{"stop", 40}}, 30, 0, TurnProgress{Began: true, BeganAt: 30, Ended: true, RanAt: 30}},
		{"a stop before the seen running ended nothing", []event{{"stop", 10}}, 30, 0, TurnProgress{Began: true, BeganAt: 30, RanAt: 30}},
		{"an earlier prompt event is the start", []event{{"user_prompt_submitted", 20}, {"stop", 40}}, 30, 0, TurnProgress{Began: true, BeganAt: 20, Ended: true, Prompted: true, RanAt: 30}},
		{"a later prompt event is the boundary: the seen start before it is a startup sample", []event{{"user_prompt_submitted", 35}}, 30, 0, TurnProgress{Began: true, BeganAt: 35, Prompted: true}},
		{"a stop between the startup sample and the prompt ends nothing", []event{{"stop", 32}, {"user_prompt_submitted", 35}}, 30, 0, TurnProgress{Began: true, BeganAt: 35, Prompted: true}},
		{"a startup probe.running event and a stop before the prompt end nothing", []event{{"probe.running", 10}, {"stop", 15}, {"user_prompt_submitted", 20}}, 0, 0, TurnProgress{Began: true, BeganAt: 20, Prompted: true}},
		{"the stop after the prompt ends the turn whatever came before", []event{{"probe.running", 10}, {"user_prompt_submitted", 20}, {"stop", 40}}, 0, 0, TurnProgress{Began: true, BeganAt: 20, Ended: true, Prompted: true}},
		{"a startup first sample and a working latest sample after the prompt: the latest is the turn's", []event{{"user_prompt_submitted", 35}}, 30, 50, TurnProgress{Began: true, BeganAt: 35, Prompted: true, RanAt: 50}},
		{"first and latest both before the prompt: no working sample of the turn", []event{{"user_prompt_submitted", 35}}, 30, 32, TurnProgress{Began: true, BeganAt: 35, Prompted: true}},
		{"a seen sample in the prompt's own millisecond is a startup sample", []event{{"user_prompt_submitted", 35}}, 35, 0, TurnProgress{Began: true, BeganAt: 35, Prompted: true}},
		{"a startup first sample and a latest in the prompt's millisecond: no working sample of the turn", []event{{"user_prompt_submitted", 35}}, 30, 35, TurnProgress{Began: true, BeganAt: 35, Prompted: true}},
		{"a seen sample a millisecond after the prompt is the turn's", []event{{"user_prompt_submitted", 35}}, 30, 36, TurnProgress{Began: true, BeganAt: 35, Prompted: true, RanAt: 36}},
		{"a recorded probe.running after the prompt is earlier than the latest seen", []event{{"user_prompt_submitted", 35}, {"probe.running", 40}}, 30, 50, TurnProgress{Began: true, BeganAt: 35, Prompted: true, RanAt: 40}},
		{"a session start does not move the seen start", []event{{"session_start", 5}}, 30, 0, TurnProgress{Began: true, BeganAt: 30, RanAt: 30}},
		// Moment order: a stop dated after the prompt ends the turn even when its
		// hook committed before the prompt's.
		{"a stop dated after the prompt inserted before it ends the turn", []event{{"stop", 40}, {"user_prompt_submitted", 35}}, 0, 0, TurnProgress{Began: true, BeganAt: 35, Ended: true, Prompted: true}},
		{"a stop in the prompt's millisecond inserted before it ends nothing", []event{{"stop", 35}, {"user_prompt_submitted", 35}}, 0, 0, TurnProgress{Began: true, BeganAt: 35, Prompted: true}},
		{"a stop dated after a probe.running start inserted before it ends the turn", []event{{"stop", 40}, {"probe.running", 30}}, 0, 0, TurnProgress{Began: true, BeganAt: 30, Ended: true, RanAt: 30}},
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
				ID: "s", Name: "s", CWD: "/work", Agent: "codex", CapturedPath: "/bin",
				Status: "idle", StatusSource: "probe", StatusAt: 1, CreatedAt: 1,
			}); err != nil {
				t.Fatal(err)
			}
			for _, e := range tc.events {
				if err := db.RecordSessionEvent(ctx, "s", e.kind, "", e.at); err != nil {
					t.Fatal(err)
				}
			}
			got, err := db.FirstTurnProgress(ctx, "s", tc.seen, tc.seenLast)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("FirstTurnProgress = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// R434, SPEC §3.4: the turn's outcome is read from evidence after the session's
// prompt event in moment order (dated after it, or in its millisecond and
// inserted after it), the newest by its moment deciding; a stop, failure or
// question dated before the prompt gives none however late it committed, one
// dated after it is the turn's however early it committed, and a notification
// that asks nothing is no question.
func TestFirstTurnVerdictReadsOnlyEvidenceOfTheTurn(t *testing.T) {
	type ev struct {
		kind, reason string
		at           int64
	}
	cases := []struct {
		name   string
		events []ev
		want   string
		wantAt int64
	}{
		{"no prompt event gives no verdict", []ev{{"stop_failure", "", 1000}}, "", 0},
		{"a stop failure dated before the prompt committed after it gives none", []ev{{"user_prompt_submitted", "", 3000}, {"stop_failure", "", 1700}}, "", 0},
		{"a question dated before the prompt committed after it gives none", []ev{{"user_prompt_submitted", "", 3000}, {"notification", "permission_prompt", 2000}}, "", 0},
		{"an idle_prompt notification after the prompt asks nothing", []ev{{"user_prompt_submitted", "", 3000}, {"notification", "idle_prompt", 4000}}, "", 0},
		{"a stop failure in the prompt's millisecond after it is the turn's", []ev{{"user_prompt_submitted", "", 3000}, {"stop_failure", "", 3000}}, "error", 3000},
		{"a stop failure inserted before the prompt gives none", []ev{{"stop_failure", "", 3000}, {"user_prompt_submitted", "", 3000}}, "", 0},
		{"a stop after the prompt is idle", []ev{{"user_prompt_submitted", "", 3000}, {"stop", "", 4000}}, "idle", 4000},
		{"a permission request after the prompt is waiting", []ev{{"user_prompt_submitted", "", 3000}, {"permission_request", "Bash", 3100}}, "waiting", 3100},
		{"a probe's question after the prompt is waiting", []ev{{"user_prompt_submitted", "", 3000}, {"probe.waiting", "", 3100}}, "waiting", 3100},
		{"the newest evidence decides", []ev{{"user_prompt_submitted", "", 3000}, {"notification", "elicitation_dialog", 3500}, {"stop", "", 4000}}, "idle", 4000},
		{"a stop dated after the prompt committed before it is the turn's", []ev{{"stop", "", 4000}, {"user_prompt_submitted", "", 3000}}, "idle", 4000},
		{"a question committed after the stop but dated before it does not replace it", []ev{{"user_prompt_submitted", "", 3000}, {"stop", "", 4000}, {"probe.waiting", "", 3500}}, "idle", 4000},
		{"a pre-prompt stop committed after the turn's stop failure leaves it error", []ev{{"user_prompt_submitted", "", 3000}, {"stop_failure", "", 3600}, {"stop", "", 2000}}, "error", 3600},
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
				Status: "idle", StatusSource: "hook", StatusAt: 1, CreatedAt: 1,
			}); err != nil {
				t.Fatal(err)
			}
			for _, e := range tc.events {
				if err := db.RecordSessionEvent(ctx, "s", e.kind, e.reason, e.at); err != nil {
					t.Fatal(err)
				}
			}
			got, err := db.FirstTurnVerdict(ctx, "s")
			if err != nil || got.Outcome != tc.want || got.At != tc.wantAt {
				t.Fatalf("FirstTurnVerdict = %+v, %v; want %q at %d", got, err, tc.want, tc.wantAt)
			}
		})
	}
}
