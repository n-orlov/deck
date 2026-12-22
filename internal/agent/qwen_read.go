package agent

import (
	"encoding/json"
	"strings"
)

// LastAssistantMessage returns the text of the last assistant message of the
// conversation's transcript (the file TranscriptPaths locates). Qwen writes one
// JSON object per line with a `type` of `user`, `assistant` or `system` and a
// `message` of typed parts. The reply is the text parts of the last `assistant`
// line that has any: a part marked `thought` is reasoning, a part without text
// is a tool call, and a `system` line is context Qwen injected. A last line the
// agent has only partly written is ignored.
func (q Qwen) LastAssistantMessage(in TranscriptInput) (string, error) {
	return lastAssistantLocated(in, q.TranscriptPaths, qwenLastAssistantText)
}

// qwenEntryLine is the part of a transcript line LastAssistantMessage reads.
type qwenEntryLine struct {
	Type    string `json:"type"`
	Message struct {
		Parts []qwenPart `json:"parts"`
	} `json:"message"`
}

// qwenPart is one part of a message.
type qwenPart struct {
	Text    string `json:"text"`
	Thought bool   `json:"thought"`
}

// qwenLastAssistantText scans lines from the end for the last assistant message
// with text. A line that is not a complete JSON object is skipped.
func qwenLastAssistantText(data []byte, done <-chan struct{}) (string, bool) {
	return scanLinesBackward(data, done, qwenLineText)
}

// qwenLineText is the reply text of one transcript line, when it is an
// assistant message that has any, one part per line.
func qwenLineText(line string) (string, bool) {
	var entry qwenEntryLine
	if json.Unmarshal([]byte(line), &entry) != nil || entry.Type != "assistant" {
		return "", false
	}
	var texts []string
	for _, part := range entry.Message.Parts {
		if !part.Thought && strings.TrimSpace(part.Text) != "" {
			texts = append(texts, part.Text)
		}
	}
	return strings.Join(texts, "\n"), len(texts) > 0
}
