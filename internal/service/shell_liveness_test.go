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
	"github.com/n-orlov/deck/internal/notify"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/testexec"
	"github.com/n-orlov/deck/internal/tmux"
)

// promptScreen is a pane that an agent probe would classify: Claude's
// trust gate, which reads as a question waiting for an answer.
const promptScreen = " Do you trust the files in this folder?\n ❯ 1. Yes, proceed\n   2. No, exit\n"

// promptPaneFakeTMux is a tmux with two live deck sessions whose panes both
// show promptScreen, recording every invocation (one line per call, the pane
// target included).
func promptPaneFakeTMux(t *testing.T, dir, slugA, slugB string) (script, log string) {
	t.Helper()
	log = filepath.Join(dir, "tmux-calls.log")
	script = filepath.Join(dir, "fake-tmux")
	screen := filepath.Join(dir, "screen.txt")
	if err := os.WriteFile(screen, []byte(promptScreen), 0o600); err != nil {
		t.Fatal(err)
	}
	body := strings.NewReplacer("@LOG@", log, "@A@", slugA, "@B@", slugB, "@SCREEN@", screen).Replace(`#!/bin/sh
printf '%s\n' "$*" >> '@LOG@'
for arg in "$@"; do
	case "$arg" in
	list-panes)
		printf '%s\n' 'deck_@A@|%1|4242|0|||80|24|0' 'deck_@B@|%2|4243|0|||80|24|0'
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
	return script, log
}

type shellLivenessFixture struct {
	db     *store.Store
	logger *audit.Logger
	svc    Service
	log    string
	shell  store.Session
	claude store.Session
}

// newShellLivenessFixture holds a shell row and a hook-less claude row, both
// with a stale verdict in status, and both panes showing promptScreen.
func newShellLivenessFixture(t *testing.T, shellStatus string) shellLivenessFixture {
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
	mk := func(id, name, kind, status string) store.Session {
		s, err := db.CreateSession(context.Background(), store.CreateSessionInput{
			ID: id, Name: name, CWD: t.TempDir(), Agent: kind, CapturedPath: "/bin",
			Status: status, StatusSource: "tmux", StatusAt: 1, CreatedAt: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	shell := mk("00000000-0000-4000-8000-000000000701", "sh", "shell", shellStatus)
	claude := mk("00000000-0000-4000-8000-000000000702", "cl", "claude", "starting")
	script, log := promptPaneFakeTMux(t, home, shell.Slug, claude.Slug)
	registry := agent.NewRegistry()
	registry.Register(agent.NewClaude())
	registry.Register(agent.NewShell())
	svc := Service{Store: db, TMux: tmux.Client{Binary: script, Socket: "shell-live"}, Audit: logger, Clock: clock, Agents: registry}
	return shellLivenessFixture{db: db, logger: logger, svc: svc, log: log, shell: shell, claude: claude}
}

func (f shellLivenessFixture) captures(t *testing.T, pane string) int {
	t.Helper()
	n := 0
	data, err := os.ReadFile(f.log)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.Contains(line, "capture-pane") && strings.Contains(line, pane) {
			n++
		}
	}
	return n
}

// R444 (SPEC §3, §3.4, §8's adapter table): a shell is never pane-classified.
// A `-ctl wait` pass on a starting shell whose pane shows a screen an agent
// probe would classify promotes it to running by liveness (source tmux) and
// never captures its pane, while the same pass on a hook-less claude row with
// the same screen does capture and classify it. That is the distinction SPEC
// draws between shell liveness promotion and the agent pane probe.
func TestSessionWatchPromotesAShellByLivenessAndNeverProbesIt(t *testing.T) {
	f := newShellLivenessFixture(t, "starting")
	ctx := context.Background()
	watch := &SessionWatch{Service: f.svc, SessionID: f.shell.ID, StaleAfter: 45 * time.Second, CaptureMinInterval: time.Millisecond}
	for pass := 0; pass < 3; pass++ {
		after, err := watch.Pass(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if after.Status != "running" || after.StatusSource != "tmux" {
			t.Fatalf("pass %d left the shell %q from %q, want running from tmux", pass, after.Status, after.StatusSource)
		}
	}
	if n := f.captures(t, "%1"); n != 0 {
		t.Fatalf("the wait captured the shell's pane %d times; a shell is never probed", n)
	}

	// Control: the same pass on an agent row with the same screen probes it.
	agentWatch := &SessionWatch{Service: f.svc, SessionID: f.claude.ID, StaleAfter: 45 * time.Second, CaptureMinInterval: time.Millisecond}
	after, err := agentWatch.Pass(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n := f.captures(t, "%2"); n == 0 {
		t.Fatal("the wait never captured the agent's pane; the fixture cannot tell probing apart")
	}
	if after.StatusSource != "probe" {
		t.Fatalf("the agent row is %q from %q after its probe, want a probe verdict", after.Status, after.StatusSource)
	}
}

// R444 (SPEC §3, §10.3 limit 2): an unattended shell's status still changes
// through a TUI-less reconcile, but a change is not a dispatch. A stale running
// shell is never sampled by the TUI's probing reconcile either, and `_hook`'s
// lazy pass (Reconcile) promotes a starting shell with a tmux.shell_live event
// that offers the event hook nothing, while only a shell's death offers one.
func TestShellStatusChangesByLivenessAndOnlyItsDeathIsOffered(t *testing.T) {
	ctx := context.Background()

	stale := newShellLivenessFixture(t, "running")
	if err := stale.svc.ReconcileWithProbes(ctx, 45*time.Second); err != nil {
		t.Fatal(err)
	}
	if n := stale.captures(t, "%1"); n != 0 {
		t.Fatalf("the probing reconcile captured a stale shell's pane %d times", n)
	}
	row, err := stale.db.GetSession(ctx, stale.shell.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != "running" || row.StatusSource != "tmux" {
		t.Fatalf("the probing reconcile moved a shell to %q from %q", row.Status, row.StatusSource)
	}

	f := newShellLivenessFixture(t, "starting")
	if err := f.svc.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	row, err = f.db.GetSession(ctx, f.shell.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != "running" {
		t.Fatalf("_hook's liveness pass left a live shell %q, want running", row.Status)
	}
	var kind, reason string
	if err := f.db.DB().QueryRow(`SELECT kind, COALESCE(reason, '') FROM events WHERE session_id = ? ORDER BY seq DESC LIMIT 1`, f.shell.ID).Scan(&kind, &reason); err != nil {
		t.Fatal(err)
	}
	if kind != "tmux.shell_live" {
		t.Fatalf("the promotion recorded %q, want tmux.shell_live", kind)
	}
	if offered, ok := notify.OfferedKind(kind, reason); ok {
		t.Fatalf("a shell promotion offers %q; SPEC §10.4 says it offers nothing", offered)
	}
	for stored, want := range map[string]string{"tmux.pane_dead": "error", "tmux.session_gone": "ended"} {
		if offered, ok := notify.OfferedKind(stored, ""); !ok || offered != want {
			t.Fatalf("a shell death recorded as %s offers %q (%v), want %q", stored, offered, ok, want)
		}
	}
	if status, _ := agent.NewShell().Probe(promptScreen); status != "" {
		t.Fatalf("the shell probe classified a prompt screen as %q; it always declines", status)
	}
}
