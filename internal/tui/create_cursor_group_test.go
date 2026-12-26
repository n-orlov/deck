package tui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

// cursorGroupFixture is deck-18's (GH #156) shared setup: a real store
// holding groups "alpha" and "beta", with "beta" remembered as the last
// group a create used, so every test below can prove the create dialog's
// Group field follows the sidebar cursor rather than that remembered group.
func cursorGroupFixture(t *testing.T) (Model, store.Group, store.Group) {
	t.Helper()
	db := openStoreForLastCreateGroup(t)
	ctx := context.Background()
	alpha, err := db.CreateGroup(ctx, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	beta, err := db.CreateGroup(ctx, "beta")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetLastCreateGroup(ctx, beta.ID); err != nil {
		t.Fatal(err)
	}
	m := New(db, config.Settings{}, "")
	if m.lastCreateGroupID != beta.ID {
		t.Fatalf("fixture: lastCreateGroupID = %d, want %d", m.lastCreateGroupID, beta.ID)
	}
	m.sessions = []store.Session{
		{ID: "a1", Name: "a1", Agent: "shell", GroupID: groupIDPtr(alpha.ID), GroupName: alpha.Name},
		{ID: "d1", Name: "d1", Agent: "shell"},
	}
	return m, alpha, beta
}

func pressNew(t *testing.T, m Model) Model {
	t.Helper()
	updated, _ := m.Update(key("n"))
	m = updated.(Model)
	if !m.creating {
		t.Fatal("n did not open the create dialog")
	}
	return m
}

func assertCreateGroup(t *testing.T, m Model, wantID int64, wantName string, wantLastUsed bool) {
	t.Helper()
	if m.createGroupID != wantID {
		t.Fatalf("create dialog opened on Group id %d, want %d (%s)", m.createGroupID, wantID, wantName)
	}
	if got := m.createGroupName(m.createGroupID); got != wantName {
		t.Fatalf("Group field shows %q, want %q", got, wantName)
	}
	if m.createGroupLastUsed != wantLastUsed {
		t.Fatalf("createGroupLastUsed = %v, want %v", m.createGroupLastUsed, wantLastUsed)
	}
	row := groupFieldRow(t, m)
	if row.value != wantName || !strings.HasPrefix(row.note, "(left/right cycles: ") {
		t.Fatalf("Group row value = %q, want it to open on %q", row.value, wantName)
	}
	if got := strings.Contains(row.help, "(last used)"); got != wantLastUsed {
		t.Fatalf("Group row help = %q: (last used) label present = %v, want %v", row.help, got, wantLastUsed)
	}
}

// TestCreateGroupFollowsCursorSession: a cursor on a session in group
// alpha opens the dialog on alpha although beta was the last group used,
// and the field is not labelled "last used".
func TestCreateGroupFollowsCursorSession(t *testing.T) {
	m, alpha, _ := cursorGroupFixture(t)
	m.selected = rowCursor(0)
	assertCreateGroup(t, pressNew(t, m), alpha.ID, "alpha", false)
}

// TestCreateGroupFollowsCursorDefaultSession: a cursor on a default-group
// session opens on default, not on the remembered beta.
func TestCreateGroupFollowsCursorDefaultSession(t *testing.T) {
	m, _, _ := cursorGroupFixture(t)
	m.selected = rowCursor(1)
	assertCreateGroup(t, pressNew(t, m), 0, "default", false)
}

// TestCreateGroupFollowsCursorHeader: a cursor on a group header opens on
// that group -- an empty group's header and the default header included.
func TestCreateGroupFollowsCursorHeader(t *testing.T) {
	m, alpha, beta := cursorGroupFixture(t)
	m.selected = headerCursor(alpha.ID)
	assertCreateGroup(t, pressNew(t, m), alpha.ID, "alpha", false)

	// beta is also the remembered group, but this preselect came from the
	// cursor, so it is still not labelled "last used".
	m.selected = headerCursor(beta.ID)
	assertCreateGroup(t, pressNew(t, m), beta.ID, "beta", false)

	m.selected = headerCursor(0)
	assertCreateGroup(t, pressNew(t, m), 0, "default", false)
}

// TestCreateGroupCursorGroupUnresolvableFallsBackToDefault: a cursor whose
// group no longer resolves (deleted by another client since the sidebar
// loaded) opens on default -- createGroupName's own degrade -- never on
// the remembered group.
func TestCreateGroupCursorGroupUnresolvableFallsBackToDefault(t *testing.T) {
	m, _, _ := cursorGroupFixture(t)
	m.sessions[0].GroupID = groupIDPtr(9999)
	m.selected = rowCursor(0)
	assertCreateGroup(t, pressNew(t, m), 0, "default", false)

	m.selected = headerCursor(9999)
	assertCreateGroup(t, pressNew(t, m), 0, "default", false)
}

// TestCreateGroupEmptyList: with no sessions and nothing remembered the
// dialog opens on default. With no sessions the cursor names no group, so
// a remembered group that still exists is the fallback, labelled
// "last used".
func TestCreateGroupEmptyList(t *testing.T) {
	empty := New(nil, config.Settings{}, "")
	assertCreateGroup(t, pressNew(t, empty), 0, "default", false)

	m, _, beta := cursorGroupFixture(t)
	m.sessions = nil
	m.selected = rowCursor(0)
	assertCreateGroup(t, pressNew(t, m), beta.ID, "beta", true)
}

// TestCreateGroupFieldStaysEditableAfterCursorPreselect: the cursor-derived
// preselect is only a starting point; the Group field still cycles.
func TestCreateGroupFieldStaysEditableAfterCursorPreselect(t *testing.T) {
	m, alpha, _ := cursorGroupFixture(t)
	m.selected = rowCursor(0)
	m = pressNew(t, m)
	m.createField = createFieldGroup
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRight})
	m = updated.(Model)
	if m.createGroupID == alpha.ID {
		t.Fatal("right on the Group field did not cycle away from the cursor's group")
	}
}
