package store

import "context"

// ContextField is a value of a row that a launch exports to its pane as a
// DECK_SESSION_* variable (SPEC §6.1).
type ContextField int

// The values of a row that can change while its session runs.
const (
	ContextName ContextField = iota
	ContextConversationID
	ContextProfile
	ContextGroup
)

// ContextChange says which value was written, and for which rows: the one
// SessionID names, or, when it is empty, the members of GroupID.
type ContextChange struct {
	Field     ContextField
	SessionID string
	GroupID   int64
}

// ContextObserver is told of a ContextChange once it is committed.
type ContextObserver func(context.Context, ContextChange)

// ObserveContext sets the one observer of the changes this Store commits. Set
// it before the Store is shared.
func (s *Store) ObserveContext(observer ContextObserver) { s.contextObserver = observer }

// announce tells the observer of a change unless the write failed, and returns
// the write's error as it is. No transaction or connection may be held.
func (s *Store) announce(ctx context.Context, err error, change ContextChange) error {
	if err == nil && s.contextObserver != nil {
		s.contextObserver(ctx, change)
	}
	return err
}

// announceName is announce for a write that reports whether it renamed.
func (s *Store) announceName(ctx context.Context, renamed bool, sessionID string) {
	if renamed {
		_ = s.announce(ctx, nil, ContextChange{Field: ContextName, SessionID: sessionID})
	}
}
