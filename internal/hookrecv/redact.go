package hookrecv

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// promptKeys are the payload fields that carry the text a user (or `-ctl`)
// submitted as a prompt: `prompt` in Claude's and Codex's UserPromptSubmit and
// Copilot's userPromptSubmitted, `prompt` and `submitted_prompt` in Qwen's,
// and `lastUserInput`, which every Antigravity payload carries.
var promptKeys = []string{"prompt", "submitted_prompt", "lastUserInput"}

// withoutPromptText is the payload as it is stored in the events table: the
// prompt text of a prompt hook is replaced by a placeholder that records only
// its length, so no message deck delivered to a session is ever kept in
// state.db (SPEC §3.4). Every other field, and a payload with no prompt, is
// stored exactly as it arrived.
func withoutPromptText(raw []byte) []byte {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return raw
	}
	withheld := false
	for _, key := range promptKeys {
		if placeholder, ok := promptPlaceholder(fields[key]); ok {
			fields[key], withheld = placeholder, true
		}
	}
	if !withheld {
		return raw
	}
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if encoder.Encode(fields) != nil {
		return raw
	}
	return bytes.TrimRight(out.Bytes(), "\n")
}

// promptPlaceholder is what a prompt field's value is stored as: the length of
// its text. ok is false for an absent field or one that is not a string.
func promptPlaceholder(value json.RawMessage) (json.RawMessage, bool) {
	var text *string
	if json.Unmarshal(value, &text) != nil || text == nil {
		return nil, false
	}
	placeholder, err := json.Marshal(fmt.Sprintf("[prompt withheld: %d bytes]", len(*text)))
	return placeholder, err == nil
}
