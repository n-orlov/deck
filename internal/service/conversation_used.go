package service

import (
	"context"
	"fmt"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/store"
)

// ConversationLost reports whether the conversation a relaunch of session
// would resume is lost (R542, SPEC §9.1): deck has seen a message in it and
// the lookup of case 1 (Claude) or case 7 (Qwen Code) positively finds no
// transcript. Only an agent that takes the id deck assigns and is started
// again without a transcript can lose one. A one-shot "start fresh" resumes
// nothing, so it loses nothing.
func (s Service) ConversationLost(session store.Session) bool {
	adapter, ok := s.Agents.Lookup(session.Agent)
	if !ok {
		return false
	}
	conversationID, freshOnce := baseResumeConversation(session)
	return losesConversation(adapter.Capabilities(), conversationUsed(session), freshOnce, !freshOnce && s.relaunchFresh(session, adapter, conversationID))
}

// conversationUsed is the used mark of the conversation a relaunch resumes:
// the locked one of a locked row, else the current one.
func conversationUsed(session store.Session) bool {
	if lockedConversation(session) {
		return session.ResumePinUsed
	}
	return session.ConversationUsed
}

// markTranscriptFound records conversationID as used when its transcript is
// there as deck looks for it to relaunch (R542), and reports that it did. It looks exactly where the
// relaunch decision does (relaunchFresh): only for an agent that can lose a
// conversation, and not for a locked one that is resumed whatever is there.
func (s Service) markTranscriptFound(ctx context.Context, session store.Session, adapter agent.Adapter, conversationID string) (bool, error) {
	finder, ok := adapter.(agent.RelaunchTranscriptFinder)
	caps := adapter.Capabilities()
	if !ok || !relaunchLooks(session, caps) || !finder.RelaunchTranscriptExists(s.transcriptInput(session, caps, conversationID)) {
		return false, nil
	}
	if err := s.Store.MarkConversationUsed(ctx, session.ID, conversationID); err != nil {
		return false, fmt.Errorf("record the used conversation of session %q: %w", session.Name, err)
	}
	return true, nil
}
