package hookrecv

import (
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"
)

// cleanToolName is a hook's tool name without its control characters (C0, DEL
// and C1; R518). The name becomes a row's reason, which the footer and the
// event log draw, and it comes from whatever tool the agent has loaded.
func cleanToolName(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)
}

// withCleanToolName is the payload as it is stored, with `tool_name` and agy's
// `toolCall.name` cleaned as cleanToolName does. A payload whose names are
// clean already is returned exactly as it arrived.
func withCleanToolName(raw []byte) []byte {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return raw
	}
	changed := cleanStoredName(fields, "tool_name")
	var call map[string]json.RawMessage
	if json.Unmarshal(fields["toolCall"], &call) == nil && cleanStoredName(call, "name") {
		fields["toolCall"], changed = encodeStored(call, fields["toolCall"]), true
	}
	if !changed {
		return raw
	}
	return encodeStored(fields, raw)
}

// cleanStoredName rewrites the string under key when it holds a control
// character, or bytes that are not UTF-8 (a lone 0x9B is CSI to an 8-bit
// terminal), and reports whether it did.
func cleanStoredName(fields map[string]json.RawMessage, key string) bool {
	var name string
	if json.Unmarshal(fields[key], &name) != nil {
		return false
	}
	clean := cleanToolName(name)
	if clean == name && utf8.Valid(fields[key]) {
		return false
	}
	encoded, err := json.Marshal(clean)
	if err != nil {
		return false
	}
	fields[key] = encoded
	return true
}
