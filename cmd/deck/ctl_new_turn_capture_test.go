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

// captureRig drives the real scoped pass of `new --wait` against a fake tmux
// whose capture-pane takes time on the service clock: the clock is a frozen
// clock shared through its file, and the fake writes the moment the capture
// returns into that file after printing the pane. So the pane is read at the
// moment the pass issues the capture, and the command returns later.
type captureRig struct {
	ctx      context.Context
	t        *testing.T
	db       *store.Store
	clock    *config.Clock
	base     time.Time
	row      store.Session
	home     string
	waiter   *ctlWaiter
	clockAt  string // the shared clock file
	returnAt string // the moment the next capture returns, copied into clockAt by the fake
}

func newCaptureRig(t *testing.T) *captureRig {
	t.Helper()
	ctx := context.Background()
	home := t.TempDir()
	env := map[string]string{"DECK_HOME": home, "DECK_CLOCK": "2025-01-02T03:04:05Z", "DECK_CLOCK_STEP": "1ms"}
	settings, err := config.LoadFrom(func(key string) string { return env[key] }, func() (string, error) { return home, nil })
	if err != nil {
		t.Fatal(err)
	}
	r := &captureRig{ctx: ctx, t: t, clock: settings.Clock, home: home, base: time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC),
		clockAt: filepath.Join(settings.Paths.Home, "clock.now"), returnAt: filepath.Join(home, "return-at")}
	r.setClock(0)
	paths := config.Paths{Home: home, LogDir: filepath.Join(home, "log"), StateDB: filepath.Join(home, "state.db")}
	if r.db, err = store.Open(paths); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.db.Close() })
	logger, err := audit.New(paths, r.clock)
	if err != nil {
		t.Fatal(err)
	}
	r.row, err = r.db.CreateSession(ctx, store.CreateSessionInput{
		ID: "00000000-0000-4000-8000-000000000435", Name: "turn", CWD: home, Agent: "codex", CapturedPath: "/bin",
		Status: "starting", StatusSource: "tmux", StatusAt: r.ms(0), CreatedAt: r.ms(0),
	})
	if err != nil {
		t.Fatal(err)
	}
	screen := filepath.Join(home, "screen")
	script := filepath.Join(home, "fake-tmux")
	body := strings.NewReplacer("@S@", r.row.Slug, "@SCREEN@", screen, "@RET@", r.returnAt, "@CLOCK@", r.clockAt).Replace(`#!/bin/sh
for arg in "$@"; do
	case "$arg" in
	list-panes) printf '%s\n' 'deck_@S@|%1|4242|0|||80|24|0'; exit 0 ;;
	capture-pane)
		cat '@SCREEN@'
		if [ -f '@RET@' ]; then cp '@RET@' '@CLOCK@.ret' && mv '@CLOCK@.ret' '@CLOCK@'; fi
		exit 0 ;;
	esac
done
exit 0
`)
	if err := testexec.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	r.waiter = &ctlWaiter{ownTurn: true, watch: &service.SessionWatch{
		Service:   service.Service{Store: r.db, TMux: tmux.Client{Binary: script, Socket: "turn"}, Audit: logger, Clock: r.clock, Agents: newAgentRegistry()},
		SessionID: r.row.ID, StaleAfter: 500 * time.Millisecond,
	}}
	return r
}

// ms is the service-clock millisecond offset past the rig's base.
func (r *captureRig) ms(offset int64) int64 {
	return r.base.Add(time.Duration(offset) * time.Millisecond).UnixMilli()
}

func (r *captureRig) stamp(offset int64) []byte {
	return []byte(r.base.Add(time.Duration(offset)*time.Millisecond).Format(time.RFC3339Nano) + "\n")
}

