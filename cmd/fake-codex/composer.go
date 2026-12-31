package main

import (
	"encoding/json"
	"io"
	"os"
	"strings"

	"github.com/charmbracelet/x/term"
)

// composerLine is the fake's empty composer as codex draws it: the glyph and a
// faint placeholder, with the cursor back after the glyph, so what is typed
// next is echoed there and deck reads a typed command on the composer's line
// (R538).
const composerLine = "› \x1b[2mAsk Codex to do anything\x1b[0m\r\x1b[2C"

// composer draws the fake's composer under what it has printed. An approval
// prompt and a pane state put up a screen of their own, which has no composer:
// from then on nothing is drawn until another command is run.
type composer struct {
	out        io.Writer
	screenIsUp bool
}

// newComposer draws on stdout when input is a terminal, which echoes what is
// typed, and nowhere otherwise.
func newComposer(input io.Reader, stdout io.Writer) *composer {
	if file, ok := input.(*os.File); ok && term.IsTerminal(file.Fd()) {
		return &composer{out: stdout}
	}
	return &composer{out: io.Discard}
}

// draw follows the input line that was just handled.
func (c *composer) draw(line string) {
	if _, command := splitRenameDraft(line); strings.TrimSpace(command) != "" {
		var request paneRequest
		c.screenIsUp = json.Unmarshal([]byte(command), &request) == nil &&
			(request.Command == "permission" || request.Command == "state")
	}
	if !c.screenIsUp {
		say(c.out, composerLine)
	}
}
