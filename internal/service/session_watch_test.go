package service

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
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

// twoPaneFakeTMux is a tmux that reports two live deck sessions, each with one
// live pane, and records every invocation. The panes are %1 (for slug a) and %2
// (for slug b); a capture answers with a screen no probe rule matches.
func twoPaneFakeTMux(t *testing.T, dir, slugA, slugB string) (script, log string) {
	t.Helper()
	log = filepath.Join(dir, "tmux-calls.log")
	script = filepath.Join(dir, "fake-tmux")
	body := strings.NewReplacer("@LOG@", log, "@A@", slugA, "@B@", slugB).Replace(`#!/bin/sh
printf '%s\n' "$*" >> '@LOG@'
for arg in "$@"; do
	case "$arg" in
	list-panes)
		printf '%s\n' 'deck_@A@|%1|4242|0|||80|24|0' 'deck_@B@|%2|4243|0|||80|24|0'
		exit 0
		;;
	capture-pane)
		printf '%s\n' 'nothing a probe rule knows'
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

func countEvents(t *testing.T, db *store.Store, sessionID string) int {
	t.Helper()
	var n int
	if err := db.DB().QueryRow(`SELECT count(*) FROM events WHERE session_id = ?`, sessionID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestSessionWatchTouchesOnlyTheWaitedOnSession proves R436's scoping: a pass
// reads and probes the one session, leaves another session's row and pane
// alone, and captures the waited-on pane no more often than
// capture_min_interval.
func TestSessionWatchTouchesOnlyTheWaitedOnSession(t *testing.T) {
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
	// Both rows are old enough to be probe-eligible, so a pass that wandered
	// onto the other row would capture its pane and record a probe miss.
	mk := func(id, name string) store.Session {
		s, err := db.CreateSession(ctx, store.CreateSessionInput{
			ID: id, Name: name, CWD: t.TempDir(), Agent: "claude", CapturedPath: "/bin",
			Status: "running", StatusSource: "hook", StatusAt: 1, CreatedAt: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	waited, other := mk("00000000-0000-4000-8000-000000000501", "waited"), mk("00000000-0000-4000-8000-000000000502", "other")
	script, log := twoPaneFakeTMux(t, home, waited.Slug, other.Slug)
	registry := agent.NewRegistry()
	registry.Register(agent.NewClaude())
	svc := Service{Store: db, TMux: tmux.Client{Binary: script, Socket: "watch"}, Audit: logger, Clock: clock, Agents: registry}

	otherBefore, err := db.GetSession(ctx, other.ID)
	if err != nil {
		t.Fatal(err)
	}
	eventsBefore := countEvents(t, db, other.ID)

	now := time.Date(2025, 1, 2, 3, 0, 0, 0, time.UTC)
	const spacing = 5 * time.Second
	watch := &SessionWatch{
		Service: svc, SessionID: waited.ID, StaleAfter: 45 * time.Second, CaptureMinInterval: spacing,
		Now: func() time.Time { return now },
	}
	captures := func() (waitedPane, otherPane int) {
		for _, line := range readLines(t, log) {
			if !strings.Contains(line, "capture-pane") {
				continue
			}
			switch {
			case strings.Contains(line, "%1"):
				waitedPane++
			case strings.Contains(line, "%2"):
				otherPane++
			}
		}
		return waitedPane, otherPane
	}
	pass := func(at time.Duration) {
		t.Helper()
		now = time.Date(2025, 1, 2, 3, 0, 0, 0, time.UTC).Add(at)
		if _, err := watch.Pass(ctx); err != nil {
			t.Fatalf("pass at +%s: %v", at, err)
		}
	}
	// The first pass captures; passes inside the spacing do not; the pass at the
	// spacing captures again.
	for _, step := range []struct {
		at   time.Duration
		want int
	}{
		{0, 1}, {500 * time.Millisecond, 1}, {2 * time.Second, 1}, {spacing - time.Millisecond, 1},
		{spacing, 2}, {spacing + time.Second, 2}, {2*spacing - time.Millisecond, 2}, {2 * spacing, 3},
	} {
		pass(step.at)
		if got, _ := captures(); got != step.want {
			t.Fatalf("after the pass at +%s the waited-on pane was captured %d times, want %d (capture_min_interval %s)", step.at, got, step.want, spacing)
		}
	}
	if _, otherCaptured := captures(); otherCaptured != 0 {
		t.Fatalf("the other session's pane was captured %d times; a scoped pass never touches it", otherCaptured)
	}
	for _, line := range readLines(t, log) {
		if strings.Contains(line, "%2") {
			t.Fatalf("a tmux command named the other session's pane: %q", line)
		}
	}
	otherAfter, err := db.GetSession(ctx, other.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(otherBefore, otherAfter) {
		t.Fatalf("the other session's row changed:\nbefore %#v\nafter  %#v", otherBefore, otherAfter)
	}
	if got := countEvents(t, db, other.ID); got != eventsBefore {
		t.Fatalf("the other session gained events: %d, want %d", got, eventsBefore)
	}
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	contents, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	var lines []string
	for _, line := range strings.Split(string(contents), "\n") {
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// TestSessionWatchWritesNoEvent proves a wait is a read-only verb (SPEC §3.4):
// the verdicts its pass reaches go to the session row -- a live shell is
// promoted from starting to running, a row whose tmux session vanished is
// stopped -- but no events row and no audit line is written for either. The
// same verdicts from the TUI's reconcile do write their events (the control at
// the end), so the silence is the watch's, not the fixture's.
func TestSessionWatchWritesNoEvent(t *testing.T) {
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
	mk := func(id, name, kind, status, source string) store.Session {
		s, err := db.CreateSession(ctx, store.CreateSessionInput{
			ID: id, Name: name, CWD: t.TempDir(), Agent: kind, CapturedPath: "/bin",
			Status: status, StatusSource: source, StatusAt: 1, CreatedAt: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	shell := mk("00000000-0000-4000-8000-000000000601", "sh", "shell", "starting", "tmux")
	gone := mk("00000000-0000-4000-8000-000000000602", "gone", "claude", "running", "hook")
	// tmux lists the shell's pane and some other session's; gone's is absent.
	script, _ := twoPaneFakeTMux(t, home, shell.Slug, "unrelated")
	registry := agent.NewRegistry()
	registry.Register(agent.NewClaude())
	registry.Register(agent.NewShell())
	svc := Service{Store: db, TMux: tmux.Client{Binary: script, Socket: "watch"}, Audit: logger, Clock: clock, Agents: registry}

	for _, row := range []struct {
		session store.Session
		want    string
	}{{shell, "running"}, {gone, "stopped"}} {
		watch := &SessionWatch{Service: svc, SessionID: row.session.ID, StaleAfter: 45 * time.Second, CaptureMinInterval: time.Second}
		after, err := watch.Pass(ctx)
		if err != nil {
			t.Fatalf("pass for %s: %v", row.session.Name, err)
		}
		if after.Status != row.want {
			t.Fatalf("after the pass %s has status %q, want %q", row.session.Name, after.Status, row.want)
		}
		if n := countEvents(t, db, row.session.ID); n != 0 {
			t.Fatalf("the pass for %s wrote %d events rows; a wait writes none", row.session.Name, n)
		}
	}
	for _, line := range readLines(t, logger.Path()) {
		if strings.Contains(line, shell.ID) || strings.Contains(line, gone.ID) {
			t.Fatalf("the watch wrote an audit line: %s", line)
		}
	}

	// Control: the TUI's reconcile reaching the same verdict does record it.
	control := mk("00000000-0000-4000-8000-000000000603", "ctl-control", "claude", "running", "hook")
	if err := svc.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if n := countEvents(t, db, control.ID); n != 1 {
		t.Fatalf("the TUI reconcile wrote %d events rows for a vanished session, want 1", n)
	}
}
