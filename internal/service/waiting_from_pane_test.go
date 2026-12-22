package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/audit"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/hookrecv"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/testexec"
	"github.com/n-orlov/deck/internal/tmux"
)

// paneRig is one live session over a fake tmux whose pane reads as the file
// screen, with the frozen clock at now.
type paneRig struct {
	t           *testing.T
	svc         Service
	db          *store.Store
	row         store.Session
	screen, log string
	now         int64
}

// newPaneRig seeds a row of kind whose verdict is one second old, so no probe
// is due for it at the default stale_after.
func newPaneRig(t *testing.T, kind, status, source string) *paneRig {
	t.Helper()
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
	r := &paneRig{t: t, db: db, screen: filepath.Join(home, "screen"), log: filepath.Join(home, "tmux.log"), now: clock.Now().UnixMilli()}
	r.row, err = db.CreateSession(context.Background(), store.CreateSessionInput{
		ID: "00000000-0000-4000-8000-000000000498", Name: "watched", CWD: t.TempDir(), Agent: kind, CapturedPath: "/bin",
		Status: status, StatusSource: source, StatusAt: r.now - 1000, CreatedAt: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if source == "hook" {
		if _, err := db.DB().Exec(`UPDATE sessions SET hook_at = status_at, status_reason = 'before'`); err != nil {
			t.Fatal(err)
		}
	}
	script := filepath.Join(home, "fake-tmux")
	body := strings.NewReplacer("@LOG@", r.log, "@SCREEN@", r.screen, "@SLUG@", r.row.Slug).Replace(`#!/bin/sh
printf '%s\n' "$*" >> '@LOG@'
for arg in "$@"; do
	case "$arg" in
	list-panes) printf '%s\n' 'deck_@SLUG@|%1|4242|0|||80|24|0'; exit 0 ;;
	capture-pane) cat '@SCREEN@'; exit 0 ;;
	esac
done
exit 0
`)
	if err := testexec.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	registry := agent.NewRegistry()
	registry.Register(agent.NewAgy())
	registry.Register(agent.NewClaude())
	r.svc = Service{Store: db, TMux: tmux.Client{Binary: script, Socket: "pane"}, Audit: logger, Clock: clock, Agents: registry}
	return r
}

// shows puts one of the agent package's probe captures in the pane.
func (r *paneRig) shows(capture string) *paneRig {
	r.t.Helper()
	pane, err := os.ReadFile(filepath.Join("..", "agent", "testdata", "probes", capture))
	if err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(r.screen, pane, 0o600); err != nil { //nolint:gosec // G703: a fixed name under the test's own temporary directory
		r.t.Fatal(err)
	}
	return r
}

func (r *paneRig) pass() store.Session {
	r.t.Helper()
	if err := r.svc.ReconcileWithProbes(context.Background(), config.DefaultStaleAfter); err != nil {
		r.t.Fatal(err)
	}
	return r.stored()
}

func (r *paneRig) stored() store.Session {
	r.t.Helper()
	row, err := r.db.GetSession(context.Background(), r.row.ID)
	if err != nil {
		r.t.Fatal(err)
	}
	return row
}

func (r *paneRig) captures() int {
	r.t.Helper()
	if _, err := os.Stat(r.log); err != nil {
		return 0
	}
	n := 0
	for _, line := range readLines(r.t, r.log) {
		if strings.Contains(line, "capture-pane") {
			n++
		}
	}
	return n
}

func (r *paneRig) assertUntouched(got store.Session) {
	r.t.Helper()
	if got.Status != r.row.Status || got.StatusSource != r.row.StatusSource || got.StatusAt != r.row.StatusAt {
		r.t.Fatalf("row = %q/%q at %d, want %q/%q at %d", got.Status, got.StatusSource, got.StatusAt, r.row.Status, r.row.StatusSource, r.row.StatusAt)
	}
	if got.ProbeMissStreak != 0 || got.LastProbeAt != 0 || countEvents(r.t, r.db, r.row.ID) != 0 {
		r.t.Fatalf("an early sample left a trace: miss streak %d, last probe %d, %d events", got.ProbeMissStreak, got.LastProbeAt, countEvents(r.t, r.db, r.row.ID))
	}
}

// R498: one pass turns an agy row showing a dialog waiting, whatever put it
// in starting or running and however fresh that verdict is.
func TestAgyWaitingIsAppliedInOnePassOverAFreshVerdict(t *testing.T) {
	for _, tc := range []struct{ status, source, capture string }{
		{"running", "hook", "agy/waiting-permission.txt"},
		{"running", "hook", "agy/waiting-question.txt"},
		{"running", "probe", "agy/waiting-permission.txt"},
		{"running", "tmux", "agy/waiting-permission.txt"},
		{"starting", "tmux", "agy/waiting-trust.txt"},
	} {
		t.Run(tc.status+" by "+tc.source+" "+tc.capture, func(t *testing.T) {
			r := newPaneRig(t, "agy", tc.status, tc.source).shows(tc.capture)
			if got := r.pass(); got.Status != "waiting" || got.StatusSource != "probe" || got.StatusAt != r.now {
				t.Fatalf("row = %q/%q at %d, want waiting/probe at %d", got.Status, got.StatusSource, got.StatusAt, r.now)
			}
			if n := r.captures(); n != 1 {
				t.Fatalf("captures = %d, want 1", n)
			}
		})
	}
}

// R498: idle, running and unmatched samples of a row that is not due a probe
// are dropped.
func TestAgyOtherSamplesFollowTheOrdinaryRules(t *testing.T) {
	for _, capture := range []string{"agy/idle.txt", "agy/running.txt", "agy/cancelled.txt", "unmatched.txt"} {
		for _, source := range []string{"hook", "probe"} {
			t.Run(source+" "+capture, func(t *testing.T) {
				r := newPaneRig(t, "agy", "running", source)
				if capture == "unmatched.txt" {
					if err := os.WriteFile(r.screen, []byte("nothing a rule knows\n"), 0o600); err != nil {
						t.Fatal(err)
					}
				} else {
					r.shows(capture)
				}
				r.assertUntouched(r.pass())
				if n := r.captures(); n != 1 {
					t.Fatalf("captures = %d, want 1", n)
				}
			})
		}
	}
}

// A row that is due takes its ordinary verdict from the one capture.
func TestAgyDueRowIsSampledOnce(t *testing.T) {
	r := newPaneRig(t, "agy", "running", "hook").shows("agy/idle.txt")
	if _, err := r.db.DB().Exec(`UPDATE sessions SET status_at = 1, hook_at = 1`); err != nil {
		t.Fatal(err)
	}
	if got := r.pass(); got.Status != "idle" || got.StatusSource != "probe" {
		t.Fatalf("row = %q/%q, want idle/probe", got.Status, got.StatusSource)
	}
	if n := r.captures(); n != 1 {
		t.Fatalf("captures = %d, want 1", n)
	}
}

// R498: an answered dialog that fired no hook is left on the next ordinary
// probe, and the sampled pane decides the status.
func TestAgyWaitingRowTakesTheNextOrdinaryProbesPaneVerdict(t *testing.T) {
	for _, tc := range []struct{ capture, status string }{
		{"agy/idle.txt", "idle"},
		{"agy/cancelled.txt", "idle"},
		{"agy/idle-draft.txt", "idle"},
		{"agy/running.txt", "running"},
		{"agy/waiting-question.txt", "waiting"},
		{"agy/running-streaming.txt", "running"},
		{"unmatched.txt", "waiting"},
	} {
		t.Run(tc.capture, func(t *testing.T) {
			r := newPaneRig(t, "agy", "waiting", "probe")
			if tc.capture == "unmatched.txt" {
				if err := os.WriteFile(r.screen, []byte("nothing a rule knows\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			} else {
				r.shows(tc.capture)
			}
			if _, err := r.db.DB().Exec(`UPDATE sessions SET status_at = 1`); err != nil {
				t.Fatal(err)
			}
			if got := r.pass(); got.Status != tc.status || got.StatusSource != "probe" {
				t.Fatalf("row = %q/%q, want %q/probe", got.Status, got.StatusSource, tc.status)
			}
			if n := r.captures(); n != 1 {
				t.Fatalf("captures = %d, want 1", n)
			}
		})
	}
}

// R498: the ordinary probe is only the fallback for a row no hook moved. A
// hook that sets a status moves a waiting row at once, with no capture and
// before any probe is due; one that sets none leaves it waiting.
func TestAgyWaitingRowTakesTheNextStatusHookBeforeAnyProbe(t *testing.T) {
	const conversation, subAgent = "48f6497e-f46b-45c7-8372-7ff6eeaa639c", "35f49226-a3bc-4b39-97fa-161b105652e0"
	hook := func(event, id string) string {
		return `{"hookEventName":"` + event + `","conversationId":"` + id + `","rootConversationId":"` + conversation + `","toolCall":{"name":"run_command"}}`
	}
	for name, tc := range map[string]struct {
		dialog, answered     string
		hooks                []string
		status, source, note string
	}{
		"folder trust, then the first prompt": {
			"agy/waiting-trust.txt", "agy/running.txt",
			[]string{hook("SessionStart", conversation), hook("PreInvocation", conversation)}, "running", "hook", "",
		},
		"dialog answered, then another model call": {
			"agy/waiting-question.txt", "agy/running.txt",
			[]string{hook("PreInvocation", conversation)}, "running", "hook", "",
		},
		"permission approved": {
			"agy/waiting-permission.txt", "agy/running.txt",
			[]string{hook("PostToolUse", conversation)}, "running", "hook", "run_command",
		},
		"turn finished": {
			"agy/waiting-permission.txt", "agy/idle.txt",
			[]string{hook("Stop", conversation)}, "idle", "hook", "",
		},
		"session start alone": {
			"agy/waiting-trust.txt", "agy/idle.txt",
			[]string{hook("SessionStart", conversation)}, "waiting", "probe", "folder trust",
		},
		"a sub-agent's tool and model call": {
			"agy/waiting-permission.txt", "agy/running.txt",
			[]string{hook("PostToolUse", subAgent), hook("PreInvocation", subAgent)}, "waiting", "probe", "permission prompt",
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newPaneRig(t, "agy", "starting", "tmux").shows(tc.dialog)
			if got := r.pass(); got.Status != "waiting" || got.StatusSource != "probe" {
				t.Fatalf("row = %q/%q, want the dialog's waiting/probe", got.Status, got.StatusSource)
			}
			r.shows(tc.answered)
			before := r.captures()
			for i, payload := range tc.hooks {
				if _, err := hookrecv.Receive(context.Background(), r.db, []byte(payload), r.row.ID, "", r.now+int64(i)+1); err != nil {
					t.Fatal(err)
				}
			}
			got := r.stored()
			if got.Status != tc.status || got.StatusSource != tc.source || got.StatusReason != tc.note {
				t.Fatalf("row = %q/%q %q, want %q/%q %q", got.Status, got.StatusSource, got.StatusReason, tc.status, tc.source, tc.note)
			}
			if n := r.captures(); n != before {
				t.Fatalf("captures = %d, want the dialog's %d alone", n, before)
			}
		})
	}
}

// Only starting and running rows are watched: an idle, waiting or error row
// that is not due is not captured.
func TestAgyOtherRowsAreNotWatched(t *testing.T) {
	for _, status := range []string{"idle", "waiting", "error"} {
		r := newPaneRig(t, "agy", status, "hook").shows("agy/waiting-permission.txt")
		r.assertUntouched(r.pass())
		if n := r.captures(); n != 0 {
			t.Errorf("%s: captures = %d, want 0", status, n)
		}
	}
}

// A kind without the capability is not sampled under a fresh hook, and its
// waiting sample does not beat one.
func TestKindWithoutWaitingFromPaneIsUnchanged(t *testing.T) {
	r := newPaneRig(t, "claude", "running", "hook").shows("claude/waiting-permission.txt")
	r.assertUntouched(r.pass())
	if n := r.captures(); n != 0 {
		t.Fatalf("captures = %d, want 0", n)
	}
	if err := r.svc.recordProbe(context.Background(), r.row, "waiting", "permission prompt", config.DefaultStaleAfter); err != nil {
		t.Fatal(err)
	}
	if got := r.stored(); got.Status != "running" || got.StatusSource != "hook" {
		t.Fatalf("row = %q/%q, want running/hook", got.Status, got.StatusSource)
	}
}

// R498: a hook that lands after the capture was issued and before the sample
// is written wins, also a repeat that moves only hook_at.
func TestHookBetweenCaptureAndWriteBeatsTheWaitingSample(t *testing.T) {
	for name, hook := range map[string]store.StatusUpdateInput{
		"repeated running":     {Status: "running", Reason: "prompt", EventKind: "user_prompt_submitted"},
		"stop":                 {Status: "idle", Reason: "stop", EventKind: "stop"},
		"tool done on running": {Status: "running", Reason: "run_command", EventKind: "post_tool_use", AllowedCurrentStatuses: []string{"waiting"}, AdvancesHookClock: true},
	} {
		t.Run(name, func(t *testing.T) {
			r := newPaneRig(t, "agy", "running", "hook").shows("agy/waiting-permission.txt")
			hook.SessionID, hook.Source = r.row.ID, "hook"
			landed := false
			// OnProbe runs between the capture and the write.
			r.svc.OnProbe = func(status string, sampledAt int64) {
				landed = status == "waiting"
				hook.At = sampledAt + 1
				if err := r.db.UpdateSessionStatus(context.Background(), hook); err != nil {
					t.Fatal(err)
				}
			}
			got := r.pass()
			want := "running"
			if hook.Status == "idle" {
				want = "idle"
			}
			if !landed || got.Status != want || got.StatusSource != "hook" || got.HookAt != r.now+1 {
				t.Fatalf("landed %v; row = %q/%q hook_at %d, want %s/hook at %d", landed, got.Status, got.StatusSource, got.HookAt, want, r.now+1)
			}
		})
	}
}

// The movement fallback does not call a quiet dialog idle before the sample
// is read.
func TestAgyDialogBeatsTheQuietMovementFallback(t *testing.T) {
	r := newPaneRig(t, "agy", "running", "movement").shows("agy/waiting-permission.txt")
	r.svc.Output = NewOutputClock(time.Second)
	if got := r.pass(); got.Status != "waiting" || got.StatusSource != "probe" {
		t.Fatalf("row = %q/%q, want waiting/probe", got.Status, got.StatusSource)
	}
}

// R498: the scoped pass of `-ctl wait` keeps its capture interval.
func TestSessionWatchKeepsItsCaptureIntervalForAWatchedRow(t *testing.T) {
	r := newPaneRig(t, "agy", "running", "hook").shows("agy/running.txt")
	now := time.Unix(1_000, 0)
	const spacing = 5 * time.Second
	watch := &SessionWatch{Service: r.svc, SessionID: r.row.ID, StaleAfter: config.DefaultStaleAfter,
		CaptureMinInterval: spacing, Now: func() time.Time { return now }}
	pass := func() store.Session {
		t.Helper()
		row, err := watch.Pass(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	pass()
	r.shows("agy/waiting-permission.txt")
	now = now.Add(spacing - time.Millisecond)
	if got := pass(); got.Status != "running" || r.captures() != 1 || watch.Verdict != "" {
		t.Fatalf("inside the interval: status %q, %d captures, verdict %q", got.Status, r.captures(), watch.Verdict)
	}
	now = now.Add(time.Millisecond)
	if got := pass(); got.Status != "waiting" || r.captures() != 2 || watch.Verdict != "waiting" {
		t.Fatalf("after the interval: status %q, %d captures, verdict %q", got.Status, r.captures(), watch.Verdict)
	}
}
