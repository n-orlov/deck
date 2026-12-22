package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// session is one conversation under Qwen's runtime root.
type session struct {
	id    string
	cwd   string
	chats string
	// source is the SessionStart source: "startup" or "resume".
	source string
}

var slugPattern = regexp.MustCompile(`[^a-zA-Z0-9]`)

// qwenRoot is $QWEN_RUNTIME_DIR, else $QWEN_HOME, else $HOME/.qwen.
func qwenRoot(getenv func(string) string) string {
	for _, key := range []string{"QWEN_RUNTIME_DIR", "QWEN_HOME"} {
		if root := getenv(key); root != "" {
			return root
		}
	}
	if home := getenv("HOME"); home != "" {
		return filepath.Join(home, ".qwen")
	}
	return ""
}

// openSession applies Qwen's launch rules. A conversation is saved when its
// transcript exists: --session-id refuses a saved id, --resume an unsaved one.
// The second result is the text of such a refusal.
func openSession(opts options, getenv func(string) string, cwd string) (*session, string, error) {
	root := qwenRoot(getenv)
	if root == "" {
		return nil, "", errors.New("none of QWEN_RUNTIME_DIR, QWEN_HOME and HOME is set")
	}
	sess := &session{id: opts.sessionID, cwd: cwd, source: "startup",
		chats: filepath.Join(root, "projects", slugPattern.ReplaceAllString(cwd, "-"), "chats")}
	switch {
	case opts.resume != "":
		sess.id, sess.source = opts.resume, "resume"
		if !uuidPattern.MatchString(sess.id) || !sess.saved() {
			return nil, fmt.Sprintf("No saved session found with ID %s. Run `qwen --resume` without an ID to choose from existing sessions.", sess.id), nil
		}
	case sess.id == "":
		sess.id = newUUID()
	case sess.saved():
		return nil, fmt.Sprintf("Error: Session Id %s already exists.", sess.id), nil
	}
	return sess, "", sess.announce()
}

// transcriptPath is the conversation's JSONL file.
func (s *session) transcriptPath() string { return filepath.Join(s.chats, s.id+".jsonl") }

func (s *session) saved() bool {
	_, err := os.Stat(s.transcriptPath())
	return err == nil
}

// announce writes <id>.runtime.json, which exists from launch and proves
// nothing about a saved conversation.
func (s *session) announce() error {
	if err := os.MkdirAll(s.chats, 0o700); err != nil { //nolint:gosec // G703: the fake creates its own runtime root, named by its environment
		return fmt.Errorf("create chats directory: %w", err)
	}
	encoded, _ := json.Marshal(map[string]any{"sessionId": s.id, "workDir": s.cwd}) // strings always encode
	path := filepath.Join(s.chats, s.id+".runtime.json")
	if err := os.WriteFile(path, encoded, 0o600); err != nil { //nolint:gosec // G703: the fake writes inside the chats directory, under a UUID-checked id
		return fmt.Errorf("write runtime file: %w", err)
	}
	return nil
}

// renew gives the process a new conversation, as /clear does.
func (s *session) renew() error {
	s.id = newUUID()
	return s.announce()
}

// payload is the part every hook payload shares.
func (s *session) payload(event, mode string) map[string]any {
	return map[string]any{
		"session_id": s.id, "transcript_path": s.transcriptPath(), "cwd": s.cwd,
		"hook_event_name": event, "timestamp": stamp(), "permission_mode": mode,
	}
}

func stamp() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000Z") }

// recordPrompt appends what the user typed; the file appears with the first.
func (s *session) recordPrompt(text string) error {
	return s.record(s.line("user", "user", map[string]any{"text": text}))
}

// recordReply appends the assistant's reasoning and reply, then the injected
// context Qwen writes as a system line after them.
func (s *session) recordReply(text string) error {
	return s.record(
		s.line("assistant", "model", map[string]any{"text": "fake-qwen reasoning", "thought": true}, map[string]any{"text": text}),
		s.line("system", "user", map[string]any{"text": "fake-qwen injected context"}),
	)
}

func (s *session) line(kind, role string, parts ...map[string]any) map[string]any {
	return map[string]any{
		"type": kind, "timestamp": stamp(), "sessionId": s.id,
		"message": map[string]any{"role": role, "parts": parts},
	}
}

// record appends one JSON line each to the transcript.
func (s *session) record(lines ...map[string]any) error {
	file, err := os.OpenFile(s.transcriptPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // G304: inside the chats directory, under a UUID-checked id
	if err != nil {
		return fmt.Errorf("open transcript: %w", err)
	}
	defer func() { _ = file.Close() }() // the write error below is the one that matters
	encoder := json.NewEncoder(file)
	for _, line := range lines {
		if err := encoder.Encode(line); err != nil {
			return fmt.Errorf("write transcript: %w", err)
		}
	}
	return nil
}

// newUUID returns a random version 4 UUID.
func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never returns an error on supported platforms
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}
