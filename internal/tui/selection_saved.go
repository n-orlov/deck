package tui

import (
	"context"
	"slices"

	"github.com/n-orlov/deck/internal/store"
)

// §11's "deck opens where you left it" rule (R541): the selection is written to
// ui_state on a normal exit and applied to the first list a starting deck loads.

// SaveSelection writes the current selection for the next start. The launcher
// calls it once the program has exited normally. It writes nothing when no
// list was ever loaded, or when nothing is selected, so what an earlier exit
// stored survives.
func (m Model) SaveSelection(ctx context.Context) error {
	if m.store == nil || !m.listLoaded {
		return nil
	}
	sel, ok := m.selectionToSave()
	if !ok {
		return nil
	}
	return m.store.SetSavedSelection(ctx, sel)
}

// selectionToSave names the selected stop: a group header, or a session with
// its group and its place there.
func (m Model) selectionToSave() (store.SavedSelection, bool) {
	if gid, ok := m.selected.GroupID(); ok {
		return store.SavedSelection{GroupID: gid}, true
	}
	session, ok := m.selectedSession()
	if !ok {
		return store.SavedSelection{}, false
	}
	gid := sessionGroupID(session)
	return store.SavedSelection{SessionID: session.ID, GroupID: gid, Rows: m.placeInGroup(session.ID)}, true
}

// placeInGroup is the rows of the session's group as the next start will list
// them, without a filter. An archived row, which only a filter lists, keeps
// the rows it has around it on the screen.
func (m Model) placeInGroup(sessionID string) []string {
	unfiltered := m
	unfiltered.filterQuery = ""
	unfiltered.sessions = m.baseSessions
	if rows := unfiltered.groupRowIDs(sessionID); rows != nil {
		return rows
	}
	return m.groupRowIDs(sessionID)
}

// groupRowIDs is the ids of the rows of the group listing sessionID, in screen
// order, or nil when it is not listed.
func (m Model) groupRowIDs(sessionID string) []string {
	for _, group := range m.groupSessions() {
		ids := make([]string, len(group.Sessions))
		for i, row := range group.Sessions {
			ids[i] = row.Session.ID
		}
		if slices.Contains(ids, sessionID) {
			return ids
		}
	}
	return nil
}

// applySavedSelection puts the selection where the last exit left it, once, on
// the first list loaded. A selection the user made before that list arrived
// stays, and a later select intent (applyPendingSelectIntent) still overrides
// this one. With nothing to apply, the ordinary default stays.
func (m *Model) applySavedSelection() {
	m.listLoaded = true
	saved := m.savedSelection
	m.savedSelection = nil
	if saved == nil || m.selectedByUser {
		return
	}
	if c, ok := m.savedCursor(*saved); ok {
		m.selected = c
		m.selectedByUser = true
	}
}

// savedCursor is the stop for a saved selection. A listed session is selected
// wherever it is now; behind a folded group, that group's header. A session
// that is gone is replaced from its saved place in its saved group. ok is
// false when the group is gone too.
func (m Model) savedCursor(saved store.SavedSelection) (sidebarCursor, bool) {
	if idx := indexOfSessionID(m.sessions, saved.SessionID); idx >= 0 {
		if gid := sessionGroupID(m.sessions[idx]); m.isGroupCollapsed(gid) {
			return headerCursor(gid), true
		}
		return rowCursor(idx), true
	}
	for _, group := range m.groupSessions() {
		if group.GroupID != saved.GroupID {
			continue
		}
		if saved.SessionID == "" || len(group.Sessions) == 0 || m.isGroupCollapsed(group.GroupID) {
			return headerCursor(group.GroupID), true
		}
		return rowCursor(group.Sessions[rowTakingSavedPlace(group.Sessions, saved)].Index), true
	}
	return sidebarCursor{}, false
}

// rowTakingSavedPlace is R540 for a session that left between two starts: of
// the rows saved with it that the group still lists, the next one, else the
// previous one. When all of those have left too, the row now at its position.
// rows is not empty.
func rowTakingSavedPlace(rows []indexedSession, saved store.SavedSelection) int {
	at := slices.Index(saved.Rows, saved.SessionID)
	previous := slices.Clone(saved.Rows[:at])
	slices.Reverse(previous)
	for _, id := range slices.Concat(saved.Rows[at+1:], previous) {
		if i := slices.IndexFunc(rows, func(row indexedSession) bool { return row.Session.ID == id }); i >= 0 {
			return i
		}
	}
	return min(at, len(rows)-1)
}
