package agent

import "errors"

// ErrNoTranscript reports that an adapter could not locate, or could not read,
// the conversation's transcript.
var ErrNoTranscript = errors.New("no transcript found for the conversation")

// ErrNoAssistantMessage reports that the transcript exists but holds no
// assistant message yet.
var ErrNoAssistantMessage = errors.New("the transcript holds no assistant message yet")

// TranscriptReader is the optional interface of an adapter that can read the
// last assistant message out of its agent's own transcript. LastAssistantMessage
// returns ErrNoTranscript when the transcript cannot be located or read and
// ErrNoAssistantMessage when it holds no assistant message yet; a trailing line
// the agent has only partly written is ignored.
type TranscriptReader interface {
	LastAssistantMessage(in TranscriptInput) (string, error)
}
