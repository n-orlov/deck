package agent

import (
	"encoding/json"
	"strings"
)

// claudeReadWindows are the tail sizes LastAssistantMessage reads, smallest
// first: a final reply is normally at the very end, but a turn that ran many
// tools can put it behind a lot of tool output, so the window grows until it
// holds an assistant message or the whole file.
var claudeReadWindows = []int64{claudeTailBytes, 8 << 20, 64 << 20}

// LastAssistantMessage returns the text of the last assistant entry of the
// conversation's transcript (the same file ReadName reads) that carries any:
// an assistant entry made only of tool calls or thinking is not a message.
// Entries of a sub-agent (isSidechain) are not the conversation's own reply.
func (Claude) LastAssistantMessage(in TranscriptInput) (string, error) {
	path := claudeNamePath(NameProbeInput{Home: in.Home, CWD: in.CWD, ConversationID: in.ConversationID, Env: in.Env})
	if path == "" {
		return "", ErrNoTranscript
	}
	for _, window := range claudeReadWindows {
		tail, whole, ok := claudeReadTailBytes(path, window)
		if !ok {
			return "", ErrNoTranscript
		}
		if text, found := claudeLastAssistantText(tail); found {
			return text, nil
		}
		if whole {
			break
		}
	}
	return "", ErrNoAssistantMessage
}

// claudeEntry is the part of a transcript line LastAssistantMessage reads.
type claudeEntry struct {
	Type        string          `json:"type"`
	IsSidechain bool            `json:"isSidechain"`
	Message     json.RawMessage `json:"message"`
}

// claudeAssistantBody is an assistant entry's message: its content is a list of
// typed blocks (a plain string is accepted too).
type claudeAssistantBody struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

// claudeBlock is one content block.
type claudeBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// claudeLastAssistantText scans lines from the end for the last assistant
// entry with text. A line that is not a complete JSON object is skipped.
func claudeLastAssistantText(data []byte) (string, bool) {
	lines := strings.Split(string(data), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if text, ok := claudeEntryText(lines[i]); ok {
			return text, true
		}
	}
	return "", false
}

// claudeEntryText is the text of one transcript line, when it is an assistant
// entry of the main conversation that has any.
func claudeEntryText(line string) (string, bool) {
	var entry claudeEntry
	if json.Unmarshal([]byte(line), &entry) != nil || entry.Type != "assistant" || entry.IsSidechain {
		return "", false
	}
	var body claudeAssistantBody
	if json.Unmarshal(entry.Message, &body) != nil || (body.Role != "" && body.Role != "assistant") {
		return "", false
	}
	text := claudeContentText(body.Content)
	return text, strings.TrimSpace(text) != ""
}

// claudeContentText joins the text blocks of content (or content itself when it
// is a string), one per line.
func claudeContentText(content json.RawMessage) string {
	var plain string
	if json.Unmarshal(content, &plain) == nil {
		return plain
	}
	var blocks []claudeBlock
	if json.Unmarshal(content, &blocks) != nil {
		return ""
	}
	var texts []string
	for _, block := range blocks {
		if block.Type == "text" && strings.TrimSpace(block.Text) != "" {
			texts = append(texts, block.Text)
		}
	}
	return strings.Join(texts, "\n")
}
