package hookrecv

import "encoding/json"

// qwenPermissionNotification is the one Qwen Notification type that is a
// status. idle_prompt also fires in the middle of a turn.
const qwenPermissionNotification = "permission_prompt"

// forQwen applies the rules of Qwen Code's hooks that differ from the shared
// Mappings table (R491, SPEC §8.5) to a hook resolved to a qwen row. It returns
// the mapping to apply and the statuses the write is limited to (nil: any), and
// brings result up to date.
func forQwen(p payload, mapping Mapping, result *Result) (Mapping, []string) {
	reason := payloadReason(p, mapping)
	var allowedFrom []string
	inSession := false
	switch p.EventName {
	case "Notification":
		if p.Notification != qwenPermissionNotification {
			mapping.Status = ""
		}
	case "PostToolUse":
		// Only an approved dialog is news: the waiting row is running again.
		mapping.Status, allowedFrom = "running", []string{"waiting"}
	case "StopFailure":
		reason = errorText(p.Error)
	case "SessionEnd":
		// /clear ends one conversation inside a pane that lives on; every
		// other reason is the process going away.
		if p.EndReason == "clear" {
			allowedFrom, inSession = noCurrentStatusMatches, true
		}
	}
	result.Status, result.Reason, result.InSession = mapping.Status, cleanToolName(reason), inSession
	return mapping, allowedFrom
}

// errorText is the `error` of a payload when it is a string, else "".
func errorText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) != nil {
		return ""
	}
	return text
}
