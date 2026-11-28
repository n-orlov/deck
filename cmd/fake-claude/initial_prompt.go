package main

import (
	"fmt"
	"io"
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
