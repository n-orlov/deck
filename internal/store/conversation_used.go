package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// A conversation is used once deck has seen a message in it (R542, SPEC
// §9.1). The row keeps that for its current conversation (conversation_used)
// and for the locked one (resume_pin_used). Each column holds 0 (unused), 1
// (used) or 2: used, with a blank start of it in flight (R543). A message of
// the new launch writes 1 over the 2, so what is still 2 when the launch is
// up had none; a launch that dies leaves 2, which reads as used.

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

// BeginBlankStart records, before a blank start of the lost conversation
// conversationID is launched, that any message seen from now on is one of the
// new launch (R543). The conversation still reads as used.
func (s *Store) BeginBlankStart(ctx context.Context, sessionID, conversationID string) error {
	if _, err := s.execWithin(ctx, `UPDATE sessions SET
		conversation_used = CASE WHEN conversation_id = ? AND conversation_used = 1 THEN 2 ELSE conversation_used END,
		resume_pin_used = CASE WHEN resume_pin = ? AND resume_pin_used = 1 THEN 2 ELSE resume_pin_used END
		WHERE id = ?`, conversationID, conversationID, sessionID); err != nil {
		return fmt.Errorf("record the blank start: %w", err)
	}
	return nil
}

// AbortBlankStart takes a BeginBlankStart back when its launch failed: the
// conversation is used, as before. After CompleteBlankStart it does nothing.
func (s *Store) AbortBlankStart(ctx context.Context, sessionID string) error {
	if _, err := s.execWithin(ctx, `UPDATE sessions SET
		conversation_used = MIN(conversation_used, 1), resume_pin_used = MIN(resume_pin_used, 1)
		WHERE id = ?`, sessionID); err != nil {
		return fmt.Errorf("take back the blank start: %w", err)
	}
	return nil
}

// CompleteBlankStart concludes a blank start whose launch succeeded: the id
// is unused unless a message of the new launch arrived, and one event says
// that the conversation was lost.
func (s *Store) CompleteBlankStart(ctx context.Context, sessionID, conversationID string, at int64) error {
	return s.mutateSessionWithEvent(ctx, sessionID, "conversation_used", ConversationLostEvent,
		"the agent no longer had the conversation: a blank one was started", conversationID, at,
		`UPDATE sessions SET
			conversation_used = CASE WHEN conversation_used = 2 THEN 0 ELSE conversation_used END,
			resume_pin_used = CASE WHEN resume_pin_used = 2 THEN 0 ELSE resume_pin_used END
			WHERE id = ?`)
}

// ConversationLostEvent is the kind of the one event a blank start of a lost
// conversation writes; its payload is the conversation id (R543).
const ConversationLostEvent = "conversation_lost"
