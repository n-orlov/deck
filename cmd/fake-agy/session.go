package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// conversation is one agy conversation under $HOME/.gemini/antigravity-cli.
type conversation struct {
	brain string
	// id is empty until the first prompt mints it, unless a saved
	// conversation was resumed.
	id string
	// steps is the number of transcript lines written.
	steps int
}

// uuidPattern is the shape of a conversation id.
var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// openConversation resumes the saved conversation id names. agy does not fail
// for an unknown id: it opens an empty conversation, whose own id is minted at
// the first prompt like any new one's.
func openConversation(id, home string) (*conversation, error) {
	if home == "" {
		return nil, errors.New("HOME is not set")
	}
	conv := &conversation{brain: filepath.Join(home, ".gemini", "antigravity-cli", "brain")}
	if !uuidPattern.MatchString(id) {
		return conv, nil
	}
	conv.id = id
	data, err := os.ReadFile(conv.transcriptPath())
	if err != nil {
		conv.id = ""
		return conv, nil
	}
	conv.steps = bytes.Count(data, []byte("\n"))
	return conv, nil
}

// artifactDir is the conversation's directory.
func (c *conversation) artifactDir() string { return filepath.Join(c.brain, c.id) }

// transcriptPath is the conversation's JSONL file.
func (c *conversation) transcriptPath() string {
	return filepath.Join(c.artifactDir(), ".system_generated", "logs", "transcript_full.jsonl")
}

// begin mints the id of a conversation that has none. The result is true when
// it did: the prompt that follows is the conversation's first.
func (c *conversation) begin() bool {
	if c.id != "" {
		return false
	}
	c.id, c.steps = newUUID(), 0
	return true
}

// renew drops the conversation, as /clear does: the next prompt mints a new id.
func (c *conversation) renew() { c.id, c.steps = "", 0 }

// record appends one step to the transcript.
func (c *conversation) record(source, kind string, fields map[string]any) error {
	line := map[string]any{"step_index": c.steps, "source": source, "type": kind, "created_at": stamp()}
	for key, value := range fields {
		line[key] = value
	}
	encoded, err := json.Marshal(line)
	if err != nil {
		return fmt.Errorf("encode transcript step: %w", err)
	}
	path := c.transcriptPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil { //nolint:gosec // G703: the fake creates its own brain directory, under its test HOME
		return fmt.Errorf("create transcript directory: %w", err)
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // G304: inside the brain directory, under a UUID-checked id
	if err != nil {
		return fmt.Errorf("open transcript: %w", err)
	}
	defer func() { _ = file.Close() }() // the write error below is the one that matters
	if _, err := file.Write(append(encoded, '\n')); err != nil {
		return fmt.Errorf("write transcript: %w", err)
	}
	c.steps++
	return nil
}

// recordPrompt records what the user typed, wrapped and followed by the
// metadata agy adds that nobody typed.
func (c *conversation) recordPrompt(text string) error {
	content := "<USER_REQUEST>\n" + text + "\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nfake-agy metadata\n</ADDITIONAL_METADATA>"
	return c.record("USER_EXPLICIT", "USER_INPUT", map[string]any{"content": content})
}

func stamp() string { return time.Now().UTC().Format("2006-01-02T15:04:05Z") }

// newUUID returns a random version 4 UUID.
func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never returns an error on supported platforms
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}
