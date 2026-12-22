package main

import (
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The screen mode (FAKE_QWEN_SCREEN=1) makes the fixture look like Qwen Code's
// full-screen TUI: the alternate screen and mouse modes of stream.raw, and the
// composer, footer, dialog and error text of the captures in
// docs/spikes/captures/qwen/, redrawn on SIGWINCH.

type screenState int

const (
	stateIdle screenState = iota
	stateRunning
	statePermission
	stateQuestion
)

const (
	esc = "\x1b"
	// The symbols carry U+FE0E, the text presentation selector, as Qwen draws.
	replyMark    = "◆︎"
	thinkingLine = "  ∵︎ Thinking… 1s"
	runningLine  = "  .. (1s · ↑ 10 tokens · esc to cancel)"
	steerLine    = "  Enter to steer · Ctrl+Q to queue"
	waitingLine  = "  ⠏ Waiting for user confirmation..."
	placeholder  = "  Type your message or @path/to/file"
	// cursorMark is the zero-width space Qwen leaves after a draft.
	cursorMark = " \u200b"
)

// modeLabels is the bottom rule's mode, per approval mode.
var modeLabels = map[string]string{
	"default": "⏸ Ask permissions", "plan": "plan mode", "auto-edit": "auto-accept edits",
	"auto": "auto mode", "yolo": "YOLO mode",
}

// screen is the fixture's terminal: the transcript, the state of the bottom of
// the pane and the writer the frames go to.
type screen struct {
	out     io.Writer
	cwd     string
	mode    string
	state   screenState
	detail  string
	draft   string
	lines   []string
	partial string
	closed  bool
}

// newScreen enters the TUI and draws the first frame.
func newScreen(out io.Writer, cwd, mode string) *screen {
	s := &screen{out: out, cwd: cwd, mode: mode, lines: header(cwd)}
	say(out, esc+"]2;Qwen - "+filepath.Base(cwd)+"\a"+
		esc+"[?1049h"+esc+"[2J"+esc+"[?1002h"+esc+"[?1006h"+esc+"[?1004h"+esc+"[?2004h")
	s.redraw()
	return s
}

func header(cwd string) []string {
	const inner = 74
	row := func(text string) string {
		return "  │ " + text + strings.Repeat(" ", max(inner-utf8.RuneCountInString(text)-1, 0)) + "│"
	}
	return []string{
		"  ┌" + strings.Repeat("─", inner) + "┐",
		row(">_ Qwen Code (v0.30.9)"), row(""), row("Fake model"), row(cwd),
		"  └" + strings.Repeat("─", inner) + "┘",
		"  Tips: You can run any shell commands from Qwen Code using ! (e.g. !ls).",
	}
}

// stop leaves the TUI and prints the resume hint. Later writes draw nothing.
func (s *screen) stop(sessionID string) {
	if s.closed {
		return
	}
	s.closed = true
	say(s.out, esc+"[?25h"+esc+"[?1002l"+esc+"[?1006l"+esc+"[?1004l"+esc+"[?2004l"+esc+"[?1049l"+
		"\r\nTo continue this session, run\r\nqwen --resume "+sessionID+"\r\n")
}

// Write makes the screen an io.Writer for the fixture's own progress lines:
// complete lines join the transcript and the frame is redrawn.
func (s *screen) Write(p []byte) (int, error) {
	parts := strings.Split(s.partial+string(p), "\n")
	s.partial = parts[len(parts)-1]
	s.add(parts[:len(parts)-1]...)
	return len(p), nil
}

// add appends transcript lines and redraws.
func (s *screen) add(lines ...string) {
	s.lines = append(s.lines, lines...)
	s.redraw()
}

// set changes the bottom of the pane: its state, the dialog's detail (command
// or question) and the composer's draft.
func (s *screen) set(state screenState, detail, draft string) {
	s.state, s.detail, s.draft = state, detail, draft
	s.redraw()
}

// redraw writes one full frame at the current size, clearing the screen first
// so a resize never leaves stale cells.
func (s *screen) redraw() {
	if s.closed {
		return
	}
	cols, rows := terminalSize(s.out)
	var b strings.Builder
	b.WriteString(esc + "[?25l" + esc + "[H" + esc + "[2J")
	for i, line := range s.frame(cols, rows) {
		b.WriteString(esc + "[" + strconv.Itoa(i+1) + ";1H" + line)
	}
	b.WriteString(esc + "[?25h")
	say(s.out, b.String())
}

// frame lays the screen out as at most rows lines: the transcript, top
// anchored, then the composer or a dialog at the bottom.
func (s *screen) frame(cols, rows int) []string {
	bottom := s.bottom(cols)
	room := max(rows-len(bottom), 0)
	var wrapped []string
	for _, line := range s.lines {
		wrapped = append(wrapped, wrapText(line, cols)...)
	}
	if len(wrapped) > room {
		wrapped = wrapped[len(wrapped)-room:]
	}
	for len(wrapped) < room {
		wrapped = append(wrapped, "")
	}
	return append(wrapped, bottom...)
}

// bottom is the composer, with the working lines above it during a turn, or
// the dialog that replaces it.
func (s *screen) bottom(cols int) []string {
	switch s.state {
	case statePermission:
		return permissionDialog(s.detail)
	case stateQuestion:
		return questionDialog(s.detail)
	case stateRunning:
		out := append([]string{thinkingLine, "", runningLine}, s.composer(cols)...)
		return append(out, steerLine)
	}
	return s.composer(cols)
}

// composer is the input between two rules, with the mode on the bottom rule.
func (s *screen) composer(cols int) []string {
	mark := ">"
	if s.mode == "yolo" {
		mark = "*"
	}
	out := []string{"  " + strings.Repeat("─", max(cols-4, 0))}
	if s.draft == "" {
		out = append(out, "  "+mark+" "+placeholder)
	} else {
		lines := strings.Split(s.draft, "\n")
		lines[0] = "  " + mark + " " + lines[0]
		for i := 1; i < len(lines); i++ {
			lines[i] = "    " + lines[i]
		}
		lines[len(lines)-1] += cursorMark
		out = append(out, lines...)
	}
	label := " " + modeLabels[s.mode] + " (shift + tab to cycle) ──"
	rule := "  " + strings.Repeat("─", max(cols-4-utf8.RuneCountInString(label), 0)) + label
	return append(out, rule, "  ➜ "+filepath.Base(s.cwd)+" · fake-model")
}

func permissionDialog(command string) []string {
	input := shellInput(command)
	full, _ := input["command"].(string)
	name, _, _ := strings.Cut(full, " ")
	return []string{
		"  ? Shell " + full + " ←", "",
		"     " + full, "",
		"   Allow execution of: '" + name + "'?", "",
		"   › 1. Yes, allow once",
		"     2. Always allow run '" + name + " *' commands in this project",
		"     3. Always allow run '" + name + " *' commands for this user",
		"     4. No, suggest changes (esc)", "", "",
		waitingLine,
	}
}

func questionDialog(question string) []string {
	if question == "" {
		question = "Which color do you prefer: red or blue?"
	}
	return []string{
		"  ? AskUserQuestion Ask user 1 question ←", "",
		"   Color", "",
		"   " + question, "",
		"   ❯ 1. Red",
		"        You prefer the color red.",
		"     2. Blue",
		"        You prefer the color blue.",
		"     3. Type something...", "", "",
		"   ↑/↓: Navigate | Enter: Select | Esc: Cancel", "", "",
		waitingLine,
	}
}

// wrapText splits line into chunks of at most width runes; an empty line stays
// one empty chunk.
func wrapText(line string, width int) []string {
	runes := []rune(line)
	if width < 1 || len(runes) <= width {
		return []string{line}
	}
	var out []string
	for len(runes) > width {
		out = append(out, string(runes[:width]))
		runes = runes[width:]
	}
	return append(out, string(runes))
}
