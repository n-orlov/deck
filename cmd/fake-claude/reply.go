package main

import (
	"time"

	"github.com/google/uuid"
)

// replyPrefix starts every reply the fake gives; the rest is the prompt it
// answers, so a scenario can tell which prompt a reply belongs to.
const replyPrefix = "fake-claude reply to: "

// replyText is the text of the fake's reply to prompt.
func replyText(prompt string) string {
	return replyPrefix + prompt
}

// assistantEntry is one assistant line of a Claude transcript, in the shape the
// real CLI writes: the line's own type, ids and timestamp around an Anthropic
// message whose content is a list of typed blocks.
type assistantEntry struct {
	Type        string           `json:"type"`
	UUID        string           `json:"uuid"`
	ParentUUID  *string          `json:"parentUuid"`
	IsSidechain bool             `json:"isSidechain"`
	SessionID   string           `json:"sessionId"`
	Timestamp   string           `json:"timestamp"`
	Message     assistantMessage `json:"message"`
}

// assistantMessage is the Anthropic message inside an assistant entry.
type assistantMessage struct {
	ID         string         `json:"id"`
	Type       string         `json:"type"`
	Role       string         `json:"role"`
	Model      string         `json:"model"`
	Content    []contentBlock `json:"content"`
	StopReason string         `json:"stop_reason"`
}

// contentBlock is a text block of an assistant message.
type contentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// newAssistantEntry builds the assistant line carrying text for a conversation.
func newAssistantEntry(sessionID, text string) assistantEntry {
	return assistantEntry{
		Type:      "assistant",
		UUID:      uuid.NewString(),
		SessionID: sessionID,
		Timestamp: time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		Message: assistantMessage{
			ID: "msg_" + uuid.NewString(), Type: "message", Role: "assistant", Model: "fake-claude",
			Content:    []contentBlock{{Type: "text", Text: text}},
			StopReason: "end_turn",
		},
	}
}

// recordReply appends the fake's reply to prompt to the conversation's
// transcript, as Claude does once a turn has produced its answer. A fake with no
// conversation records nothing.
func (n *names) recordReply(prompt string) error {
	if n == nil {
		return nil
	}
	return appendJSON(n.path, newAssistantEntry(n.sessionID, replyText(prompt)))
}

// recordInitialReply records the reply to the launch prompt, or holds it for
// the Stop hook command when the fake was asked to (holdReply): the real agent
// writes its reply as the turn produces it, so a scenario that needs a turn
// still unanswered after its prompt hook has it written at the turn's end.
func (n *names) recordInitialReply(prompt string) error {
	if n != nil && n.holdReply {
		n.held = prompt
		return nil
	}
	return n.recordReply(prompt)
}

// releaseReply writes the reply held for the launch prompt, if any.
func (n *names) releaseReply() error {
	if n == nil || n.held == "" {
		return nil
	}
	prompt := n.held
	n.held = ""
	return n.recordReply(prompt)
}
