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
	if err := ctx.Err(); err != nil {
		return "", err
	}
	home, _ := os.UserHomeDir()
	in := agent.TranscriptInput{
		Home:           home,
		CWD:            session.CWD,
		ConversationID: session.ConversationID,
		Env:            s.probeEnv(ctx, adapter.Capabilities().TranscriptEnvKeys, session),
		Done:           ctx.Done(),
	}
	return readTranscriptUnder(ctx, reader, in)
}

// transcriptRead is what one adapter read returned.
type transcriptRead struct {
	text string
	err  error
}

// readTranscriptUnder runs the adapter's read (its lookup, file read and parse)
// under ctx: the read itself stops at ctx.Done (TranscriptInput.Done), and the
// caller is released at that moment even when a file operation is stuck, with
// ctx's error. A read that finishes after ctx ended is never returned.
func readTranscriptUnder(ctx context.Context, reader agent.TranscriptReader, in agent.TranscriptInput) (string, error) {
	result := make(chan transcriptRead, 1)
	go func() {
		text, err := reader.LastAssistantMessage(in)
		result <- transcriptRead{text, err}
	}()
	select {
	case r := <-result:
		if err := ctx.Err(); err != nil {
			return "", err
		}
		return r.text, r.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}
