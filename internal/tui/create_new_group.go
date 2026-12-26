package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/tui/lineedit"
)

// newGroupOptionLabel is the Group picker's last option (R452): choosing it
// opens an inline name input in the same dialog. It is not a group, so it has
// no row and no real id.
const newGroupOptionLabel = "+ new group…"

// newGroupOptionID is the option's id in the cycle set and, once a name has
// been accepted, the value createGroupID holds while that name waits for the
// dialog's own confirm. No real groups.id is negative.
const newGroupOptionID int64 = -1

// createGroupNameLead is drawn before the name input's editor: the option's
// own label.
const createGroupNameLead = newGroupOptionLabel + ": "

// createGroupNameRow is the Group row's value while the name input is open.
func (m Model) createGroupNameRow() string {
	width := m.createFieldWidth(createFieldGroup) - stringWidth(createGroupNameLead)
	if width < 1 {
		width = 1
	}
	return m.createGroupEdit.View(width, m.createEditStyle(createFieldGroup))
}

// openCreateGroupName starts the name input, prefilled with a name already
// accepted for this dialog. The selected option is left as it was, so Esc has
// nothing to undo.
func (m *Model) openCreateGroupName() {
	m.createGroupNaming = true
	m.createGroupEdit = lineedit.New(m.createGroupNew)
	m.createGroupLastUsed = false
}

// updateCreateGroupName is the name input's keys, which take the dialog ahead
// of everything else while it is open: Enter accepts, Esc returns to the
// option selected before, and every other key is the shared line editor's, so
// a comma or a space is typed literally (§11.5, §11.11).
func (m Model) updateCreateGroupName(msg tea.KeyMsg) Model {
	switch msg.String() {
	case "esc":
		m.createGroupNaming = false
	case "enter":
		m.acceptCreateGroupName()
	case "up", "down", "tab":
	default:
		if isFieldCopyKey(msg) {
			return m.copyFieldText(m.createGroupEdit.Value(), false)
		}
		if edited, ok := m.createGroupEdit.Update(msg); ok {
			m.createGroupEdit = edited
		}
	}
	return m
}

// acceptCreateGroupName closes the name input on a name that names an existing
// group (selecting it) or one the validator accepts (held until confirm). A
// refused name keeps the input open; its error is already on the row.
func (m *Model) acceptCreateGroupName() {
	id, name, ok := acceptGroupName(m.createGroupEdit.Value(), m.createGroups)
	if ok {
		m.createGroupID, m.createGroupNew, m.createGroupNaming = id, name, false
	}
}

// acceptGroupName is what Enter does with a typed name in either dialog's name
// input: the id of the listed group it names (and no pending name), or the
// pending-name id with the validated name; ok is false for a name the
// validator refuses.
func acceptGroupName(typed string, groups []store.Group) (id int64, pending string, ok bool) {
	if g, found := findGroupByName(groups, typed); found {
		return g.ID, "", true
	}
	name, err := store.ValidateGroupName(typed)
	if err != nil {
		return 0, "", false
	}
	return newGroupOptionID, name, true
}

// findGroupByName is the group in groups called name, trimmed and compared
// ASCII case-insensitively like groups.name's NOCASE.
func findGroupByName(groups []store.Group, name string) (store.Group, bool) {
	name = strings.TrimSpace(name)
	for _, g := range groups {
		if asciiOnlyFold(g.Name) == asciiOnlyFold(name) {
			return g, true
		}
	}
	return store.Group{}, false
}

