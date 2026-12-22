package main

import (
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The screen mode (FAKE_AGY_SCREEN=1) makes the fixture look like agy's TUI:
// the brief alternate screen of stream.raw's startup, then inline drawing on
// the main screen with no mouse reporting, and the composer, footer and dialog
// text of the captures in docs/spikes/captures/agy/, redrawn on SIGWINCH.

type screenState int

const (
	stateIdle screenState = iota
	stateRunning
	statePermission
	stateQuestion
	stateTrust
)

const (
	esc             = "\x1b"
	workingLine     = "⣾  Working on the request... 1s"
	idleHint        = "? for shortcuts"
	cancelHint      = "esc to cancel"
	modelLabel      = "Gemini Hydrogen · high"
	attentionLabel  = " · ⚑ 1 needs you · alt+[ agents"
	trustQuestion   = "Do you trust the contents of this project?"
	interruptedLine = "  ⎿  Interrupted · What should Antigravity CLI do instead?"
	// ruleMark is a transcript line drawn as a rule of the pane's width.
	ruleMark = "\x00rule"
)

// placeholders is the empty composer's text in the modes that announce
// themselves there.
var placeholders = map[string]string{
	"plan":         "Plan mode: research & plan only (shift+tab to cycle)",
	"accept-edits": "Accept-edits mode: file edits auto-approved (shift+tab to cycle)",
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

// newScreen starts up as agy does, on the alternate screen for a moment, and
// draws the first frame inline on the main screen.
func newScreen(out io.Writer, cwd, mode string) *screen {
	s := &screen{out: out, cwd: cwd, mode: mode, lines: header(cwd)}
	say(out, esc+"[?1049h"+esc+"[?2004h"+esc+"[H"+esc+"[2JSigning in..."+
		esc+"[?1049l"+esc+"[H"+esc+"[2J")
	s.redraw()
	return s
}

func header(cwd string) []string {
	return []string{
		"",
		"      ▄▀▀▄        Antigravity CLI 1.6.1",
		"     ▀▀▀▀▀▀       someone@example.com (Antigravity Starter Quota)",
		"    ▀▀▀▀▀▀▀▀      Gemini Hydrogen (High)",
		"   ▄▀▀    ▀▀▄     " + cwd,
		"  ▄▀▀      ▀▀▄",
		"",
	}
}

// stop ends drawing, with the cursor below the last frame. Later writes draw
// nothing.
func (s *screen) stop() {
	if s.closed {
		return
	}
	s.closed = true
	say(s.out, esc+"[?25h"+esc+"[?2004l\r\n")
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

// redraw writes one full frame at the current size from the top of the main
// screen, erasing each line's tail and everything below, so a resize never
// leaves stale cells.
func (s *screen) redraw() {
	if s.closed {
		return
	}
	cols, rows := terminalSize(s.out)
	frame := s.frame(cols)
	if len(frame) > rows {
		frame = frame[len(frame)-rows:]
	}
	var b strings.Builder
	b.WriteString(esc + "[?25l")
	for i, line := range frame {
		b.WriteString(esc + "[" + strconv.Itoa(i+1) + ";1H" + line + esc + "[K")
	}
	if len(frame) < rows {
		b.WriteString("\r\n" + esc + "[J")
	}
	b.WriteString(esc + "[?25h")
	say(s.out, b.String())
}

// frame lays the screen out top down: the transcript, then the composer or a
// dialog right under it. The trust dialog stands alone.
func (s *screen) frame(cols int) []string {
	if s.state == stateTrust {
		return s.trustDialog(cols)
	}
	var out []string
	for _, line := range s.lines {
		if line == ruleMark {
			out = append(out, rule(cols))
			continue
		}
		out = append(out, wrapText(line, cols)...)
	}
	return append(out, s.bottom(cols)...)
}

// bottom is the composer, with the working line above it during a turn, or the
// dialog that replaces it.
func (s *screen) bottom(cols int) []string {
	switch s.state {
	case statePermission:
		return append(permissionDialog(s.detail, cols), s.footer(cancelHint, attentionLabel, cols))
	case stateQuestion:
		return append(questionDialog(s.detail, cols), s.footer(cancelHint, attentionLabel, cols))
	case stateRunning:
		out := append([]string{workingLine}, s.composer(cols)...)
		return append(out, s.footer(cancelHint, "", cols))
	}
	// With a draft the shortcuts hint is gone.
	hint := idleHint
	if s.draft != "" {
		hint = ""
	}
	return append(s.composer(cols), s.footer(hint, "", cols))
}

// composer is the input between two rules.
func (s *screen) composer(cols int) []string {
	out := []string{rule(cols)}
	switch {
	case s.draft != "":
		lines := strings.Split(s.draft, "\n")
		out = append(out, "> "+lines[0])
		for _, line := range lines[1:] {
			out = append(out, "  "+line)
		}
	case s.state == stateIdle && placeholders[s.mode] != "":
		out = append(out, "> "+placeholders[s.mode])
	default:
		out = append(out, ">")
	}
	return append(out, rule(cols))
}

// footer is the last line: the hint on the left, the mode, model and attention
// flag on the right, cut at the pane's width: it is one line in any pane.
func (s *screen) footer(hint, attention string, cols int) string {
	right := modelLabel + attention
	if s.mode != "" {
		right = s.mode + " · " + right
	}
	gap := max(cols-utf8.RuneCountInString(hint)-utf8.RuneCountInString(right), 1)
	line := []rune(hint + strings.Repeat(" ", gap) + right)
	return string(line[:min(len(line), max(cols, 0))])
}

func rule(cols int) string { return strings.Repeat("─", max(cols, 0)) }

func permissionDialog(command string, cols int) []string {
	full, _ := shellArgs(command)["CommandLine"].(string)
	name, _, _ := strings.Cut(full, " ")
	return []string{
		"Command", rule(cols), "",
		"Requesting permission for:", "   " + full, "",
		"Run this command?",
		"> 1. Yes, run command",
		"  2. Yes, and always allow in this conversation for commands that start with '" + name + "'",
		"  3. Yes, and always allow for commands that start with '" + name + "' (Persist to settings.json)",
		"  4. No, cancel", "",
		"  ↑/↓ Navigate · tab Amend · ctrl+g edit/expand command",
	}
}

func questionDialog(question string, cols int) []string {
	if question == "" {
		question = defaultQuestion
	}
	return []string{
		"? " + question, "",
		"Question", rule(cols), "",
		"Question 1/1: " + question, "",
		"> 1. Red", "  2. Blue", "  3. Write-in...", "",
		"  ↑/↓ Navigate · enter Select · esc Skip",
	}
}

func (s *screen) trustDialog(cols int) []string {
	return []string{
		"Accessing workspace:", "", s.cwd, "",
		trustQuestion, "",
		"Antigravity CLI requires permission to read, edit, and execute files here.", "",
		"> Yes, I trust this folder", "  No, exit", "",
		"  ↑/↓ Navigate · enter Confirm",
		strings.Repeat(" ", max(cols-utf8.RuneCountInString(modelLabel), 0)) + modelLabel,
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
