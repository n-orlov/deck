package main

import (
	"context"
	"io"
	"strconv"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/audit"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/tmux"
)

// TestFirstReconcileAfterOpenThinsOldProbeEvents is R517's "when it runs": the
// store open and the retention pass it makes leave the old repeated probe
// events alone, and the first tick of the TUI's reconcile thins them, although
// retention has just used up its own hour.
func TestFirstReconcileAfterOpenThinsOldProbeEvents(t *testing.T) {
	ctx := context.Background()
	settings, paths := hookCapSettings(t)
	settings.StaleAfter = 45 * time.Second
	settings.EventRetentionDays = 30

	seed, err := store.Open(paths)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := seed.CreateSession(ctx, store.CreateSessionInput{
		ID: "thin", Name: "thin", CWD: t.TempDir(), Agent: "shell", CapturedPath: "/bin",
		Status: "stopped", StatusSource: "user", StatusAt: 100, CreatedAt: 100,
	}); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour).UnixMilli()
	for i := int64(0); i < 10; i++ {
		if err := seed.RecordSessionEvent(ctx, "thin", "probe.running", "working", old+i); err != nil {
			t.Fatal(err)
		}
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(paths)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	probes := func() int {
		t.Helper()
		var n int
		if err := db.DB().QueryRowContext(ctx, `SELECT count(*) FROM events WHERE kind = 'probe.running'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// The two passes cmd/deck makes on open, before the first frame.
	if err := db.EnforceEventRetention(ctx, settings.EventRetentionDays, settings.Clock.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	preFrameTombstoneSweep(ctx, db, settings, io.Discard)
	if got := probes(); got != 10 {
		t.Fatalf("probe events after open = %d, want all 10 (no thinning on open)", got)
	}

	// No server on this socket: tmux reads as an empty liveness view, and the
	// stopped row needs none.
	registry := agent.NewRegistry()
	registry.Register(agent.NewShell())
	logger, err := audit.New(paths, settings.Clock)
	if err != nil {
		t.Fatal(err)
	}
	reconcile := newTUIReconcile(db, service.Service{
		Store: db, TMux: tmux.Client{Socket: "priv-thin-" + strconv.Itoa(int(time.Now().UnixNano()))},
		Audit: logger, Clock: settings.Clock, IDs: config.NewIDGenerator(""), Agents: registry,
	}, settings)
	if err := reconcile(ctx); err != nil {
		t.Fatalf("first reconcile: %v", err)
	}
	if got := probes(); got != 2 {
		t.Fatalf("probe events after the first reconcile = %d, want the first and the last", got)
	}
}
