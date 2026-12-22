package hookrecv

import "encoding/json"

// agyKinds restricts Antigravity's events to agy rows.
var agyKinds = []string{"agy"}

// agyMappings is the hook table of Antigravity CLI (R496, SPEC §8.6), keyed by
// the payload's hookEventName. SessionStart carries no status: it only names
// the conversation. PreInvocation fires at every model call of a turn, the
// first being the one the prompt started.
var agyMappings = map[string]Mapping{
	"SessionStart":  {Kind: "session_start", Agents: agyKinds},
	"PreInvocation": {Status: "running", Kind: "user_prompt_submitted", Agents: agyKinds},
	"PostToolUse":   {Status: "running", Kind: "post_tool_use", ReasonField: "tool_name", Agents: agyKinds},
	"Stop":          {Status: "idle", Kind: "stop", Agents: agyKinds},
}

// isAgy reports a payload that names its event in Antigravity's key only.
func (p payload) isAgy() bool { return p.EventName == "" && p.AgyEventName != "" }

// decodeAgy reads p as Antigravity's camelCase payload.
func decodeAgy(p payload) (payload, Mapping, error) {
	p.agy = true
	p.EventName = p.AgyEventName
	p.ConversationID = p.AgyConversationID
	p.ToolName = agyToolName(p.AgyToolCall)
	mapping, ok := agyMappings[p.EventName]
	if !ok {
		return payload{}, Mapping{}, unsupportedEvent(p.EventName)
	}
	return p, mapping, nil
}

// agyToolName is the name of a payload's toolCall, "" when it has none.
func agyToolName(raw json.RawMessage) string {
	var call struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(raw, &call) != nil {
		return ""
	}
	return call.Name
}

// agySubAgent reports a payload of a sub-agent's conversation: it names a root
// conversation other than its own. Such a payload changes nothing.
func (p payload) agySubAgent() bool {
	return p.agy && p.AgyRootID != "" && p.ConversationID != p.AgyRootID
}

// agyToolDone reports a PostToolUse of agy: on a running row it changes no
// status, yet says the agent is still working, so a pane sample older than it
// must not show a dialog that has since been answered (R498).
func (p payload) agyToolDone() bool { return p.agy && p.EventName == "PostToolUse" }

// agyAllowedFrom limits PostToolUse, which fires after every tool, to the one
// row it is news for: a waiting row, whose dialog was just answered.
func agyAllowedFrom(p payload) []string {
	if p.agyToolDone() {
		return []string{"waiting"}
	}
	return nil
}
