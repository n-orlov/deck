package agent

import (
	"encoding/json"
	"strings"
)

// The tags Antigravity puts around what the user typed in a USER_INPUT step.
const (
	agyUserRequestOpen  = "<USER_REQUEST>"
	agyUserRequestClose = "</USER_REQUEST>"
)

// LastAssistantMessage returns the text of the last assistant message of the
// conversation's transcript (the file TranscriptPaths locates). Antigravity
// writes one JSON object per step with a `type` and usually a `content`. The
// reply is the content of the last PLANNER_RESPONSE step that has any: a step
// of only tool calls has none. A last line the agent has only partly written is
// ignored.
func (a Agy) LastAssistantMessage(in TranscriptInput) (string, error) {
	return lastAssistantLocated(in, a.TranscriptPaths, agyLastAssistantText)
}

// UserText is the user's own text in the content of a transcript's USER_INPUT
// step: what is inside <USER_REQUEST>. The metadata blocks around it were
// typed by nobody, so content without a complete request holds none. Anything
// that shows the user's text from this transcript shows this.
func (Agy) UserText(content string) string {
	_, rest, opened := strings.Cut(content, agyUserRequestOpen)
	// The last closing tag, so that one the user typed stays part of the text.
	end := strings.LastIndex(rest, agyUserRequestClose)
	if !opened || end < 0 {
		return ""
	}
	return strings.TrimSuffix(strings.TrimPrefix(rest[:end], "\n"), "\n")
}

// agyStepLine is the part of a transcript line LastAssistantMessage reads.
type agyStepLine struct {
	Type    string `json:"type"`
	Content string `json:"content"`
}

// agyLastAssistantText scans lines from the end for the last reply. A line
// that is not a complete JSON object is skipped.
func agyLastAssistantText(data []byte, done <-chan struct{}) (string, bool) {
	return scanLinesBackward(data, done, agyLineText)
}

// agyLineText is the reply text of one transcript line, when it is a
// PLANNER_RESPONSE that has any.
func agyLineText(line string) (string, bool) {
	var step agyStepLine
	if json.Unmarshal([]byte(line), &step) != nil || step.Type != "PLANNER_RESPONSE" {
		return "", false
	}
	return step.Content, strings.TrimSpace(step.Content) != ""
}
