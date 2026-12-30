package tui

import (
	tea "github.com/charmbracelet/bubbletea"

	"github.com/n-orlov/deck/internal/store"
)

// §11's "the selection keeps its place" rule (R540): when the selected session
// leaves the list, the selection goes to the row that takes its place on the
// screen. m.sessions is in sort order (attention by default), which is not the
// order on the screen, so the rule is worked out from the stops as they were
// painted before the list changed, never from an index into m.sessions.

// screenStop is one stop of the sidebar as painted, named so that it still
// means the same thing after the list has been reloaded: a group header by its
// group id, a session row by its group id and session id.
type screenStop struct {
	header    bool
	groupID   int64
	sessionID string
}

// screenPlace is where the selection stood before the list changed.
type screenPlace struct {
	stops []screenStop // the visible stops, in screen order
	at    int          // the selected row's index in stops, -1 when it has none
	id    string       // the selected row's session id, "" on a header
	onRow bool
}

// stopFor names the cursor c as a screenStop. groupID is the group of the
// header last passed in screen order, which is the group a row is drawn under.
func (m Model) stopFor(c sidebarCursor, groupID int64) screenStop {
	if gid, ok := c.GroupID(); ok {
		return screenStop{header: true, groupID: gid}
	}
	idx, _ := c.SessionIndex()
	return screenStop{groupID: groupID, sessionID: m.sessions[idx].ID}
}

// screenStops answers the visible stops in screen order, and each one's cursor.
func (m Model) screenStops() ([]screenStop, []sidebarCursor) {
	cursors := m.visibleSessionIndices()
	stops := make([]screenStop, 0, len(cursors))
	var groupID int64
	for _, c := range cursors {
		stop := m.stopFor(c, groupID)
		groupID = stop.groupID
		stops = append(stops, stop)
	}
	return stops, cursors
}

// screenPlace records where the selection stands. Every path that changes which
// sessions are listed takes this before it changes anything, the group list
// included, and hands it to keepSelectionPlace afterwards.
func (m Model) screenPlace() screenPlace {
	id, onRow := m.selectedRowAnchor()
	stops, _ := m.screenStops()
	place := screenPlace{stops: stops, at: -1, id: id, onRow: onRow}
	for i, stop := range stops {
		if onRow && !stop.header && stop.sessionID == id {
			place.at = i
		}
	}
	return place
}

// keepSelectionPlace re-lands a row selection after the list changed: on the
// same session while it is still listed (a re-sort never moves the selection),
// otherwise on the stop that takes its place on the screen. A header selection
// is left alone -- a header is named by its group id, not by a position.
func (m *Model) keepSelectionPlace(place screenPlace) {
	if !place.onRow {
		return
	}
	if idx := indexOfSessionID(m.sessions, place.id); idx >= 0 {
		m.selected = rowCursor(idx)
		return
	}
	if place.at < 0 {
		m.selected = m.clampRowCursor(m.selected)
		return
	}
	m.selected = m.cursorTakingPlace(place)
}

// cursorTakingPlace is the cursor of the stop that takes over a departed row's
// place, or rowCursor(0) when no stop of the old screen is left.
func (m Model) cursorTakingPlace(place screenPlace) sidebarCursor {
	stops, cursors := m.screenStops()
	now := make(map[screenStop]sidebarCursor, len(stops))
	for i, stop := range stops {
		now[stop] = cursors[i]
	}
	for _, stop := range placeCandidates(place.stops, place.at) {
		if c, ok := now[stop]; ok {
			return c
		}
	}
	return rowCursor(0)
}

// placeCandidates lists the stops that may take the place of the row at stops[at],
// best first: the next rows of its group, then the previous ones, the group's
// header, the stops below the group and then those above it. A list without
// group headers is one group. The caller takes the first that is still on the
// screen, which skips the rows that left together with the selected one.
func placeCandidates(stops []screenStop, at int) []screenStop {
	header, end := groupBounds(stops, at)
	out := append([]screenStop(nil), stops[at+1:end]...)
	out = appendReversed(out, stops[header+1:at])
	if header >= 0 {
		out = append(out, stops[header])
	}
	out = append(out, stops[end:]...)
	return appendReversed(out, stops[:max(header, 0)])
}

// groupBounds answers the index of the header of the group holding stops[at]
// (-1 when the list has none above it) and the index just past its last row.
func groupBounds(stops []screenStop, at int) (header, end int) {
	header = at - 1
	for header >= 0 && !stops[header].header {
		header--
	}
	end = at + 1
	for end < len(stops) && !stops[end].header {
		end++
	}
	return header, end
}

func appendReversed(out, stops []screenStop) []screenStop {
	for i := len(stops) - 1; i >= 0; i-- {
		out = append(out, stops[i])
	}
	return out
}

// dropSessionRows takes sessions that have just left a list (deleted, archived
// or un-archived) out of both pools at once, in the same Update as the message
// that says so, and keeps the selection's place. The reload the caller issues
// stays the authoritative reconciliation.
func (m *Model) dropSessionRows(ids ...string) {
	previous, ok := m.selectedSession()
	place := m.screenPlace()
	gone := make(map[string]bool, len(ids))
	for _, id := range ids {
		gone[id] = true
	}
	m.baseSessions = withoutSessions(m.baseSessions, gone)
	m.archivedSessions = withoutSessions(m.archivedSessions, gone)
	m.sessions = m.filteredSessions()
	m.keepSelectionPlace(place)
	m.selectVisibleStopAfterReload(false)
	m.followReloadedSelection()
	m.clearEntryRefusalIfSelectedSessionChanged(previous.ID, ok)
}

func withoutSessions(sessions []store.Session, gone map[string]bool) []store.Session {
	kept := sessions[:0:0]
	for _, s := range sessions {
		if !gone[s.ID] {
			kept = append(kept, s)
		}
	}
	return kept
}

// selectRestored selects the session an undo brought back: at once when it is
// already listed, otherwise on the first load that lists it (the same one-shot
// intent a create uses).
func (m *Model) selectRestored(sessionID string) {
	if sessionID == "" {
		return
	}
	previous, ok := m.selectedSession()
	m.pendingSelectSessionID = sessionID
	m.applyPendingSelectIntent()
	m.clearEntryRefusalIfSelectedSessionChanged(previous.ID, ok)
}

// rereadArchivedPool follows a periodic reload while a query lists archived
// rows: that reload never reads them, so without this an archived row another
// deck or `-ctl` removed would never leave the list.
func (m Model) rereadArchivedPool() tea.Cmd {
	if m.filterQuery == "" {
		return nil
	}
	return m.loadArchivedSessions
}

// reloadAfterRestore is the reload a restore issues. A restored session may be
// an archived one, which only the filter's archived pool lists.
func (m Model) reloadAfterRestore() tea.Cmd {
	if m.filterQuery == "" {
		return m.loadSessions
	}
	return tea.Batch(m.loadSessions, m.loadArchivedSessions)
}
