package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// Bracketed-paste markers, as an agent that asked for bracketed paste reads
// them off its input.
const (
	pasteStartMarker = "\x1b[200~"
	pasteEndMarker   = "\x1b[201~"
)

// pasteDecoder turns the lines of one bracketed paste into one draft, newlines
// kept, submitted by the Enter that follows the end marker.
type pasteDecoder struct {
	inPaste bool
	text    []string
}

// line takes one input line. pending reports a paste still being read.
func (d *pasteDecoder) line(text string) (string, bool) {
	if !d.inPaste {
		rest, started := strings.CutPrefix(text, pasteStartMarker)
		if !started {
			return text, false
		}
		d.inPaste, d.text, text = true, nil, rest
	}
	before, _, ended := strings.Cut(text, pasteEndMarker)
	d.text = append(d.text, before)
	if !ended {
		return "", true
	}
	d.inPaste = false
	return strings.Join(d.text, "\n"), false
}

// terminalReply matches what a terminal sends on stdin for the modes the
// fixture turns on: CSI strings (mode and cursor reports).
var terminalReply = regexp.MustCompile("\x1b\\[[0-9;?<>=$ ]*[A-Za-z~]")

// stripTerminalReplies removes them, keeping the bracketed-paste markers.
func stripTerminalReplies(line string) string {
	return terminalReply.ReplaceAllStringFunc(line, func(match string) string {
		if match == pasteStartMarker || match == pasteEndMarker {
			return match
		}
		return ""
	})
}

// command is one JSON pane command.
type command struct {
	Command string `json:"command"`
	Text    string `json:"text"`
	Kind    string `json:"kind"`
	Hold    bool   `json:"hold"`
	Quiet   bool   `json:"quiet"`
}

// commandHandlers plays each pane command; "exit" is handled by input.
var commandHandlers = map[string]func(*app, command) error{
	"prompt":  func(a *app, c command) error { return a.prompt(c.Text, c.Hold) },
	"stop":    func(a *app, _ command) error { return a.stop() },
	"tool":    func(a *app, c command) error { return a.tool(c.Text) },
	"dialog":  func(a *app, c command) error { return a.dialog(c.Kind, c.Text, c.Quiet) },
	"approve": func(a *app, _ command) error { return a.approve() },
	"esc":     func(a *app, _ command) error { a.cancel(); return nil },
	"trust":   func(a *app, _ command) error { return a.trust() },
	"clear":   func(a *app, _ command) error { a.clear(); return nil },
}

// typedCommands are the slash commands a user types into the composer.
var typedCommands = map[string]string{"/clear": "clear", "/quit": "exit", "/exit": "exit"}

// decodeInput reads one submitted line: a JSON command object, a slash
// command, or else a prompt. A blank line is nothing.
func decodeInput(line string) (command, bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return command{}, false
	}
	if name, ok := typedCommands[trimmed]; ok {
		return command{Command: name}, true
	}
	var request command
	if json.Unmarshal([]byte(trimmed), &request) == nil && request.Command != "" {
		return request, true
	}
	return command{Command: "prompt", Text: line}, true
}

// input plays one submitted line. The first result reports a quit.
func (a *app) input(line string) (bool, error) {
	request, ok := decodeInput(line)
	if a.trusting {
		request, ok = trustAnswer(request, ok)
	}
	if !ok {
		return false, nil
	}
	if request.Command == "exit" {
		a.shutdown()
		return true, nil
	}
	handler, known := commandHandlers[request.Command]
	if !known {
		return false, fmt.Errorf("unknown command %q", request.Command)
	}
	return false, handler(a, request)
}

// trustAnswer is what a line does on the trust dialog, which has no composer:
// Enter (a blank line) takes the highlighted yes, exit takes the no, and
// anything else is ignored.
func trustAnswer(request command, submitted bool) (command, bool) {
	if !submitted {
		return command{Command: "trust"}, true
	}
	return request, request.Command == "trust" || request.Command == "exit"
}
