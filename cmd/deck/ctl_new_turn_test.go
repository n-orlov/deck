package main

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
)

// R434: `new --wait` ends on an agent's idle only when the delivered prompt's
// turn has begun and ended; an idle row that SessionStart (Claude, Codex) or
// Copilot's sessionStart after its prompt left behind is not that turn's end.
func TestNewWaitAcceptsIdleOnlyAfterItsOwnTurnEnded(t *testing.T) {
	type event struct {
		kind string
		at   int64
	}
	cases := []struct {
		name     string
		agent    string
		status   string
		source   string
		statusAt int64
		events   []event
		ownTurn  bool
		want     string
		done     bool
		seenAt   int64 // turnSeenAt: a pass of this wait first saw the row running by a probe
		ranAt    int64 // turnRanAt: the latest such sample; 0 means seenAt
	}{
		{"claude: idle from SessionStart before the prompt", "claude", "idle", "hook", 5, []event{{"session_start", 5}}, true, "", false, 0, 0},
		{"idle with no event at all", "codex", "idle", "tmux", 5, nil, true, "", false, 0, 0},
		{"copilot: idle from sessionStart after the prompt", "copilot", "idle", "hook", 30, []event{{"user_prompt_submitted", 20}, {"session_start", 30}}, true, "", false, 0, 0},
		{"pi: prompt began, no stop yet", "pi", "idle", "hook", 30, []event{{"user_prompt_submitted", 20}}, true, "", false, 0, 0},
		{"a stop before the prompt is not this turn's", "claude", "idle", "hook", 30, []event{{"stop", 10}, {"user_prompt_submitted", 20}}, true, "", false, 0, 0},
		{"claude: prompt then stop ended the turn", "claude", "idle", "hook", 40, []event{{"session_start", 5}, {"user_prompt_submitted", 20}, {"stop", 40}}, true, "idle", true, 0, 0},
		{"copilot: prompt, session start, then agentStop", "copilot", "idle", "hook", 50, []event{{"user_prompt_submitted", 20}, {"session_start", 30}, {"stop", 50}}, true, "idle", true, 0, 0},
		// A probe's idle alone is not the end: the screen shown before the turn
		// began (a startup footer still in view after the prompt) reads idle too.
		{"prompted: a probe idle after the prompt with no running seen is not the turn's end", "codex", "idle", "probe", 45, []event{{"user_prompt_submitted", 20}}, true, "", false, 0, 0},
		{"claude prompted: the startup footer's probe idle is not the turn's end", "claude", "idle", "probe", 30, []event{{"session_start", 5}, {"user_prompt_submitted", 20}}, true, "", false, 0, 0},
		{"prompted: a probe.running before the prompt does not earn a later probe idle", "codex", "idle", "probe", 45, []event{{"probe.running", 10}, {"user_prompt_submitted", 20}}, true, "", false, 0, 0},
		{"prompted: a probe idle after a probe.running past the prompt ended it", "codex", "idle", "probe", 45, []event{{"user_prompt_submitted", 20}, {"probe.running", 30}}, true, "idle", true, 0, 0},
		{"prompted: the pass saw the probe running after the prompt, then the probe idle", "claude", "idle", "probe", 45, []event{{"user_prompt_submitted", 20}}, true, "idle", true, 30, 0},
		{"prompted: a running the pass saw before the prompt does not earn the probe idle", "claude", "idle", "probe", 45, []event{{"user_prompt_submitted", 20}}, true, "", false, 10, 0},
		// The prompt hook is the turn's boundary: a startup working sample before it
		// neither earns completion nor hides the turn's own working sample.
		{"prompted: a startup running sample first, the turn's own working sample later, then the probe idle", "claude", "idle", "probe", 45, []event{{"user_prompt_submitted", 20}}, true, "idle", true, 10, 30},
		{"prompted: only startup running samples before the prompt, then a probe idle", "claude", "idle", "probe", 45, []event{{"user_prompt_submitted", 20}}, true, "", false, 10, 15},
		{"prompted: a startup probe.running event and a stop before the prompt, then a probe idle", "codex", "idle", "probe", 45, []event{{"probe.running", 10}, {"stop", 15}, {"user_prompt_submitted", 20}}, true, "", false, 0, 0},
		{"prompted: a stop between the startup sample and the prompt does not end the turn", "claude", "idle", "hook", 40, []event{{"stop", 5}, {"user_prompt_submitted", 20}}, true, "", false, 10, 0},
		{"a probe idle from before the prompt is not the turn's end", "codex", "idle", "probe", 15, []event{{"user_prompt_submitted", 20}}, true, "", false, 0, 0},
		{"waiting ends the wait with no prompt event", "claude", "waiting", "hook", 30, nil, true, "waiting", true, 0, 0},
		{"stopped ends the wait with no prompt event", "claude", "stopped", "tmux", 30, nil, true, "stopped", true, 0, 0},
		{"error ends the wait with no prompt event", "claude", "error", "hook", 30, nil, true, "error", true, 0, 0},
		{"a shell has no turns", "shell", "running", "tmux", 30, nil, true, "idle", true, 0, 0},
		{"a wait that owns no turn keeps the row's idle", "claude", "idle", "hook", 5, nil, false, "idle", true, 0, 0},
		// Hooks missed: what the pane probe saw is the turn's evidence.
		{"codex, hooks missed: the pass saw the probe running, then the probe idle", "codex", "idle", "probe", 45, nil, true, "idle", true, 20, 0},
		{"claude, hooks missed: the pass saw the probe running, then the probe idle", "claude", "idle", "probe", 45, []event{{"session_start", 5}}, true, "idle", true, 20, 0},
		{"hooks missed: a probe idle with no running seen is not the turn's end", "codex", "idle", "probe", 45, nil, true, "", false, 0, 0},
		{"hooks missed: a probe idle from before the running the pass saw", "codex", "idle", "probe", 15, nil, true, "", false, 20, 0},
		{"a TUI's recorded probe.running, then the probe idle", "codex", "idle", "probe", 45, []event{{"probe.running", 20}}, true, "idle", true, 0, 0},
		{"prompt hook missed, the stop after the probe-seen running ended it", "claude", "idle", "hook", 40, []event{{"stop", 40}}, true, "idle", true, 20, 0},
		{"prompt hook missed, a stop with no sign before it still ended a turn", "copilot", "idle", "hook", 40, []event{{"stop", 40}}, true, "idle", true, 0, 0},
		{"a stop before the probe-seen running is not this turn's end", "claude", "idle", "hook", 10, []event{{"stop", 10}}, true, "", false, 30, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			home := t.TempDir()
			db, err := store.OpenPath(home, filepath.Join(home, "state.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			row, err := db.CreateSession(ctx, store.CreateSessionInput{
				ID: "s", Name: "s", CWD: "/work", Agent: tc.agent, CapturedPath: "/bin",
				Status: tc.status, StatusSource: tc.source, StatusAt: tc.statusAt, CreatedAt: 1,
			})
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range tc.events {
				if err := db.RecordSessionEvent(ctx, "s", e.kind, "", e.at); err != nil {
					t.Fatal(err)
				}
			}
			w := &ctlWaiter{ownTurn: tc.ownTurn, turnSeenAt: tc.seenAt, turnRanAt: max(tc.seenAt, tc.ranAt), watch: &service.SessionWatch{Service: service.Service{Store: db, Agents: newAgentRegistry()}}}
			got, done, err := w.turnOutcome(ctx, row)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want || done != tc.done {
				t.Errorf("turnOutcome = (%q, %v), want (%q, %v)", got, done, tc.want, tc.done)
			}
		})
	}
}

