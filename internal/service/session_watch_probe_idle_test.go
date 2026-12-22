package service

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/audit"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/testexec"
	"github.com/n-orlov/deck/internal/tmux"
)

// R434: `new --wait`, once it has found its turn's reply written, has its
// scoped pass probe the idle row on any pass that may sample rather than at
// the sparse idle cadence (R314). Without ProbeIdle an idle row that turned
// idle just now is not sampled; with it the pass captures the pane and
// reports the probe's own verdict (Verdict), even when a fresh hook verdict
// keeps the row idle; a pass inside the capture spacing takes no sample even
// then.
func TestSessionWatchProbeIdleSamplesAnIdleRowAtOnce(t *testing.T) {
	const working = "• Working (5s • esc to interrupt)\n› Ask Codex to do anything\n"
	cases := []struct {
		name         string
		probeIdle    bool
		source       string
		wantCaptures int
		wantStatus   string
		wantVerdict  string
	}{
		{"the sparse cadence leaves a fresh idle row alone", false, "probe", 0, "idle", ""},
		{"ProbeIdle samples it and writes the pane's verdict", true, "probe", 1, "running", "running"},
		{"a fresh hook idle keeps the row, the verdict is still the pane's", true, "hook", 1, "idle", "running"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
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
			ctx := context.Background()
			now := clock.Now().UnixMilli()
			row, err := db.CreateSession(ctx, store.CreateSessionInput{
				ID: "00000000-0000-4000-8000-000000000601", Name: "probed", CWD: home, Agent: "codex", CapturedPath: "/bin",
				Status: "idle", StatusSource: tc.source, StatusAt: now, CreatedAt: now,
			})
			if err != nil {
				t.Fatal(err)
			}
			log := filepath.Join(home, "tmux-calls.log")
			script := filepath.Join(home, "fake-tmux")
			body := strings.NewReplacer("@LOG@", log, "@S@", row.Slug, "@SCREEN@", working).Replace(`#!/bin/sh
printf '%s\n' "$*" >> '@LOG@'
for arg in "$@"; do
	case "$arg" in
	list-panes) printf '%s\n' 'deck_@S@|%1|4242|0|||80|24|0'; exit 0 ;;
	capture-pane) printf '%s' '@SCREEN@'; exit 0 ;;
	esac
done
exit 0
`)
			if err := testexec.WriteFile(script, []byte(body), 0o700); err != nil {
				t.Fatal(err)
			}
			registry := agent.NewRegistry()
			registry.Register(agent.NewCodex())
			at := time.Date(2025, 1, 2, 3, 0, 0, 0, time.UTC)
			watch := &SessionWatch{
				Service:   Service{Store: db, TMux: tmux.Client{Binary: script, Socket: "probe-idle"}, Audit: logger, Clock: clock, Agents: registry},
				SessionID: row.ID, StaleAfter: 45 * time.Second, CaptureMinInterval: 5 * time.Second, ProbeIdle: tc.probeIdle,
				Now: func() time.Time { return at },
			}
			got, err := watch.Pass(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != tc.wantStatus || watch.Verdict != tc.wantVerdict {
				t.Errorf("after the pass: status %q, Verdict %q; want %q, %q", got.Status, watch.Verdict, tc.wantStatus, tc.wantVerdict)
			}
			// The verdict is dated by the moment the probe sampled, on the
			// service clock, whether or not it changed the row's status_at.
			if wantAt := map[bool]int64{true: now, false: 0}[tc.wantVerdict != ""]; watch.VerdictAt != wantAt {
				t.Errorf("VerdictAt = %d, want %d", watch.VerdictAt, wantAt)
			}
			// A second pass inside the capture spacing samples nothing.
			if _, err := watch.Pass(ctx); err != nil {
				t.Fatal(err)
			}
			if watch.Verdict != "" || watch.VerdictAt != 0 {
				t.Errorf("a pass inside the capture spacing reports the verdict %q at %d", watch.Verdict, watch.VerdictAt)
			}
			captures := 0
			for _, line := range readLines(t, log) {
				if strings.Contains(line, "capture-pane") {
					captures++
				}
			}
			if captures != tc.wantCaptures {
				t.Errorf("captures = %d, want %d", captures, tc.wantCaptures)
			}
			if n := countEvents(t, db, row.ID); n != 0 {
				t.Errorf("the scoped pass recorded %d events, want none", n)
			}
		})
	}
}
