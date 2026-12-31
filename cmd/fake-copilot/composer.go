package main

import (
	"io"
	"strings"
	"unicode/utf8"
)

// The screen mode draws the composer itself, as Copilot does: the terminal is
// put in raw line input with echo off, so what is typed (deck's `/rename`
// included) stands after the "❯" glyph until Enter, where deck reads it (R538).

// composerMargin is the columns of a composer row that take no text.
const composerMargin = 5

// editedLines reads raw keys the way the composer takes them: Ctrl-U empties
// the line, backspace takes a character off and Enter ends it. Each change of
// the line being typed goes to typing, each entered line to lines, which is
// closed at end of input.
func editedLines(stdin io.Reader) (typing, lines <-chan string) {
	changes, entered := make(chan string), make(chan string)
	go func() {
		defer close(entered)
		var line []byte
		buffer := make([]byte, 4096)
		for {
			n, err := stdin.Read(buffer)
			for _, key := range buffer[:n] {
				switch key {
				case '\r', '\n':
					changes <- ""
					entered <- string(line)
					line = line[:0]
				default:
					line = edit(line, key)
				}
			}
			if n > 0 {
				changes <- terminalReply.ReplaceAllString(string(line), "")
			}
			if err != nil {
				return
			}
		}
	}()
	return changes, entered
}

// edit is line after one key other than Enter.
func edit(line []byte, key byte) []byte {
	switch key {
	case 0x15:
		return line[:0]
	case 0x7f, 0x08:
		_, size := utf8.DecodeLastRune(line)
		return line[:len(line)-size]
	}
	return append(line, key)
}

// typing shows text in the composer.
func (s *screen) typing(text string) {
	if s.typed != text {
		s.typed = text
		s.redraw()
	}
}

// composer is the composer's lines: the glyph and what is typed, further lines
// indented by two columns.
func (s *screen) composer(cols int) []string {
	parts := wrapText(s.typed, maxInt(cols-composerMargin, 1))
	out := []string{promptMark + parts[0]}
	for _, part := range parts[1:] {
		out = append(out, "  "+strings.TrimLeft(part, " "))
	}
	return out
}
