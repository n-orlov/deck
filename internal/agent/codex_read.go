package agent

import (
	"encoding/json"
	"strings"
)

// LastAssistantMessage returns the text of the last assistant message of the
// conversation's rollout (the file TranscriptPaths locates). Codex writes each
// reply twice: as a `response_item` line whose payload is an assistant
// `message` of `output_text` blocks, and as an `event_msg` line of type
// `agent_message`; the last of either is the answer. Reasoning, tool calls and
// their outputs are other payload types and are never a message, and a last
// line the agent has only partly written is ignored.
func (c Codex) LastAssistantMessage(in TranscriptInput) (string, error) {
	path, ok := c.TranscriptPaths(in)
	if !ok {
		return "", ErrNoTranscript
	}
	for _, window := range claudeReadWindows {
		tail, whole, ok := claudeReadTailBytes(path, window)
		if !ok {
			return "", ErrNoTranscript
		}
		if text, found := codexLastAssistantText(tail); found {
			return text, nil
		}
		if whole {
			break
		}
	}
	return "", ErrNoAssistantMessage
}

// codexRolloutLine is the part of a rollout line LastAssistantMessage reads.
type codexRolloutLine struct {
	Type    string `json:"type"`
	Payload struct {
		Type    string       `json:"type"`
		Role    string       `json:"role"`
		Message string       `json:"message"`
		Content []codexBlock `json:"content"`
	} `json:"payload"`
}

// codexBlock is one content block of a response item.
type codexBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// codexLastAssistantText scans lines from the end for the last assistant
// message with text. A line that is not a complete JSON object is skipped.
func codexLastAssistantText(data []byte) (string, bool) {
	lines := strings.Split(string(data), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if text, ok := codexLineText(lines[i]); ok {
			return text, true
		}
	}
	return "", false
}

// codexLineText is the text of one rollout line, when it is an assistant
// message that has any.
func codexLineText(line string) (string, bool) {
	var entry codexRolloutLine
	if json.Unmarshal([]byte(line), &entry) != nil {
		return "", false
	}
	var text string
	switch {
	case entry.Type == "event_msg" && entry.Payload.Type == "agent_message":
		text = entry.Payload.Message
	case entry.Type == "response_item" && entry.Payload.Type == "message" && entry.Payload.Role == "assistant":
		text = codexBlocksText(entry.Payload.Content)
	}
	return text, strings.TrimSpace(text) != ""
}

// codexBlocksText joins the output_text blocks, one per line.
func codexBlocksText(blocks []codexBlock) string {
	var texts []string
	for _, block := range blocks {
		if block.Type == "output_text" && strings.TrimSpace(block.Text) != "" {
			texts = append(texts, block.Text)
		}
	}
	return strings.Join(texts, "\n")
}
