package main

import (
	"time"

	"github.com/google/uuid"
)

// replyPrefix starts every reply the fake gives; the rest is the prompt it
// answers, so a scenario can tell which prompt a reply belongs to.
const replyPrefix = "fake-pi reply to: "

// replyText is the text of the fake's reply to prompt.
func replyText(prompt string) string {
	return replyPrefix + prompt
}

// assistantEntry is one assistant line of a Pi session jsonl, in the shape the
// real CLI writes: a `message` entry whose message has the role `assistant`
// and a list of typed content blocks.
type assistantEntry struct {
	Type      string           `json:"type"`
	ID        string           `json:"id"`
	ParentID  *string          `json:"parentId"`
	Timestamp string           `json:"timestamp"`
	Message   assistantMessage `json:"message"`
}

// assistantMessage is the message inside an assistant entry.
type assistantMessage struct {
	Role       string         `json:"role"`
	Content    []contentBlock `json:"content"`
	API        string         `json:"api"`
	Provider   string         `json:"provider"`
	Model      string         `json:"model"`
	Usage      messageUsage   `json:"usage"`
	StopReason string         `json:"stopReason"`
	Timestamp  int64          `json:"timestamp"`
}

// contentBlock is a text block of an assistant message.
type contentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// messageUsage is the token accounting Pi records on an assistant message.
type messageUsage struct {
	Input       int `json:"input"`
	Output      int `json:"output"`
	CacheRead   int `json:"cacheRead"`
	CacheWrite  int `json:"cacheWrite"`
	TotalTokens int `json:"totalTokens"`
}

// newAssistantEntry builds the assistant line carrying text.
func newAssistantEntry(text string, now time.Time) assistantEntry {
	return assistantEntry{
		Type:      "message",
		ID:        uuid.NewString()[:8],
		Timestamp: now.UTC().Format("2006-01-02T15:04:05.000Z"),
		Message: assistantMessage{
			Role:       "assistant",
			Content:    []contentBlock{{Type: "text", Text: text}},
			API:        "fake-pi",
			Provider:   "fake-pi",
			Model:      "fake-pi",
			StopReason: "stop",
			Timestamp:  now.UnixMilli(),
		},
	}
}

// appendReply appends the fake's reply to prompt to the transcript at path, as
// Pi does once a turn has produced its answer.
func appendReply(path, prompt string) error {
	return appendJSON(path, newAssistantEntry(replyText(prompt), time.Now()))
}
