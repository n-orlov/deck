package service

import (
	"context"

	"github.com/n-orlov/deck/internal/store"
)

// sessionEnvRounds bounds how often one change is written again because the
// row's value moved while it was being set.
const sessionEnvRounds = 4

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

func (s Service) followRowChange(ctx context.Context, change store.ContextChange) {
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
