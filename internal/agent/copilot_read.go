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
	for _, window := range claudeReadWindows {
		tail, whole, ok := claudeReadTailBytes(path, window)
		if !ok {
			return "", ErrNoTranscript
		}
		if text, found := copilotLastAssistantText(tail); found {
			return text, nil
		}
		if whole {
			break
		}
	}
	return "", ErrNoAssistantMessage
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
func copilotLastAssistantText(data []byte) (string, bool) {
	lines := strings.Split(string(data), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		var event copilotEventLine
		if json.Unmarshal([]byte(lines[i]), &event) != nil {
			continue
		}
		if event.Type == "assistant.message" && event.Data.ParentToolCallID == "" && strings.TrimSpace(event.Data.Content) != "" {
			return event.Data.Content, true
		}
	}
	return "", false
}