// setClock puts the shared clock at offset ms past the base.
func (r *captureRig) setClock(offset int64) {
	r.t.Helper()
	if err := os.WriteFile(r.clockAt, r.stamp(offset), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// pass runs one scoped pass that issues its capture at start and whose capture
// returns at returns (0: in the same moment), with the pane showing pane, and
// reports whether the wait ended idle.
func (r *captureRig) pass(start, returns int64, pane string) (store.Session, bool) {
	r.t.Helper()
	r.setClock(start)
	_ = os.Remove(r.returnAt)
	if returns > 0 {
		if err := os.WriteFile(r.returnAt, r.stamp(returns), 0o600); err != nil {
			r.t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(r.home, "screen"), []byte(pane), 0o600); err != nil {
		r.t.Fatal(err)
	}
	got, err := r.waiter.pass(r.ctx, r.row.ID)
	if err != nil {
		r.t.Fatal(err)
	}
	outcome, done, err := r.waiter.turnOutcome(r.ctx, got)
	if err != nil {
		r.t.Fatal(err)
	}
	if done && outcome != "idle" {
		r.t.Fatalf("pass at %d ended %q, want idle", start, outcome)
	}
	return got, done
}

// prompt records the session's user_prompt_submitted event at offset.
func (r *captureRig) prompt(offset int64) {
	r.t.Helper()
	recordPrompt(r.ctx, r.t, r.db, r.row.ID, r.ms(offset), false)
}

// otherProbe records a running verdict another pane probe of the session took
// at offset (the TUI's reconcile, with its probe.running event; noEvent: a
// second scoped pass, which records none).
func (r *captureRig) otherProbe(offset int64, noEvent bool) {
	r.t.Helper()
	if err := r.db.UpdateSessionStatus(r.ctx, store.StatusUpdateInput{
		SessionID: r.row.ID, Status: "running", Reason: "working indicator", Source: "probe", At: r.ms(offset),
		StaleAfter: 500, EventKind: "probe.running", NoEvent: noEvent,
	}); err != nil {
		r.t.Fatal(err)
	}
}

// R434, SPEC §3.4 and §7: a pane probe is dated by the moment its capture was
// issued, and only a working sample dated after the prompt hook's millisecond
// is the delivered turn's own. A capture that read the pane before the hook
// but returned after it, or that shares the hook's millisecond, is a start-up
// observation: it earns no later idle, with no stop hook and no transcript
// reply. A working sample of the turn itself, however long its capture took
// to return and whatever start-up samples came before it, followed by an idle
// sample, still settles the turn.
func TestNewWaitDatesAProbeByItsCaptureNotItsReturn(t *testing.T) {
	type step struct {
		before  func(r *captureRig) // writes another process makes before this pass
		start   int64               // ms the pass issues its capture at
		returns int64               // ms the capture returns at; 0 the same moment
		pane    string
		done    bool
	}
	prompt := func(at int64) func(r *captureRig) { return func(r *captureRig) { r.prompt(at) } }
	cases := []struct {
		name  string
		steps []step
	}{
		// The review's two cases.
		{"a capture read before the hook returns after it: its running earns no idle", []step{
			{prompt(3000), 2000, 4000, codexWorkingPane, false},
			{nil, 5000, 0, codexIdlePane, false},
			{nil, 7000, 0, codexIdlePane, false},
		}},
		{"a startup capture in the prompt hook's own millisecond earns no idle", []step{
			{prompt(2000), 2000, 0, codexWorkingPane, false},
			{nil, 3000, 0, codexIdlePane, false},
			{nil, 5000, 0, codexIdlePane, false},
		}},
		// The same rule through evidence the review did not exercise.
		{"another probe's probe.running recorded after the hook from a capture begun before it earns no idle", []step{
			{func(r *captureRig) { r.prompt(3000); r.otherProbe(2500, false) }, 4000, 0, codexIdlePane, false},
			{nil, 6000, 0, codexIdlePane, false},
		}},
		{"a row running by another scoped probe dated in the hook's millisecond earns no idle", []step{
			{func(r *captureRig) { r.prompt(3000); r.otherProbe(3000, true) }, 3200, 0, codexIdlePane, false},
			{nil, 4000, 0, codexIdlePane, false},
			{nil, 6000, 0, codexIdlePane, false},
		}},
		{"a repeated running read before the hook whose capture returns after it earns no idle", []step{
			{nil, 1000, 0, codexWorkingPane, false},
			{prompt(3000), 2000, 3500, codexWorkingPane, false},
			{nil, 4500, 0, codexIdlePane, false},
			{nil, 6500, 0, codexIdlePane, false},
		}},
		// The other side: the turn's own working sample settles it.
		{"a capture issued a millisecond after the hook that returns late is the turn's: its idle ends the wait", []step{
			{prompt(3000), 3001, 4500, codexWorkingPane, false},
			{nil, 5000, 0, codexIdlePane, true},
		}},
		{"a startup capture in the hook's millisecond does not mask the turn's own working sample", []step{
			{prompt(2000), 2000, 0, codexWorkingPane, false},
			{nil, 4000, 4200, codexWorkingPane, false},
			{nil, 5000, 0, codexIdlePane, true},
		}},
		{"a capture read before the hook does not mask the turn's later working sample", []step{
			{prompt(3000), 2000, 4000, codexWorkingPane, false},
			{nil, 4500, 0, codexWorkingPane, false},
			{nil, 5500, 0, codexIdlePane, true},
		}},
		{"another probe's probe.running dated after the hook is the turn's: this pass's idle ends the wait", []step{
			{func(r *captureRig) { r.prompt(3000); r.otherProbe(3500, false) }, 4500, 0, codexIdlePane, true},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newCaptureRig(t)
			for i, s := range tc.steps {
				if s.before != nil {
					s.before(r)
				}
				got, done := r.pass(s.start, s.returns, s.pane)
				if done != s.done {
					t.Fatalf("pass %d at %d (row %s by %s, status_at %d, verdict %q at %d): done=%v, want %v",
						i, s.start, got.Status, got.StatusSource, got.StatusAt-r.ms(0), r.waiter.watch.Verdict,
						r.waiter.watch.VerdictAt-r.ms(0), done, s.done)
				}
			}
		})
	}
}

// SPEC §7: a probe verdict carries the moment its capture was issued, in the
// pass's VerdictAt and the row's status_at, not the moment the capture
// returned.
func TestProbeVerdictIsDatedWhenItsCaptureWasIssued(t *testing.T) {
	r := newCaptureRig(t)
	got, _ := r.pass(2000, 4000, codexWorkingPane)
	if got.Status != "running" || got.StatusSource != "probe" {
		t.Fatalf("row %s by %s, want running by probe", got.Status, got.StatusSource)
	}
	if got.StatusAt != r.ms(2000) || r.waiter.watch.VerdictAt != r.ms(2000) {
		t.Fatalf("status_at %d, VerdictAt %d; want both 2000 (the capture's issue, not its return at 4000)",
			got.StatusAt-r.ms(0), r.waiter.watch.VerdictAt-r.ms(0))
	}
	if now := r.clock.Now().UnixMilli(); now < r.ms(4000) {
		t.Fatalf("the clock reads %d after the pass; the fake capture did not return at 4000", now-r.ms(0))
	}
}
