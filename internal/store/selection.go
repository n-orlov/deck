package store

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
)

// selectionUIStateKey is the ui_state key holding where the last deck to exit
// left its selection (SPEC §11, R541). Like every ui_state value it is not
// load-bearing.
const selectionUIStateKey = "selection"

// SavedSelection is that place: the selected session, or with no session id the
// selected group header.
type SavedSelection struct {
	SessionID string
	GroupID   int64 // the group the stop is in; 0 is the default group
	// Rows is the session's place: the ids of its group's rows as listed, in
	// screen order, the selected one among them.
	Rows []string
}

// savedSelectionJSON is SavedSelection as stored. Group is a pointer so that a
// value without one reads as unreadable, not as the default group.
type savedSelectionJSON struct {
	Session string   `json:"session,omitempty"`
	Group   *int64   `json:"group"`
	Rows    []string `json:"rows,omitempty"`
}

// readable says the value names a stop: a group, and with a session its place.
func (v savedSelectionJSON) readable() bool {
	return v.Group != nil && (v.Session == "" || slices.Contains(v.Rows, v.Session))
}

// GetSavedSelection returns the stored selection, or nil when none is stored or
// the stored value cannot be read; the next SetSavedSelection replaces it.
func (s *Store) GetSavedSelection(ctx context.Context) (*SavedSelection, error) {
	value, err := s.getUIState(ctx, selectionUIStateKey, "")
	if err != nil {
		return nil, err
	}
	var stored savedSelectionJSON
	if json.Unmarshal([]byte(value), &stored) != nil || !stored.readable() {
		return nil, nil
	}
	return &SavedSelection{SessionID: stored.Session, GroupID: *stored.Group, Rows: stored.Rows}, nil
}

// SetSavedSelection replaces the stored selection, so the last writer wins.
func (s *Store) SetSavedSelection(ctx context.Context, sel SavedSelection) error {
	encoded, err := json.Marshal(savedSelectionJSON{Session: sel.SessionID, Group: &sel.GroupID, Rows: sel.Rows})
	if err != nil {
		return fmt.Errorf("encode selection: %w", err)
	}
	return s.setUIState(ctx, selectionUIStateKey, string(encoded))
}
