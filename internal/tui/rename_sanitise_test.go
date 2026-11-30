package tui

import (
	"context"
	"path/filepath"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
)

// TestRenameToANameWithEscapesStoresItSanitised is R458 (#140): i -> r with a
// name carrying OSC and CSI sequences and control characters runs the
// production service.RenameAndPush, and the row read back is the clean name.
func TestRenameToANameWithEscapesStoresItSanitised(t *testing.T) {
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

	// The editor drops raw control bytes but leaves an escape's parameter text,
	// so the dialog hands the pusher a name like "]0;pwned[31mred"; the pusher
	// here also lets the escapes themselves through, as a paste or a prefill
	// of a legacy name could, to prove the service cleans what it is given.
	escaping := func(ctx context.Context, id, name string) (store.Session, service.PushResult, error) {
		return svc.RenameAndPush(ctx, id, "\x1b]0;pwned\x07\x1b[31m"+name+"\x1b[2J\x07")
	}
	model := New(db, config.Settings{}, "").WithRenamePusher(escaping)
	model.sessions = []store.Session{{ID: "s1", Name: "alpha", Agent: "shell", Status: "running", Slug: "alpha"}}
	model.selected = rowCursor(0)
	model.detail = true

	got, _ := model.Update(key("r"))
	model = got.(Model)
	model.renameEdit = model.renameEdit.Insert("red name")
	got, cmd := model.Update(key("enter"))
	model = got.(Model)
	if cmd == nil {
		t.Fatalf("enter did not dispatch the rename: %q", model.renameNote)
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
	if want := "red name"; row.Name != want {
		t.Fatalf("stored name = %q, want %q", row.Name, want)
	}
}

// pasteKey is the KeyMsg bubbletea delivers for one bracketed paste.
func pasteKey(text string) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text), Paste: true}
}

// TestRenameByBracketedPasteStoresTheNameWithoutEscapeText is R458 (#140) on
// the paste path: i -> r, a bracketed paste of a name wrapped in CSI and OSC
// sequences (over the offered name, then appended), enter, through the
// production service.RenameAndPush with nothing in between. The line editor
// alone would drop only the ESC bytes and keep "[31m"; the row read back must
// hold the clean name, with no sequence's parameter text.
func TestRenameByBracketedPasteStoresTheNameWithoutEscapeText(t *testing.T) {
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

	for _, msg := range []tea.KeyMsg{key("r"), pasteKey("\x1b[31mred name\x1b[0m"), pasteKey(" \x1b]0;pwned\x07two\x1b[2J")} {
		got, _ := model.Update(msg)
		model = got.(Model)
	}
	if got, want := model.renameEdit.Value(), "red name two"; got != want {
		t.Fatalf("rename field after the pastes = %q, want %q", got, want)
	}
	got, cmd := model.Update(key("enter"))
	model = got.(Model)
	if cmd == nil {
		t.Fatalf("enter did not dispatch the rename: %q", model.renameNote)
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
	if want := "red name two"; row.Name != want {
		t.Fatalf("stored name = %q, want %q", row.Name, want)
	}
}

// R458 (#140): a bracketed paste into the create dialog's Name field loses its
// escape sequences whole, parameter text included, so the name the create
// stores is the clean one.
func TestCreateNamePasteDropsEscapeSequencesWhole(t *testing.T) {
	m := createEditOpen(t, t.TempDir())
	m.createField = createFieldName
	got, _ := m.Update(pasteKey("\x1b[31mred\x1b[0m \x1b]8;;http://x\x1b\\name\x1b]8;;\x1b\\"))
	m = got.(Model)
	if got, want := m.createText(createFieldName), "red name"; got != want {
		t.Fatalf("create Name after the paste = %q, want %q", got, want)
	}
}
