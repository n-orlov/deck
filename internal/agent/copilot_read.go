package agent

import (
	"encoding/json"
	"strings"
)

// LastAssistantMessage returns the text of the last assistant message of the
// conversation's events.jsonl (the file TranscriptPaths locates). Copilot writes
// each model response as an `assistant.message` event whose data carries the
// reply as `content`; a response that only asks for tools has an empty
// `content` and `toolRequests`, and a sub-agent's response carries a
// `parentToolCallId`. Neither is the conversation's answer. A last line the
// agent has only partly written is ignored.
func (c Copilot) LastAssistantMessage(in TranscriptInput) (string, error) {
	path, ok := c.TranscriptPaths(in)
	if !ok {
		return "", ErrNoTranscript
	}
	return lastAssistantFromTail(path, in.Done, copilotLastAssistantText)
}

// copilotEventLine is the part of an events.jsonl line LastAssistantMessage reads.
type copilotEventLine struct {
	Type string `json:"type"`
	Data struct {
		Content          string `json:"content"`
		ParentToolCallID string `json:"parentToolCallId"`
	} `json:"data"`
}

// copilotLastAssistantText scans lines from the end for the last assistant
// message with text. A line that is not a complete JSON object is skipped.
func copilotLastAssistantText(data []byte, done <-chan struct{}) (string, bool) {
	return scanLinesBackward(data, done, copilotLineText)
}

// copilotLineText is the content of one event line, when it is an assistant
// message of the main conversation that has any.
func copilotLineText(line string) (string, bool) {
	var event copilotEventLine
	if json.Unmarshal([]byte(line), &event) != nil {
		return "", false
	}
	if event.Type == "assistant.message" && event.Data.ParentToolCallID == "" && strings.TrimSpace(event.Data.Content) != "" {
		return event.Data.Content, true
	}
	return "", false
}
