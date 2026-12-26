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

// storedPayload is what the events table holds of the hook p decoded from raw.
// PostToolUse is Qwen's and Antigravity's alone (see Mappings, agyMappings).
func storedPayload(p payload, raw []byte) []byte {
	raw = withoutPromptText(raw)
	if p.EventName == "PostToolUse" {
		raw = withoutToolContent(raw)
	}
	return withCleanToolName(raw)
}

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
	return encodeStored(fields, raw)
}

// toolKeys are the top-level fields of a tool hook that carry what the tool was
// given and what it answered: Qwen's `tool_input` and `tool_response`, and
// Antigravity's `result` (its arguments are `toolCall.args`).
var toolKeys = []string{"tool_input", "tool_response", "result"}

// withoutToolContent is the payload of a Qwen or Antigravity PostToolUse as it
// is stored: each tool input and output is replaced by a placeholder that
// records only its length (SPEC §8.5, §8.6). The tool's name is kept.
func withoutToolContent(raw []byte) []byte {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return raw
	}
	for _, key := range toolKeys {
		withholdValue(fields, key)
	}
	var call map[string]json.RawMessage
	if json.Unmarshal(fields["toolCall"], &call) == nil && call != nil {
		withholdValue(call, "args")
		fields["toolCall"] = encodeStored(call, fields["toolCall"])
	}
	return encodeStored(fields, raw)
}

// withholdValue replaces the value of a field that is present, whatever it is.
func withholdValue(fields map[string]json.RawMessage, key string) {
	if value, ok := fields[key]; ok {
		fields[key] = json.RawMessage(fmt.Sprintf(`"[tool data withheld: %d bytes]"`, len(value)))
	}
}

// encodeStored is fields as one JSON object with no HTML escaping, or raw when
// they cannot be encoded.
func encodeStored(fields map[string]json.RawMessage, raw []byte) []byte {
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