// asciiOnlyFold lower-cases ASCII letters only, so two names that differ by a
// non-ASCII case do not match (SQLite's NOCASE does not fold them either).
func asciiOnlyFold(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// createGroupNameHelp is the name input's one-line help: what the typed name
// would do, or the validator's own error. An empty (or blank) name is one the
// validator refuses too, so its error is shown from the moment the input
// opens; the footer already says how to leave (§11.4).
func (m Model) createGroupNameHelp() string {
	return groupNameHelp(m.createGroupEdit.Value(), m.createGroups)
}

// groupNameHelp is that help for typed against the groups the dialog listed.
func groupNameHelp(typed string, groups []store.Group) string {
	if g, ok := findGroupByName(groups, typed); ok {
		return "existing group: Enter selects " + g.Name
	}
	if _, err := store.ValidateGroupName(typed); err != nil {
		return err.Error() + "; Enter is refused"
	}
	return "new group, created when the dialog is confirmed; Enter accepts"
}

// createGroupFooterLine is the footer while the name input is open.
func (m Model) createGroupFooterLine() string {
	return "Enter accepts the group name · Esc keeps " + m.createGroupName(m.createGroupID) + " · Editing: Left/Right Home/End alt+b/alt+f ctrl+w alt+backspace ctrl+u/ctrl+k · alt+w copies the field"
}

// createGroupPendingName is the new group's name when the Group field holds
// one waiting for confirm, else "".
func (m Model) createGroupPendingName() string {
	if m.createGroupID == newGroupOptionID {
		return m.createGroupNew
	}
	return ""
}

// ensureNewGroup is the group called name at confirm time: the existing row
// when one holds the name (created elsewhere since it was typed, or lost the
// race to us), else a new one.
func ensureNewGroup(ctx context.Context, db *store.Store, name string) (store.Group, error) {
	if db == nil {
		return store.Group{}, errors.New("no store to create the group in")
	}
	if g, found, err := lookupGroup(ctx, db, name); err != nil || found {
		return g, err
	}
	g, err := db.CreateGroup(ctx, name)
	return groupAfterCreate(ctx, db, name, g, err)
}

// lookupGroup is the stored group called name, if any.
func lookupGroup(ctx context.Context, db *store.Store, name string) (store.Group, bool, error) {
	groups, err := db.ListGroups(ctx)
	if err != nil {
		return store.Group{}, false, err
	}
	g, found := findGroupByName(groups, name)
	return g, found, nil
}

// groupAfterCreate is CreateGroup's outcome for name: the group it made, or,
// when it lost a race for the name, the winner's row; any other error stays.
func groupAfterCreate(ctx context.Context, db *store.Store, name string, g store.Group, err error) (store.Group, error) {
	if !errors.Is(err, store.ErrGroupNameExists) {
		return g, err
	}
	if won, found, lerr := lookupGroup(ctx, db, name); lerr == nil && found {
		return won, nil
	}
	return g, err
}

// createGroupResolver is the group id the create call is made with: the
// Group field's own, or, for a name waiting for confirm, the id of the group
// ensureNewGroup writes now. It runs inside the create command, so the group
// row exists only once the dialog is confirmed.
func (m Model) createGroupResolver() func(context.Context) (*int64, error) {
	pending, fixed, db := m.createGroupPendingName(), m.createGroupIDPointer(), m.store
	return func(ctx context.Context) (*int64, error) {
		if pending == "" {
			return fixed, nil
		}
		g, err := ensureNewGroup(ctx, db, pending)
		if err != nil {
			return nil, fmt.Errorf("create group %q: %w", pending, err)
		}
		return &g.ID, nil
	}
}

// groupedShellCreate and groupedAgentCreate wrap the create calls so the
// resolved group id is the one they are given.
func (m Model) groupedShellCreate() func(context.Context, service.ShellCreateInput) (store.Session, error) {
	next, resolve := m.create, m.createGroupResolver()
	return func(ctx context.Context, in service.ShellCreateInput) (store.Session, error) {
		gid, err := resolve(ctx)
		if err != nil {
			return store.Session{}, err
		}
		in.GroupID = gid
		return next(ctx, in)
	}
}

func (m Model) groupedAgentCreate() func(context.Context, service.AgentCreateInput) (store.Session, error) {
	next, resolve := m.createAgentSession, m.createGroupResolver()
	return func(ctx context.Context, in service.AgentCreateInput) (store.Session, error) {
		gid, err := resolve(ctx)
		if err != nil {
			return store.Session{}, err
		}
		in.GroupID = gid
		return next(ctx, in)
	}
}

// createGroupRow is the Group row: the selected option and the cycle set, or,
// while the name input is open, the input and what the typed name would do.
func (m Model) createGroupRow(groupNames []string, help string) createRow {
	if m.createGroupNaming {
		return createRow{label: createFieldLabels[createFieldGroup], lead: createGroupNameLead, value: m.createGroupNameRow(), help: m.createGroupNameHelp()}
	}
	value, note := m.createGroupName(m.createGroupID), cycleNote(groupNames)
	if m.createGroupPendingName() != "" {
		// "<name> (new)": the mark is a note after the value, not part of it.
		value, note = m.createGroupNew, "(new) "+note
	}
	return createRow{label: createFieldLabels[createFieldGroup], value: value, note: note, help: help}
}
