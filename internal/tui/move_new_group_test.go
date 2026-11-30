package tui

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

// movePickerOnAlpha opens the `i` -> `g` picker on session-alpha (group alpha).
func movePickerOnAlpha(t *testing.T) (m Model, db *store.Store, alpha, bravo store.Group, groups func() []string) {
	t.Helper()
	db, idAlpha, _, _, alpha, bravo := newGroupMoveTestStore(t)
	s, err := db.GetSession(context.Background(), idAlpha)
	if err != nil {
		t.Fatal(err)
	}
	m = groupMoveTestModel(t, db, []store.Session{s}, 0)
	return m, db, alpha, bravo, func() []string {
		all, err := db.ListGroups(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		names := make([]string, 0, len(all))
		for _, g := range all {
			names = append(names, g.Name)
		}
		return names
	}
}

// confirmMove presses Enter in the picker and runs the command it returns.
func confirmMove(t *testing.T, m Model) sessionGroupMoved {
	t.Helper()
	_, cmd := m.Update(key("enter"))
	if cmd == nil {
		t.Fatal("Enter produced no command")
	}
	msg, ok := cmd().(sessionGroupMoved)
	if !ok {
		t.Fatalf("Enter produced %T, want sessionGroupMoved", cmd())
	}
	return msg
}

func TestMoveGroupCycleEndsWithNewGroupOption(t *testing.T) {
	m, _, _, _, _ := movePickerOnAlpha(t)
	var names []string
	for _, o := range m.moveGroupCycleOptions() {
		names = append(names, o.Name)
	}
	if got, want := strings.Join(names, "|"), "alpha|bravo|default|"+newGroupOptionLabel; got != want {
		t.Fatalf("cycle order = %q, want %q", got, want)
	}
}

func TestMoveGroupNewNameMovesTheSessionIntoTheNewGroup(t *testing.T) {
	m, _, _, _, groups := movePickerOnAlpha(t)
	m = pressKeys(m, "left", "left") // alpha -> default -> + new group…
	if !m.moveGroupNaming {
		t.Fatal("cycling onto + new group… did not open the name input")
	}
	if got := strings.Join(groups(), ","); got != "alpha,bravo" {
		t.Fatalf("groups while naming = %q, want no new row", got)
	}
	m = pressKeys(m, "r", "e", "s", "e", "a", "r", "c", "h", "enter")
	if m.moveGroupNaming || !strings.Contains(m.View(), "research (new)") {
		t.Fatalf("after Enter: naming=%v, want the row to read research (new)", m.moveGroupNaming)
	}
	if got := strings.Join(groups(), ","); got != "alpha,bravo" {
		t.Fatalf("groups before confirm = %q, want no new row until the dialog is confirmed", got)
	}
	moved := confirmMove(t, m)
	if moved.err != nil || moved.session.GroupID == nil {
		t.Fatalf("move: %+v", moved)
	}
	if got := strings.Join(groups(), ","); got != "alpha,bravo,research" {
		t.Fatalf("groups after confirm = %q", got)
	}
	all, _ := m.store.ListGroups(context.Background())
	for _, g := range all {
		if g.Name == "research" && *moved.session.GroupID != g.ID {
			t.Fatalf("session moved to group %d, want research (%d)", *moved.session.GroupID, g.ID)
		}
	}
}

func TestMoveGroupNameTypesACommaLiterally(t *testing.T) {
	m, _, _, _, _ := movePickerOnAlpha(t)
	m = pressKeys(m, "left", "left", "a", ",", "b")
	if got := m.moveGroupEdit.Value(); got != "a,b" {
		t.Fatalf("name input holds %q, want a,b", got)
	}
	if m.settingsOpen {
		t.Fatal("a comma in the name input opened settings")
	}
}

func TestMoveGroupNameEscReturnsToCurrentGroupAndMovesNothing(t *testing.T) {
	m, _, alpha, _, groups := movePickerOnAlpha(t)
	m = pressKeys(m, "left", "left", "g", "h", "o", "s", "t", "esc")
	if m.moveGroupNaming || !m.movingGroup {
		t.Fatalf("esc at the name input: naming=%v moving=%v, want the input closed and the picker open", m.moveGroupNaming, m.movingGroup)
	}
	if m.moveGroupValue != alpha.ID {
		t.Fatalf("selected group %d after esc, want alpha (%d)", m.moveGroupValue, alpha.ID)
	}
	if got := strings.Join(groups(), ","); got != "alpha,bravo" {
		t.Fatalf("groups after esc = %q, want no new row", got)
	}
	moved := confirmMove(t, m)
	if moved.err != nil || moved.session.GroupID == nil || *moved.session.GroupID != alpha.ID {
		t.Fatalf("confirming after esc: %+v, want the session still in alpha", moved)
	}
}

func TestMoveGroupNameValidatorErrorBlocksAcceptAndExistingNameIsSelected(t *testing.T) {
	m, _, _, bravo, groups := movePickerOnAlpha(t)
	m = pressKeys(m, "left", "left", "#", "x")
	if help := moveHelp(m); !strings.Contains(help, "must not start with - or #") {
		t.Fatalf("help = %q, want the validator's error", help)
	}
	m = pressKeys(m, "enter")
	if !m.moveGroupNaming || m.moveGroupNew != "" {
		t.Fatalf("enter on #x: naming=%v pending=%q, want the input kept open", m.moveGroupNaming, m.moveGroupNew)
	}
	m = pressKeys(m, "backspace", "backspace", "B", "r", "a", "v", "o")
	if help := moveHelp(m); !strings.Contains(help, "existing group") {
		t.Fatalf("help = %q, want the existing group hint", help)
	}
	m = pressKeys(m, "enter")
	if m.moveGroupValue != bravo.ID || m.moveGroupNew != "" || len(groups()) != 2 {
		t.Fatalf("value=%d pending=%q groups=%v, want bravo selected and no new row", m.moveGroupValue, m.moveGroupNew, groups())
	}
}

func TestMoveGroupJoinsAGroupCreatedElsewhereBetweenTypingAndConfirm(t *testing.T) {
	m, db, _, _, groups := movePickerOnAlpha(t)
	m = pressKeys(m, "left", "left", "r", "e", "s", "e", "a", "r", "c", "h", "enter")
	won, err := db.CreateGroup(context.Background(), "research")
	if err != nil {
		t.Fatal(err)
	}
	moved := confirmMove(t, m)
	if moved.err != nil || moved.session.GroupID == nil || *moved.session.GroupID != won.ID {
		t.Fatalf("move: %+v, want the session in the group created elsewhere (%d)", moved, won.ID)
	}
	if got := strings.Join(groups(), ","); got != "alpha,bravo,research" {
		t.Fatalf("groups = %q, want one research row", got)
	}
}

func TestMoveGroupRecreatesAShownGroupDeletedBeforeConfirm(t *testing.T) {
	m, db, _, bravo, groups := movePickerOnAlpha(t)
	m = pressKeys(m, "right") // alpha -> bravo
	if m.moveGroupValue != bravo.ID {
		t.Fatalf("setup: selected %d, want bravo", m.moveGroupValue)
	}
	if err := db.DeleteGroup(context.Background(), bravo.ID); err != nil {
		t.Fatal(err)
	}
	moved := confirmMove(t, m)
	if moved.err != nil || moved.session.GroupID == nil {
		t.Fatalf("move: %+v", moved)
	}
	all, _ := db.ListGroups(context.Background())
	if got := strings.Join(groups(), ","); got != "alpha,bravo" {
		t.Fatalf("groups = %q, want bravo recreated", got)
	}
	for _, g := range all {
		if g.Name == "bravo" && g.ID != *moved.session.GroupID {
			t.Fatalf("session in group %d, want the recreated bravo (%d)", *moved.session.GroupID, g.ID)
		}
	}
}

// optionCell is the cell of the last word of the cycle list ("group…)") in view.
func optionCell(t *testing.T, view string) (x, y int) {
	t.Helper()
	for row, line := range strings.Split(stripANSI(view), "\n") {
		if i := strings.Index(line, "group…)"); i >= 0 {
			return utf8.RuneCountInString(line[:i]), row
		}
	}
	t.Fatalf("no cycle list ending in + new group…) in:\n%s", stripANSI(view))
	return 0, 0
}

func TestNewGroupOptionIsClickableInTheMovePicker(t *testing.T) {
	m, _, alpha, _, _ := movePickerOnAlpha(t)
	m.settings = config.Settings{Mouse: true}
	m.width, m.height = 100, 30
	x, y := optionCell(t, m.View())
	updated, _ := m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	got := updated.(Model)
	if !got.moveGroupNaming || !got.movingGroup {
		t.Fatalf("click on + new group…: naming=%v moving=%v, want the name input open in the picker", got.moveGroupNaming, got.movingGroup)
	}
	if got.moveGroupValue != alpha.ID {
		t.Fatalf("selected %d after the click, want %d until a name is accepted", got.moveGroupValue, alpha.ID)
	}
	// A click on another word of the dialog opens nothing.
	other, _ := m.Update(tea.MouseMsg{X: 3, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if other.(Model).moveGroupNaming {
		t.Fatal("a click away from the option opened the name input")
	}
}

func TestNewGroupOptionIsClickableInTheCreateDialog(t *testing.T) {
	m, _ := openCreateOnGroupField(t, "shells")
	m.settings = config.Settings{Mouse: true}
	m.width, m.height = 100, 60
	m.createField = createFieldName
	x, y := optionCell(t, m.View())
	updated, _ := m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	got := updated.(Model)
	if !got.createGroupNaming || !got.creating || got.createField != createFieldGroup {
		t.Fatalf("click on + new group…: naming=%v creating=%v field=%d, want the name input open on the Group field", got.createGroupNaming, got.creating, got.createField)
	}
}

func TestHelpOverlayListsTheMovePickersNewGroupOption(t *testing.T) {
	m := New(nil, config.Settings{}, "")
	m.width, m.height = 120, 600
	updated, _ := m.Update(key("?"))
	frame := updated.(Model).View()
	i := strings.Index(frame, "Group move dialog (i, then g)")
	if i < 0 {
		t.Fatal("the help overlay opened with ? has no Group move dialog section")
	}
	section := frame[i:]
	if j := strings.Index(section, "Text fields"); j > 0 {
		section = section[:j]
	}
	if !strings.Contains(section, newGroupOptionLabel) {
		t.Fatalf("the Group move dialog help does not list %q:\n%s", newGroupOptionLabel, section)
	}
}

func moveHelp(m Model) string {
	help, _ := m.moveGroupFooter()
	return help
}
