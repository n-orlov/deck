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

// recordInitialTurn records the prompt a launch carried on its argv and the
// fake's reply to it, right at launch as the real agent writes them as the turn
// runs. A launch with no prompt records nothing.
func recordInitialTurn(message string, sessionNames *names) error {
	if message == "" || sessionNames == nil {
		return nil
	}
	if err := sessionNames.recordPrompt(message); err != nil {
		return err
	}
	return sessionNames.recordInitialReply(message)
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
	if commands["UserPromptSubmit"] != "" {
		payload := map[string]any{"prompt": prompt}
		if sessionNames != nil {
			payload["session_id"] = sessionNames.sessionID
		}
		sessionNames.annotate("UserPromptSubmit", payload)
		if err := fireHook(stdout, stderr, commands, "UserPromptSubmit", payload); err != nil {
			return err
		}
	}
	return sessionNames.recordReply(prompt)
}

// Bracketed-paste markers, as an agent that asked for bracketed paste reads
// them off its input.
const (
	pasteStartMarker = "\x1b[200~"
	pasteEndMarker   = "\x1b[201~"
)

// extraSubmitMarker is what the transcript records for an Enter typed straight
// after a pasted prompt was submitted: a second submit keystroke the paste did
// not need. A scenario that expects exactly one submit sees it as a prompt.
const extraSubmitMarker = "<extra submit>"

// pasteDecoder turns the lines the pane's tty hands the fake into the lines an
// agent reading a bracketed paste would act on: the lines between the markers,
// newlines kept, are one line (one prompt), submitted by the Enter that follows
// the end marker.
type pasteDecoder struct {
	inPaste bool
	text    []string
	// pasted: the previous line acted on was a pasted prompt.
	pasted bool
}

// pasteLine is what the decoder made of one input line.
type pasteLine struct {
	text string
	// pending: a paste is still being read, so there is nothing to act on yet.
	pending bool
	// extraSubmit: an empty Enter straight after a pasted prompt was submitted.
	extraSubmit bool
}

func (d *pasteDecoder) line(text string) pasteLine {
	previouslyPasted := d.pasted
	d.pasted = false
	if !d.inPaste {
		rest, started := strings.CutPrefix(text, pasteStartMarker)
		if !started {
			return pasteLine{text: text, extraSubmit: previouslyPasted && strings.TrimSpace(text) == ""}
		}
		d.inPaste, d.text, text = true, nil, rest
	}
	before, _, ended := strings.Cut(text, pasteEndMarker)
	d.text = append(d.text, before)
	if !ended {
		return pasteLine{pending: true}
	}
	d.inPaste, d.pasted = false, true
	return pasteLine{text: strings.Join(d.text, "\n")}
}
