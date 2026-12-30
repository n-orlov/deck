package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// A conversation is used once deck has seen a message in it (R542, SPEC
// §9.1). The row keeps that for its current conversation (conversation_used)
// and for the locked one (resume_pin_used).

// markUsedSQL marks an id as used wherever the row holds it, as the current
// conversation, the locked one, or both.
const markUsedSQL = `UPDATE sessions SET
	conversation_used = CASE WHEN conversation_id = ? THEN 1 ELSE conversation_used END,
	resume_pin_used = CASE WHEN resume_pin = ? THEN 1 ELSE resume_pin_used END
	WHERE id = ?`

// heldUsedSQL is what the row knows of the id it is about to hold: the mark of
// the current or locked conversation when it is that one, else none.
const heldUsedSQL = `CASE WHEN conversation_id = ? THEN conversation_used WHEN resume_pin = ? THEN resume_pin_used ELSE 0 END`

// MarkConversationUsed records that conversationID has had a message. It does
// nothing for an id the row holds neither as current nor as locked.
func (s *Store) MarkConversationUsed(ctx context.Context, sessionID, conversationID string) error {
	if sessionID == "" || conversationID == "" {
		return errors.New("session id and conversation id are required")
	}
	if _, err := s.execWithin(ctx, markUsedSQL, conversationID, conversationID, sessionID); err != nil {
		return fmt.Errorf("mark conversation used: %w", err)
	}
	return nil
}

// markUsedTx is MarkConversationUsed inside a status update's transaction. An
// empty id marks nothing.
func markUsedTx(ctx context.Context, tx *sql.Tx, sessionID, conversationID string) error {
	if conversationID == "" {
		return nil
	}
	if _, err := tx.ExecContext(ctx, markUsedSQL, conversationID, conversationID, sessionID); err != nil {
		return fmt.Errorf("mark conversation used: %w", err)
	}
	return nil
}
