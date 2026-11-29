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
	}{
		{"claude: idle from SessionStart before the prompt", "claude", "idle", "hook", 5, []event{{"session_start", 5}}, true, "", false},
		{"idle with no event at all", "codex", "idle", "tmux", 5, nil, true, "", false},
		{"copilot: idle from sessionStart after the prompt", "copilot", "idle", "hook", 30, []event{{"user_prompt_submitted", 20}, {"session_start", 30}}, true, "", false},
		{"pi: prompt began, no stop yet", "pi", "idle", "hook", 30, []event{{"user_prompt_submitted", 20}}, true, "", false},
		{"a stop before the prompt is not this turn's", "claude", "idle", "hook", 30, []event{{"stop", 10}, {"user_prompt_submitted", 20}}, true, "", false},
		{"claude: prompt then stop ended the turn", "claude", "idle", "hook", 40, []event{{"session_start", 5}, {"user_prompt_submitted", 20}, {"stop", 40}}, true, "idle", true},
		{"copilot: prompt, session start, then agentStop", "copilot", "idle", "hook", 50, []event{{"user_prompt_submitted", 20}, {"session_start", 30}, {"stop", 50}}, true, "idle", true},
		{"a probe that saw the pane settle after the prompt", "codex", "idle", "probe", 45, []event{{"user_prompt_submitted", 20}}, true, "idle", true},
		{"a probe idle from before the prompt is not the turn's end", "codex", "idle", "probe", 15, []event{{"user_prompt_submitted", 20}}, true, "", false},
		{"waiting ends the wait with no prompt event", "claude", "waiting", "hook", 30, nil, true, "waiting", true},
		{"stopped ends the wait with no prompt event", "claude", "stopped", "tmux", 30, nil, true, "stopped", true},
		{"error ends the wait with no prompt event", "claude", "error", "hook", 30, nil, true, "error", true},
		{"a shell has no turns", "shell", "running", "tmux", 30, nil, true, "idle", true},
		{"a wait that owns no turn keeps the row's idle", "claude", "idle", "hook", 5, nil, false, "idle", true},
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
			w := &ctlWaiter{ownTurn: tc.ownTurn, watch: &service.SessionWatch{Service: service.Service{Store: db}}}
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
