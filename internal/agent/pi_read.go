package agent

import (
	"encoding/json"
	"strings"
)

// LastAssistantMessage returns the text of the last assistant message of the
// conversation's session jsonl (the file TranscriptPaths locates). Pi writes
// each message as a `message` entry whose `message.role` is `user`,
// `assistant` or `toolResult`; an assistant message's `content` is a list of
// typed blocks, of which the `text` blocks are the reply (`thinking` and
// `toolCall` blocks are not). An assistant message with no text, such as one
// that only calls tools or that ended in an error, is not the conversation's
// answer. A last line the agent has only partly written is ignored.
func (p Pi) LastAssistantMessage(in TranscriptInput) (string, error) {
	path, ok := p.TranscriptPaths(in)
	if !ok {
		return "", ErrNoTranscript
	}
	for _, window := range claudeReadWindows {
		tail, whole, ok := claudeReadTailBytes(path, window)
		if !ok {
			return "", ErrNoTranscript
		}
		if text, found := piLastAssistantText(tail); found {
			return text, nil
		}
		if whole {
			break
		}
	}
	return "", ErrNoAssistantMessage
}

// piEntryLine is the part of a session jsonl line LastAssistantMessage reads.
type piEntryLine struct {
	Type    string `json:"type"`
	Message struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// piLastAssistantText scans lines from the end for the last assistant message
// with text. A line that is not a complete JSON object is skipped.
func piLastAssistantText(data []byte) (string, bool) {
	lines := strings.Split(string(data), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		var entry piEntryLine
		if json.Unmarshal([]byte(lines[i]), &entry) != nil || entry.Type != "message" || entry.Message.Role != "assistant" {
			continue
		}
		if text := claudeContentText(entry.Message.Content); strings.TrimSpace(text) != "" {
			return text, true
		}
	}
	return "", false
}
