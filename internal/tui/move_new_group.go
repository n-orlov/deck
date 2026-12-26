package tui

import (
	"context"
	"fmt"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/tui/lineedit"
)

// The `g` move picker's own "+ new group…" option (R453). It mirrors the create
// dialog's (R452): the option is the cycle's last stop, choosing it opens an
// inline name input in the same dialog, and the group row is written only when
// the dialog is confirmed. It reuses newGroupOptionLabel/newGroupOptionID, so
// moveGroupValue holds newGroupOptionID while an accepted name waits.

// openMoveGroupName starts the name input, prefilled with a name already
// accepted for this dialog. moveGroupValue is left as it was, so Esc has
// nothing to undo.
func (m *Model) openMoveGroupName() {
	m.moveGroupNaming = true
	m.moveGroupEdit = lineedit.New(m.moveGroupNew)
}

// resetMoveGroupName clears the name input's state when the picker opens.
func (m *Model) resetMoveGroupName() {
	m.moveGroupNaming, m.moveGroupEdit, m.moveGroupNew = false, lineedit.Editor{}, ""
}

// updateMoveGroupName is the name input's keys, which take the picker ahead of
// everything else while it is open: Enter accepts, Esc returns to the option
// selected before (the picker stays open), and every other key is the shared
// line editor's, so a comma or a space is typed literally (§11.5, §11.11).
func (m Model) updateMoveGroupName(msg tea.KeyMsg) Model {
	switch msg.String() {
	case "esc":
		m.moveGroupNaming = false
	case "enter":
		m.acceptMoveGroupName()
	case "up", "down", "tab":
	default:
		if isFieldCopyKey(msg) {
			return m.copyFieldText(m.moveGroupEdit.Value(), false)
		}
		if edited, ok := m.moveGroupEdit.Update(msg); ok {
			m.moveGroupEdit = edited
		}
	}
	return m
}

// acceptMoveGroupName closes the name input on a name that names a listed
// group (selecting it) or one the validator accepts (held until confirm). A
// refused name keeps the input open; its error is already on the row.
func (m *Model) acceptMoveGroupName() {
	id, name, ok := acceptGroupName(m.moveGroupEdit.Value(), m.moveGroupOptions)
	if ok {
		m.moveGroupValue, m.moveGroupNew, m.moveGroupNaming = id, name, false
	}
}

// moveGroupNameRow is the New group row's value while the name input is open,
// after the option's own words (createGroupNameLead, the create dialog's too).
func (m Model) moveGroupNameRow() string {
	width := m.dialogWidth() - 4 - stringWidth(moveGroupRowLabel+createGroupNameLead)
	if width < 1 {
		width = 1
	}
	return m.moveGroupEdit.View(width, lineedit.Style{ASCII: m.settings.ASCII})
}

// moveGroupRowLabel is the label of the row the picker's choice lives on.
const moveGroupRowLabel = "New group:     "

// moveGroupRowField is that row: the selected option and the cycle set, or,
// while the name input is open, the input.
func (m Model) moveGroupRowField() formField {
	f := formField{label: moveGroupRowLabel, focused: true}
	if m.moveGroupNaming {
		f.label += createGroupNameLead
		f.value, f.offered = m.moveGroupNameRow(), m.moveGroupEdit.Offered()
		return f
	}
	f.value, f.note = m.moveGroupName(m.moveGroupValue), cycleNote(m.moveGroupNames())
	if m.moveGroupValue == newGroupOptionID && m.moveGroupNew != "" {
		// "<name> (new)": the mark is a note after the value, not part of it.
		f.value, f.note = m.moveGroupNew, "(new) "+f.note
	}
	return f
}

// moveGroupFields is the picker's two rows -- the group the session is in,
// which cannot be changed there, and the one it moves to -- and, while the
// name input is open, the line saying what the typed name would do.
func (m Model) moveGroupFields() []formLine {
	session, _ := m.selectedSession()
	lines := m.formFieldLines(formField{label: "Current group: ", value: sessionGroupLabel(session), fixed: true})
	lines = append(lines, m.formFieldLines(m.moveGroupRowField())...)
	if help, _ := m.moveGroupFooter(); help != "" {
		lines = append(lines, m.formPlainLines(roleHelp, help)...)
	}
	return lines
}

// moveGroupFooter is the footer line and, while the name input is open, the
// line above it saying what the typed name would do.
func (m Model) moveGroupFooter() (help, footer string) {
	if !m.moveGroupNaming {
		return "", "Left/Right cycles · Enter confirms · Esc cancels"
	}
	help = groupNameHelp(m.moveGroupEdit.Value(), m.moveGroupOptions)
	return help, "Enter accepts the group name · Esc keeps " + m.moveGroupName(m.moveGroupValue) + " · Editing: Left/Right Home/End alt+b/alt+f ctrl+w alt+backspace ctrl+u/ctrl+k · alt+w copies the field"
}

// moveGroupNames is the cycle set's names, for the row.
func (m Model) moveGroupNames() []string {
	options := m.moveGroupCycleOptions()
	names := make([]string, 0, len(options))
	for _, g := range options {
		names = append(names, g.Name)
	}
	return names
}

// moveGroupPendingLabel is moveGroupName's answer for the pending new name.
func (m Model) moveGroupPendingLabel() string {
	if m.moveGroupNew == "" {
		return "default"
	}
	return m.moveGroupNew + " (new)"
}

// moveGroupResolver is the group id the move is made with, resolved inside the
// command so the group row exists only once the dialog is confirmed: a name
// waiting for confirm is ensured (joined when another client created it since),
// a listed group that is gone by now is recreated under its name, and default
// or a group that still exists is used as is.
func (m Model) moveGroupResolver() func(context.Context) (int64, error) {
	value, db := m.moveGroupValue, m.store
	name := m.moveGroupNew
	if value > 0 {
		name = m.moveGroupName(value)
	}
	return func(ctx context.Context) (int64, error) { return resolveMoveGroup(ctx, db, value, name) }
}

// resolveMoveGroup is moveGroupResolver's body: value as it stands when the
// group is default or still stored (or there is no store to ask), else the
// group ensureNewGroup finds or writes under name.
func resolveMoveGroup(ctx context.Context, db *store.Store, value int64, name string) (int64, error) {
	if value == 0 || (value > 0 && db == nil) {
		return value, nil
	}
	if value > 0 {
		if _, stored, err := storedGroupByID(ctx, db, value); err != nil || stored {
			return value, err
		}
	}
	g, err := ensureNewGroup(ctx, db, name)
	if err != nil {
		return 0, fmt.Errorf("create group %q: %w", name, err)
	}
	return g.ID, nil
}

// storedGroupByID is the stored group with id, if it still exists.
func storedGroupByID(ctx context.Context, db *store.Store, id int64) (store.Group, bool, error) {
	if db == nil {
		return store.Group{}, false, nil
	}
	groups, err := db.ListGroups(ctx)
	if err != nil {
		return store.Group{}, false, err
	}
	for _, g := range groups {
		if g.ID == id {
			return g, true, nil
		}
	}
	return store.Group{}, false, nil
}
