package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/audit"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/testexec"
	"github.com/n-orlov/deck/internal/tmux"
)

// The codex panes the scoped pass's probe reads: the working indicator
// (running) and a reply above the composer (idle).
const (
	codexWorkingPane = "• Working (5s • esc to interrupt)\n› Ask Codex to do anything\n"
	codexIdlePane    = "• Here is the answer.\n\n› Ask Codex to do anything\n"
)

// R434, SPEC §3.4: driven through the real scoped pass, a repeated `running`
// verdict leaves the row's status_at at the startup sample, so the waiter dates
// a working sample by the moment the pass's probe took it. Once the prompt hook
// exists, a working sample of the turn after it followed by the probe's idle
// ends the wait with no stop hook and no transcript reply; startup working
// samples before it, however many, earn nothing.
func TestNewWaitDatesRepeatedWorkingSamplesByTheirPass(t *testing.T) {
	type pass struct {
		at     int64  // ms past the clock's base at which this pass samples
		pane   string // what the pane shows
		prompt int64  // a user_prompt_submitted event (ms past base) recorded before this pass; 0 none
		hook   bool   // the prompt hook also applied `running` to the row
		done   bool
	}
	cases := []struct {
		name   string
		passes []pass
	}{
		{"startup running, prompt, the turn's repeated running, then idle", []pass{
			{2000, codexWorkingPane, 0, false, false},
			{4000, codexWorkingPane, 3000, false, false},
			{5000, codexIdlePane, 0, false, true},
		}},
		{"startup running, prompt, then only idle: the startup sample earns nothing", []pass{
			{2000, codexWorkingPane, 0, false, false},
			{4000, codexIdlePane, 3000, false, false},
			{5000, codexIdlePane, 0, false, false},
		}},
		{"several startup running samples, prompt, several turn running samples, then idle", []pass{
			{1000, codexWorkingPane, 0, false, false},
			{2000, codexWorkingPane, 0, false, false},
			{3000, codexWorkingPane, 2500, false, false},
			{4000, codexWorkingPane, 0, false, false},
			{5000, codexIdlePane, 0, false, true},
		}},
		{"only repeated startup running samples before the prompt, then idle", []pass{
			{1000, codexWorkingPane, 0, false, false},
			{2000, codexWorkingPane, 0, false, false},
			{5000, codexIdlePane, 3000, false, false},
			{6000, codexIdlePane, 0, false, false},
		}},
		{"the prompt hook applied running over the startup sample, the turn's running, then idle", []pass{
			{2000, codexWorkingPane, 0, false, false},
			{4000, codexWorkingPane, 3000, true, false},
			{5000, codexIdlePane, 0, false, true},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			home := t.TempDir()
			clock, err := config.NewClock("2025-01-02T03:04:05Z", "1ms")
			if err != nil {
				t.Fatal(err)
			}
			base := clock.Now().UnixMilli()
			paths := config.Paths{Home: home, LogDir: filepath.Join(home, "log"), StateDB: filepath.Join(home, "state.db")}
			db, err := store.Open(paths)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			logger, err := audit.New(paths, clock)
			if err != nil {
				t.Fatal(err)
			}
			row, err := db.CreateSession(ctx, store.CreateSessionInput{
				ID: "00000000-0000-4000-8000-000000000434", Name: "turn", CWD: home, Agent: "codex", CapturedPath: "/bin",
				Status: "starting", StatusSource: "tmux", StatusAt: base, CreatedAt: base,
			})
			if err != nil {
				t.Fatal(err)
			}
			screen := filepath.Join(home, "screen")
			script := filepath.Join(home, "fake-tmux")
			body := strings.NewReplacer("@S@", row.Slug, "@SCREEN@", screen).Replace(`#!/bin/sh
for arg in "$@"; do
	case "$arg" in
	list-panes) printf '%s\n' 'deck_@S@|%1|4242|0|||80|24|0'; exit 0 ;;
	capture-pane) cat '@SCREEN@'; exit 0 ;;
	esac
done
exit 0
`)
			if err := testexec.WriteFile(script, []byte(body), 0o700); err != nil {
				t.Fatal(err)
			}
			w := &ctlWaiter{ownTurn: true, watch: &service.SessionWatch{
				Service:   service.Service{Store: db, TMux: tmux.Client{Binary: script, Socket: "turn"}, Audit: logger, Clock: clock, Agents: newAgentRegistry()},
				SessionID: row.ID, StaleAfter: 500 * time.Millisecond,
			}}
			for i, p := range tc.passes {
				if p.prompt > 0 {
					recordPrompt(ctx, t, db, row.ID, base+p.prompt, p.hook)
				}
				for clock.Now().UnixMilli() < base+p.at {
					clock.Advance()
				}
				if err := os.WriteFile(screen, []byte(p.pane), 0o600); err != nil {
					t.Fatal(err)
				}
				got, err := w.pass(ctx, row.ID)
				if err != nil {
					t.Fatal(err)
				}
				outcome, done, err := w.turnOutcome(ctx, got)
				if err != nil {
					t.Fatal(err)
				}
				if done != p.done || (done && outcome != "idle") {
					t.Fatalf("pass %d at %d (row %s by %s, status_at %d): (%q, %v), want done=%v idle",
						i, p.at, got.Status, got.StatusSource, got.StatusAt-base, outcome, done, p.done)
				}
			}
		})
	}
}

// recordPrompt records the session's user_prompt_submitted event at at; with
// hook it arrives as the prompt hook's own verdict, applying `running` to the
// row in the same write.
func recordPrompt(ctx context.Context, t *testing.T, db *store.Store, id string, at int64, hook bool) {
	t.Helper()
	var err error
	if hook {
		err = db.UpdateSessionStatus(ctx, store.StatusUpdateInput{
			SessionID: id, Status: "running", Reason: "prompt submitted", Source: "hook", At: at, EventKind: "user_prompt_submitted",
		})
	} else {
		err = db.RecordSessionEvent(ctx, id, "user_prompt_submitted", "", at)
	}
	if err != nil {
		t.Fatal(err)
	}
}
