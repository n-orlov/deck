package tui

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
)

// TestRenameToHashNumberStoresTheNumber is R459 (#141): i -> r with `#7` runs
// the production service.RenameAndPush and the row read back from the store is
// named `7`, so the stored name can never read as the ctl `#<id>` reference.
func TestRenameToHashNumberStoresTheNumber(t *testing.T) {
	home := t.TempDir()
	db, err := store.OpenPath(home, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	clock, err := config.NewClock("2025-01-02T03:04:05Z", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateSession(context.Background(), store.CreateSessionInput{
		ID: "s1", Name: "alpha", CWD: t.TempDir(), Agent: "shell", CapturedPath: "/bin/sh",
		Status: "running", StatusAt: 1, CreatedAt: 1, PermissionProfile: "safe", NameSource: "user",
	}); err != nil {
		t.Fatal(err)
	}
	svc := service.Service{Store: db, Agents: agent.NewRegistry(), Clock: clock}

	model := New(db, config.Settings{}, "").WithRenamePusher(svc.RenameAndPush)
	model.sessions = []store.Session{{ID: "s1", Name: "alpha", Agent: "shell", Status: "running", Slug: "alpha"}}
	model.selected = rowCursor(0)
	model.detail = true

	got, _ := model.Update(key("r"))
	model = got.(Model)
	for _, k := range []string{"#", "7"} {
		got, _ = model.Update(key(k))
		model = got.(Model)
	}
	if model.renameEdit.Value() != "#7" {
		t.Fatalf("the dialog holds %q, want the typed #7", model.renameEdit.Value())
	}
	got, cmd := model.Update(key("enter"))
	model = got.(Model)
	if cmd == nil {
		t.Fatal("enter did not dispatch the rename")
	}
	got, _ = model.Update(cmd())
	model = got.(Model)
	if model.renaming {
		t.Fatalf("the dialog stayed open: %q", model.renameNote)
	}
	row, err := db.GetSession(context.Background(), "s1")
	if err != nil {
		t.Fatal(err)
	}
	if row.Name != "7" {
		t.Fatalf("stored name = %q, want 7", row.Name)
	}
}
