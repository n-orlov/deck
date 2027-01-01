package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/store"
)

// TurnBoundary is what stood when a message was typed (R558): nothing from
// before it says anything of that message's turn.
type TurnBoundary struct {
	// EventSeq is the session's newest event then, and At the millisecond.
	EventSeq, At int64
	// LaunchGeneration names the launch the message was typed into.
	LaunchGeneration string
	// Replies marks the assistant records the transcript held then, or as soon
	// after as it was known and could be read (agent.RepliedSince).
	Replies agent.ReplyMark
	// PaneError is the probe's reason for an error the pane showed then, "" for
	// none.
	PaneError string
}

// ReadTurnBoundary reads the boundary of the message about to be typed into
// session's pane. The caller holds the pane, has waited all it will, and types
// straight after.
func (s Service) ReadTurnBoundary(ctx context.Context, session store.Session) (TurnBoundary, error) {
	var boundary TurnBoundary
	row, err := s.Store.GetSession(ctx, session.ID)
	if err != nil {
		return boundary, err
	}
	adapter, ok := s.Agents.Lookup(row.Agent)
	if !ok {
		return boundary, fmt.Errorf("no adapter for agent kind %q", row.Agent)
	}
	boundary.LaunchGeneration = row.LaunchGeneration
	if boundary.PaneError, err = s.paneError(ctx, adapter, row); err != nil {
		return boundary, err
	}
	boundary.Replies = s.markReplies(ctx, adapter, row)
	// The number before the clock: an event recorded between the two is dated
	// before the boundary, or counts as after it by both.
	if boundary.EventSeq, err = s.Store.LastEventSeq(ctx, row.ID); err != nil {
		return boundary, err
	}
	boundary.At = s.Clock.Now().UnixMilli()
	boundary.Replies.At = boundary.At
	return boundary, nil
}

// paneError is the probe's reason for an error on the session's pane, "" when
// it shows none or has ended (the typing reports that).
func (s Service) paneError(ctx context.Context, adapter agent.Adapter, session store.Session) (string, error) {
	pane, err := s.ReadPane(ctx, session, sendProbeLines)
	if errors.Is(err, ErrNoLivePane) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read the pane before typing: %w", err)
	}
	if status, reason := adapter.Probe(pane); status == "error" {
		return reason, nil
	}
	return "", nil
}

// replyJournal is the session's adapter as one whose transcript can be marked,
// for a session that has a conversation.
func replyJournal(adapter agent.Adapter, session store.Session) (agent.ReplyJournal, bool) {
	journal, ok := adapter.(agent.ReplyJournal)
	return journal, ok && session.ConversationID != ""
}

// markReplies marks the assistant records the session's transcript holds. The
// mark is zero when there is no conversation yet, or its transcript could not
// be read: RepliedSince then marks it once it can.
func (s Service) markReplies(ctx context.Context, adapter agent.Adapter, session store.Session) agent.ReplyMark {
	journal, ok := replyJournal(adapter, session)
	if !ok {
		return agent.ReplyMark{}
	}
	in := s.sessionTranscriptInput(ctx, adapter, session)
	mark, err := underContext(ctx, func() (agent.ReplyMark, error) { return agent.MarkReplies(journal, in) })
	if err != nil {
		return agent.ReplyMark{}
	}
	return mark
}

// replySearch is one answer of agent.RepliedSince.
type replySearch struct {
	replied bool
	mark    agent.ReplyMark
}

// RepliedSince reports whether the session's transcript holds an assistant
// record it did not hold at boundary. A transcript that cannot be read holds
// none. One that the boundary does not mark is marked in it now.
func (s Service) RepliedSince(ctx context.Context, session store.Session, boundary *TurnBoundary) bool {
	adapter, ok := s.Agents.Lookup(session.Agent)
	if !ok {
		return false
	}
	journal, ok := replyJournal(adapter, session)
	if !ok {
		return false
	}
	in, mark := s.sessionTranscriptInput(ctx, adapter, session), boundary.Replies
	search, err := underContext(ctx, func() (search replySearch, err error) {
		search.replied, search.mark, err = agent.RepliedSince(journal, in, mark)
		return search, err
	})
	if err != nil {
		return false
	}
	boundary.Replies = search.mark
	return search.replied
}
