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

// R434: a session whose turn's hooks were missed (its prompt hook never reached
// deck, or it did and its stop hook did not), and whose turn ran
// between two probe samples, has its first turn's end in its transcript and
// its pane: once the transcript holds the reply, the next pass that may sample
// probes the idle row at once, and the wait ends when that probe finds the
// pane idle. A reply with the pane still working is the turn's first message
// (the probe turns the row running); a settled pane with no reply is the
// screen from before the turn; a pane no probe rule knows is no verdict. The
// same holds for a session whose prompt hook did reach deck but whose stop hook
// and working sample were both missed.
func TestNewWaitTakesAWrittenReplyOnlyOnASettledPane(t *testing.T) {
	const conversation = "7b0d5f10-6a38-4d52-8d6e-0a1d1d5b3c09"
	corpus := filepath.Join("..", "..", "internal", "agent", "testdata", "probes", "claude")
	cases := []struct {
		name       string
		events     []string
		reply      bool
		screen     string // a corpus file, or literal text after "text:"
		wantDone   bool
		wantStatus string // the row's status after the passes
		source     string // the idle row's status source; "" is probe
	}{
		{"hookless, reply written, pane settled: the turn ended", nil, true, "idle-altscreen.txt", true, "idle", ""},
		{"hookless, SessionStart only, reply written, pane settled: the turn ended", []string{"session_start"}, true, "idle-scrolled.txt", true, "idle", ""},
		{"hookless, no reply yet, pane settled: the screen from before the turn", nil, false, "idle-altscreen.txt", false, "idle", ""},
		{"hookless, reply written, pane still working: the turn's first message", nil, true, "running-no-shell.txt", false, "running", ""},
		{"hookless, reply written, a pane no rule knows is no verdict", nil, true, "text:nothing a probe rule knows\n", false, "idle", ""},
		{"prompt hook reached deck, stop and running sample missed: reply written, pane settled", []string{"user_prompt_submitted"}, true, "idle-altscreen.txt", true, "idle", ""},
		{"prompt hook reached deck, a SessionStart after it: reply written, pane settled", []string{"user_prompt_submitted", "session_start"}, true, "idle-scrolled.txt", true, "idle", ""},
		{"prompt hook reached deck, no reply yet: the startup footer is not the end", []string{"user_prompt_submitted"}, false, "idle-altscreen.txt", false, "idle", ""},
		{"prompt hook reached deck, interim reply, pane still working: not the end", []string{"user_prompt_submitted"}, true, "running-no-shell.txt", false, "running", ""},
		{"prompt hook reached deck, reply written, a pane no rule knows is no verdict", []string{"user_prompt_submitted"}, true, "text:nothing a probe rule knows\n", false, "idle", ""},
		{"hookless, a fresh SessionStart idle holds the row while the pane still works", []string{"session_start"}, true, "running-no-shell.txt", false, "idle", "hook"},
		{"hookless, a fresh SessionStart idle row, reply written, pane settled", []string{"session_start"}, true, "idle-altscreen.txt", true, "idle", "hook"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			cwd := "/work/proj"
			root := filepath.Join(home, "claude-config")
			dir := filepath.Join(root, "projects", "-work-proj")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			body := `{"type":"user","message":{"role":"user","content":"sample"}}` + "\n"
			if tc.reply {
				body += `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"the reply"}]}}` + "\n"
			}
			if err := os.WriteFile(filepath.Join(dir, conversation+".jsonl"), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			screen := []byte(strings.TrimPrefix(tc.screen, "text:"))
			if !strings.HasPrefix(tc.screen, "text:") {
				var err error
				if screen, err = os.ReadFile(filepath.Join(corpus, tc.screen)); err != nil {
					t.Fatal(err)
				}
			}
			screenPath := filepath.Join(home, "screen.txt")
			if err := os.WriteFile(screenPath, screen, 0o600); err != nil { //nolint:gosec // G703: a fixture written under t.TempDir
				t.Fatal(err)
			}

			ctx := context.Background()
			clock, err := config.NewClock("2025-01-02T03:04:05Z", "")
			if err != nil {
				t.Fatal(err)
			}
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
			// The row turned idle just now, so the sparse idle cadence does not
			// make it probe-eligible: only the wait's own idle probe samples it.
			now := clock.Now().UnixMilli()
			source := tc.source
			if source == "" {
				source = "probe"
			}
			row, err := db.CreateSession(ctx, store.CreateSessionInput{
				ID: "00000000-0000-4000-8000-000000000701", Name: "fast", CWD: cwd, Agent: "claude", CapturedPath: "/bin",
				Status: "idle", StatusSource: source, StatusAt: now, CreatedAt: now, ConversationID: conversation,
			})
			if err != nil {
				t.Fatal(err)
			}
			for i, kind := range tc.events {
				if err := db.RecordSessionEvent(ctx, row.ID, kind, "", now-int64(10-i)); err != nil {
					t.Fatal(err)
				}
			}
			script := replyTurnFakeTMux(t, home, row.Slug, screenPath)
			watch := &service.SessionWatch{
				Service: service.Service{
					Store: db, TMux: tmux.Client{Binary: script, Socket: "reply-turn"}, Audit: logger, Clock: clock,
					Agents: newAgentRegistry(), ConfigEnv: map[string]string{"CLAUDE_CONFIG_DIR": root},
				},
				SessionID: row.ID, StaleAfter: 45 * time.Second, CaptureMinInterval: time.Millisecond,
			}
			w := &ctlWaiter{ownTurn: true, watch: watch}
			done := false
			for pass := 0; pass < 3 && !done; pass++ {
				time.Sleep(2 * time.Millisecond) // past the capture spacing
				if row, err = w.pass(ctx, row.ID); err != nil {
					t.Fatal(err)
				}
				var outcome string
				if outcome, done, err = w.turnOutcome(ctx, row); err != nil {
					t.Fatal(err)
				}
				if done && outcome != "idle" {
					t.Fatalf("pass %d: outcome %q, want idle", pass, outcome)
				}
			}
			if done != tc.wantDone || row.Status != tc.wantStatus {
				t.Errorf("after the passes: done %v, status %q; want done %v, status %q", done, row.Status, tc.wantDone, tc.wantStatus)
			}
		})
	}
}

// replyTurnFakeTMux is a tmux that lists one live deck session for slug, pane
// %1, answers a capture with the file screen and every other call with
// nothing.
func replyTurnFakeTMux(t *testing.T, dir, slug, screen string) string {
	t.Helper()
	script := filepath.Join(dir, "fake-tmux")
	body := strings.NewReplacer("@S@", slug, "@SCREEN@", screen).Replace(`#!/bin/sh
for arg in "$@"; do
	case "$arg" in
	list-panes)
		printf '%s\n' 'deck_@S@|%1|4242|0|||80|24|0'
		exit 0
		;;
	capture-pane)
		cat '@SCREEN@'
		exit 0
		;;
	esac
done
exit 0
`)
	if err := testexec.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	return script
}
