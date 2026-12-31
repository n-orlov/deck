package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/store"
)

// Rename implements the `i` detail dialog's rename action (SPEC §11.4, PRD
// requirement 31, I-8): it changes a session's display name only. The tmux
// session name (`deck_<slug>`) is never touched — store.RenameSession never
// writes the `slug` column — so a rename can never move, recreate, or
// otherwise disturb a live pane's identity. newName is trimmed the same
// way the create modal's own name field is (SPEC.md:194: rename treats the
// name like any other one, no special blank-default handling here); a
// blank result after trimming is refused rather than silently keeping the
// old name.
func (s Service) Rename(ctx context.Context, sessionID, newName string) (store.Session, error) {
	if s.Store == nil || s.Clock == nil {
		return store.Session{}, errors.New("renaming a session requires a store and clock")
	}
	if sessionID == "" {
		return store.Session{}, errors.New("session id is required")
	}
	// A leading `#` is never stored (SPEC §8, R459); a name of only `#` is blank.
	trimmed := agent.StoredName(newName)
	if trimmed == "" {
		return store.Session{}, errors.New("new name is required")
	}
	// SPEC §8 (R536): the agent's chosen name is read first, so a rename
	// typed there a moment earlier is older than this one.
	observed := s.observeBeforeRename(ctx, sessionID)
	// SPEC §9.2 (R77): if this name (or its slug) is held only by a
	// tombstoned row, RenameSession reaps that row inside its own
	// transaction, exactly like CreateSession does for CreateShell/
	// CreateAgent. Note the holders now, remove their files only after
	// that commit -- a rename that is refused (a live or archived holder)
	// must leave a still-restorable session's scrollback untouched.
	reapedHolders, err := s.tombstonedNameHolders(ctx, trimmed)
	if err != nil {
		return store.Session{}, err
	}
	if err := s.Store.RenameSessionByUser(ctx, sessionID, trimmed, !observed, s.Clock.Now().UnixMilli()); err != nil {
		return store.Session{}, err
	}
	if err := s.reapedHolderFiles(ctx, reapedHolders); err != nil {
		return store.Session{}, fmt.Errorf("clean up the session reaped by reusing name %q: %w", trimmed, err)
	}
	s.offerRenamed(ctx, sessionID, "user", trimmed)
	return s.Store.GetSession(ctx, sessionID)
}

// observeBeforeRename applies the naming rules to what the agent holds now and
// reports whether it answered. A read that fails never stops the rename.
func (s Service) observeBeforeRename(ctx context.Context, sessionID string) bool {
	if s.Agents == nil {
		return false
	}
	session, err := s.Store.GetSession(ctx, sessionID)
	if err != nil {
		return false
	}
	_, observed, err := s.observeName(ctx, session, NameHint{})
	return err == nil && (observed || s.lastReportStands(session))
}

// lastReportStands reports whether the row's baseline is what its agent holds
// now: an agent that only reports its name (Pi's extension) has nothing to read,
// so the last report is its answer (SPEC §8.3).
func (s Service) lastReportStands(session store.Session) bool {
	if !session.NameBaselineRead || !adoptionEligible(session) || !s.adoptionOn(session) {
		return false
	}
	adapter, ok := s.Agents.Lookup(session.Agent)
	if !ok {
		return false
	}
	_, reads := adapter.(agent.NameReader)
	return !reads && adapter.Capabilities().Name.ClaimsRead()
}
