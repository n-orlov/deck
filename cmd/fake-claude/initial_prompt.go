package main

import (
	"fmt"
	"io"
	"strings"
)

// fireInitialPrompt plays the first prompt a launch carried on its argv (the
// trailing prompt, R433) the way the `hook` pane command plays a typed one: the
// held launch name is written, then UserPromptSubmit fires with the prompt text
// and the conversation id. A launch whose --settings injected no
// UserPromptSubmit hook has nothing to fire.
func fireInitialPrompt(options options, stdout, stderr io.Writer, sessionNames *names) error {
	if options.message == "" {
		return nil
	}
	commands, err := hookCommands(options.settings)
	if err != nil {
		return fmt.Errorf("decode hook settings: %w", err)
	}
	if commands["UserPromptSubmit"] == "" {
		return nil
	}
	if err := sessionNames.flush(); err != nil {
		return err
	}
	payload := map[string]any{"prompt": options.message}
	if id := options.conversationID(); id != "" {
		payload["session_id"] = id
	}
	sessionNames.annotate("UserPromptSubmit", payload)
	return fireHook(stdout, stderr, commands, "UserPromptSubmit", payload)
}

// submitTypedPrompt plays a prompt typed into the pane the way the real agent
// takes one on submit: the transcript records it and UserPromptSubmit fires
// with the prompt text and the conversation id, when the launch's --settings
// injected that hook. A blank line is not a prompt.
func submitTypedPrompt(stdout, stderr io.Writer, commands map[string]string, sessionNames *names, prompt string) error {
	if strings.TrimSpace(prompt) == "" {
		return nil
	}
	if err := sessionNames.recordPrompt(prompt); err != nil {
		return err
	}
	if commands["UserPromptSubmit"] == "" {
		return nil
	}
	payload := map[string]any{"prompt": prompt}
	if sessionNames != nil {
		payload["session_id"] = sessionNames.sessionID
	}
	sessionNames.annotate("UserPromptSubmit", payload)
	return fireHook(stdout, stderr, commands, "UserPromptSubmit", payload)
}
