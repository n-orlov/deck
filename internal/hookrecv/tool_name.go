package hookrecv

import (
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"
)

// reasonKeys are the top-level payload fields besides `tool_name` whose value
// becomes a stored reason (R529). `error` is Qwen's text; the object another
// harness sends under that key is left as it is.
var reasonKeys = []string{"source", "notification_type", "error_type", "reason", "stopReason", "error"}

// cleanToolName is a hook's tool name, or another value that becomes a row's
// reason, without its control characters (C0, DEL and C1; R518, R529). The
// footer and the event log draw the reason, and its text is the agent's or a
// tool's, not deck's. What a hook means is decided before this.
func cleanToolName(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)
}

// withCleanNames is the payload as it is stored, with `tool_name`, agy's
// `toolCall.name` and the reasonKeys cleaned as cleanToolName does. A payload
// whose values are clean already is returned exactly as it arrived.
func withCleanNames(raw []byte) []byte {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return raw
	}
	changed := cleanStoredName(fields, "tool_name")
	for _, key := range reasonKeys {
		changed = cleanStoredName(fields, key) || changed
	}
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
