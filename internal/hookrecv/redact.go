package hookrecv

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// promptKey is the payload field that carries the text a user (or `-ctl`)
// submitted as a prompt: Claude's and Codex's UserPromptSubmit and Copilot's
// userPromptSubmitted both name it so.
const promptKey = "prompt"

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
	value, ok := fields[promptKey]
	var text string
	if !ok || json.Unmarshal(value, &text) != nil {
		return raw
	}
	placeholder, err := json.Marshal(fmt.Sprintf("[prompt withheld: %d bytes]", len(text)))
	if err != nil {
		return raw
	}
	fields[promptKey] = placeholder
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if encoder.Encode(fields) != nil {
		return raw
	}
	return bytes.TrimRight(out.Bytes(), "\n")
}