// R434: the waiter remembers a pass that found the row running by a probe, so
// a later pass that finds it idle by a probe ends the wait even though no hook
// event (the scoped pass records none) says the turn ran.
func TestNewWaitRemembersAProbeSeenTurnAcrossPasses(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := store.OpenPath(home, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	row, err := db.CreateSession(ctx, store.CreateSessionInput{
		ID: "s", Name: "s", CWD: "/work", Agent: "codex", CapturedPath: "/bin",
		Status: "idle", StatusSource: "probe", StatusAt: 10, CreatedAt: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	w := &ctlWaiter{ownTurn: true, watch: &service.SessionWatch{Service: service.Service{Store: db, Agents: newAgentRegistry()}}}
	passes := []struct {
		status, source string
		at             int64
		done           bool
	}{
		{"idle", "probe", 10, false},    // the composer before the turn shows
		{"running", "hook", 15, false},  // a hook running is not the probe's sign
		{"running", "probe", 20, false}, // the pane shows the agent working
		{"idle", "probe", 30, true},     // and then settled
	}
	for i, p := range passes {
		row.Status, row.StatusSource, row.StatusAt = p.status, p.source, p.at
		_, done, err := w.turnOutcome(ctx, row)
		if err != nil {
			t.Fatal(err)
		}
		if done != p.done {
			t.Fatalf("pass %d (%s by %s at %d): done = %v, want %v", i, p.status, p.source, p.at, done, p.done)
		}
	}
}

// R434: a startup working sample from before the delivered prompt neither ends
// the wait on a later probe idle nor hides the turn's own working sample: once
// the prompt hook exists, only a working sample after it, followed by the
// probe's idle, settles the turn, with no stop hook or transcript reply.
func TestNewWaitAttributesRunningToIdleToTheDeliveredPrompt(t *testing.T) {
	type pass struct {
		status, source string
		at             int64
		prompt         int64 // a user_prompt_submitted event (at this ms) recorded before this pass; 0 none
		done           bool
		verdict        string // this pass's own probe verdict (SessionWatch.Verdict); "" none
		verdictAt      int64  // the ms that probe sampled at (SessionWatch.VerdictAt)
	}
	cases := []struct {
		name   string
		agent  string
		passes []pass
	}{
		{"startup running, prompt, the turn's running, then idle", "claude", []pass{
			{"running", "probe", 10, 20, false, "", 0},
			{"idle", "probe", 15, 0, false, "", 0},
			{"idle", "hook", 22, 0, false, "", 0},
			{"running", "probe", 30, 0, false, "", 0},
			{"idle", "probe", 45, 0, true, "", 0},
		}},
		{"startup running, prompt, then only idle: the startup sample earns nothing", "codex", []pass{
			{"running", "probe", 10, 20, false, "", 0},
			{"idle", "probe", 25, 0, false, "", 0},
			{"idle", "probe", 45, 0, false, "", 0},
		}},
		{"running only after the prompt, then idle", "pi", []pass{
			{"idle", "hook", 22, 20, false, "", 0},
			{"running", "probe", 30, 0, false, "", 0},
			{"idle", "probe", 45, 0, true, "", 0},
		}},
		// A running verdict that repeats the row's status leaves its status_at at
		// the startup sample: the pass's own sample time dates the turn's sample.
		{"a repeated running verdict after the prompt, dated by its sample, then idle", "codex", []pass{
			{"running", "probe", 10, 0, false, "running", 10},
			{"running", "probe", 10, 20, false, "running", 30},
			{"idle", "probe", 45, 0, true, "idle", 45},
		}},
		{"repeated running verdicts only before the prompt, then idle", "codex", []pass{
			{"running", "probe", 10, 0, false, "running", 10},
			{"running", "probe", 10, 0, false, "running", 15},
			{"idle", "probe", 45, 20, false, "idle", 45},
		}},
		// The pane's own view counts whether or not it won the row: a fresh hook
		// idle keeps the row while the probe reads the turn working, then idle.
		{"a hook-idle row: the probe reads the turn working, then idle", "claude", []pass{
			{"idle", "hook", 22, 20, false, "idle", 25},
			{"idle", "hook", 22, 0, false, "running", 30},
			{"idle", "hook", 22, 0, false, "", 0},
			{"idle", "hook", 22, 0, true, "idle", 45},
		}},
		{"a hook-idle row: an idle sample before the turn's working sample is not its end", "claude", []pass{
			{"idle", "hook", 22, 20, false, "idle", 25},
			{"idle", "hook", 22, 0, false, "running", 30},
			{"idle", "hook", 22, 0, false, "", 0},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			home := t.TempDir()
			db, err := store.OpenPath(home, filepath.Join(home, "state.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			row, err := db.CreateSession(ctx, store.CreateSessionInput{
				ID: "s", Name: "s", CWD: "/work", Agent: tc.agent, CapturedPath: "/bin",
				Status: "idle", StatusSource: "probe", StatusAt: 1, CreatedAt: 1,
			})
			if err != nil {
				t.Fatal(err)
			}
			w := &ctlWaiter{ownTurn: true, watch: &service.SessionWatch{Service: service.Service{Store: db, Agents: newAgentRegistry()}}}
			for i, p := range tc.passes {
				if p.prompt > 0 {
					if err := db.RecordSessionEvent(ctx, "s", "user_prompt_submitted", "", p.prompt); err != nil {
						t.Fatal(err)
					}
				}
				row.Status, row.StatusSource, row.StatusAt = p.status, p.source, p.at
				w.watch.Verdict, w.watch.VerdictAt = p.verdict, p.verdictAt
				_, done, err := w.turnOutcome(ctx, row)
				if err != nil {
					t.Fatal(err)
				}
				if done != p.done {
					t.Fatalf("pass %d (%s by %s at %d, probe %q at %d): done = %v, want %v", i, p.status, p.source, p.at, p.verdict, p.verdictAt, done, p.done)
				}
			}
		})
	}
}
