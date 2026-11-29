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
	return lastAssistantFromTail(path, in.Done, piLastAssistantText)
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
func piLastAssistantText(data []byte, done <-chan struct{}) (string, bool) {
	return scanLinesBackward(data, done, piLineText)
}

// piLineText is the text of one entry line, when it is an assistant message
// that has any.
func piLineText(line string) (string, bool) {
	var entry piEntryLine
	if json.Unmarshal([]byte(line), &entry) != nil || entry.Type != "message" || entry.Message.Role != "assistant" {
		return "", false
	}
	text := claudeContentText(entry.Message.Content)
	return text, strings.TrimSpace(text) != ""
}
