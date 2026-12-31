package service

import (
	"context"
	"sync"
	"time"

	"github.com/n-orlov/deck/internal/store"
)

// sessionEnvRounds bounds how often one change is written again because the
// row's value moved while it was being set.
const sessionEnvRounds = 4

// sessionEnvBound is the longest one change is followed, every member of a
// group included: a tmux that hangs holds the writer once, not once per row.
const sessionEnvBound = 5 * time.Second

// contextVariables is the variable each changeable row value is exported as.
var contextVariables = map[store.ContextField]string{
	store.ContextName:           "DECK_SESSION_NAME",
	store.ContextConversationID: "DECK_SESSION_CONVERSATION_ID",
	store.ContextProfile:        "DECK_SESSION_PROFILE",
	store.ContextGroup:          "DECK_SESSION_GROUP",
}

// sessionVariableSetter sets one variable in a row's live tmux session.
type sessionVariableSetter interface {
	SetSessionVariable(ctx context.Context, slug, key, value string) (bool, error)
}

// FollowRowChanges keeps the DECK_SESSION_* variables of live sessions current
// (SPEC §6.1) for every change this process writes through s.Store.
func (s Service) FollowRowChanges() {
	s.Store.ObserveContext(s.followRowChange)
}

// HeldRowChanges are changes a process has committed and not followed yet.
type HeldRowChanges struct {
	service Service
	mu      sync.Mutex
	changes []store.ContextChange
}

// HoldRowChanges is FollowRowChanges for a process that must not wait for tmux
// at the moment it writes (`deck _hook`, SPEC §10.4): the changes written
// through s.Store are kept until Follow.
func (s Service) HoldRowChanges() *HeldRowChanges {
	held := &HeldRowChanges{service: s}
	s.Store.ObserveContext(held.add)
	return held
}

func (h *HeldRowChanges) add(_ context.Context, change store.ContextChange) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.changes = append(h.changes, change)
}

// Follow sets the variables of the changes held so far, in the background and
// for at most budget. wait returns once that is over; with nothing held it
// returns at once.
func (h *HeldRowChanges) Follow(ctx context.Context, budget time.Duration) (wait func()) {
	h.mu.Lock()
	changes := h.changes
	h.changes = nil
	h.mu.Unlock()
	bounded, cancel := context.WithTimeout(ctx, budget)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		for _, change := range changes {
			h.service.followRowChange(bounded, change)
		}
	}()
	return func() { <-done }
}

func (s Service) followRowChange(ctx context.Context, change store.ContextChange) {
	ctx, cancel := context.WithTimeout(ctx, sessionEnvBound)
	defer cancel()
	key := contextVariables[change.Field]
	if change.SessionID != "" {
		s.setSessionVariable(ctx, change.SessionID, key)
		return
	}
	rows, err := s.Store.ListSessionsIncludingArchived(ctx)
	if err != nil {
		s.auditSessionVariable("", key)
		return
	}
	for _, row := range rows {
		if row.GroupID != nil && *row.GroupID == change.GroupID {
			s.setSessionVariable(ctx, row.ID, key)
		}
	}
}

// setSessionVariable sets key in the row's tmux session to what the row holds,
// in the form a launch uses, and reads the row again afterwards: a value
// another writer stored meanwhile is set in turn, so the last one stays. A
// failure changes nothing else.
func (s Service) setSessionVariable(ctx context.Context, sessionID, key string) {
	slug, value, read := s.rowVariable(ctx, sessionID, key)
	if !read {
		s.auditSessionVariable(sessionID, key)
		return
	}
	setter := s.variableSetter()
	for range sessionEnvRounds {
		live, err := setter.SetSessionVariable(ctx, slug, key, value)
		if err != nil {
			s.auditSessionVariable(sessionID, key)
		}
		if err != nil || !live {
			return
		}
		_, next, read := s.rowVariable(ctx, sessionID, key)
		if !read || next == value {
			return
		}
		value = next
	}
}

// rowVariable reads the row's slug and the value key has for it now.
func (s Service) rowVariable(ctx context.Context, sessionID, key string) (slug, value string, read bool) {
	row, err := s.Store.GetSession(ctx, sessionID)
	if err != nil {
		return "", "", false
	}
	return row.Slug, s.sessionContextEnv(row, "")[key], true
}

func (s Service) variableSetter() sessionVariableSetter {
	if s.VariablePane != nil {
		return s.VariablePane
	}
	return s.TMux
}

// auditSessionVariable logs a variable that could not be set, by name only:
// neither the value nor an error that might repeat it (SPEC §6.4).
func (s Service) auditSessionVariable(sessionID, key string) {
	if s.Audit == nil {
		return
	}
	event := "session_env.failed " + key
	if sessionID == "" {
		_ = s.Audit.Event(event)
		return
	}
	_ = s.Audit.Transition(sessionID, event)
}
