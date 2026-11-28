package service

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/store"
)

// ErrNoTranscriptReader reports that the session's agent has no adapter able to
// read its transcript, so there is no last assistant message to return.
var ErrNoTranscriptReader = errors.New("this agent's adapter cannot read a transcript")

// LastAssistantMessage returns the last assistant message of the session's
// conversation, read from the agent's own transcript through its adapter. The
// transcript is located from the user's home, the session's working directory,
// its conversation and the environment keys the adapter names, resolved the way
// the `e` editor shows them. It reads only: no row, event or log line is
// written. The error wraps agent.ErrNoTranscript or agent.ErrNoAssistantMessage
// (or is ErrNoTranscriptReader) so a caller can say which.
func (s Service) LastAssistantMessage(ctx context.Context, session store.Session) (string, error) {
	adapter, ok := s.Agents.Lookup(session.Agent)
	if !ok {
		return "", fmt.Errorf("no adapter for agent %q", session.Agent)
	}
	reader, ok := adapter.(agent.TranscriptReader)
	if !ok {
		return "", fmt.Errorf("%w (%s)", ErrNoTranscriptReader, session.Agent)
	}
	if session.ConversationID == "" {
		return "", agent.ErrNoTranscript
	}
	home, _ := os.UserHomeDir()
	return reader.LastAssistantMessage(agent.TranscriptInput{
		Home:           home,
		CWD:            session.CWD,
		ConversationID: session.ConversationID,
		Env:            s.probeEnv(ctx, adapter.Capabilities().TranscriptEnvKeys, session),
	})
}
