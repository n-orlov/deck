package agent

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

// claudeDialogMarkers are texts Claude draws when one of its own dialogs (a
// tool permission prompt, the folder-trust screen, a picker) has taken the
// keyboard from the composer. While any is on the screen, typed keys answer the
// dialog instead of renaming the session.
var claudeDialogMarkers = []string{
	"Do you want to proceed?",
	"Do you want to make this edit",
	"Do you want to create",
	"Do you want to allow",
	"Do you trust the files in this folder",
	"Do you trust the contents of this directory",
	"Enter to confirm · Esc to cancel",
	"Esc to cancel",
}

// claudeOptionCursor matches a dialog's selection cursor on a numbered option
// ("❯ 1. Yes"); the composer's own prompt glyph is never followed by a number.
var claudeOptionCursor = regexp.MustCompile(`^[│|\s]*[❯>]\s*\d+\.\s`)

// DialogFocused reports whether a Claude permission, trust or picker dialog is
// on the screen, so a rename is never typed into it (R267).
func (c Claude) DialogFocused(screen string) bool {
	return c.dialogOn(plainLines(styledLines(screen)))
}

// dialogOn is DialogFocused for the lines of a screen without their styles.
// Only the live region is judged, as the probe does: a dialog takes the place
// of the composer and its footer (R484), so while those are drawn a dialog's
// words on the screen are history, an answer or a draft.
func (c Claude) dialogOn(lines []string) bool {
	if !claudeInputReplaced(strings.Join(lines, "\n")) {
		return false
	}
	lines = claudeDialogRegion(lines)
	screen := strings.Join(lines, "\n")
	for _, marker := range claudeDialogMarkers {
		if strings.Contains(screen, marker) {
			return true
		}
	}
	for _, line := range lines {
		if claudeOptionCursor.MatchString(line) {
			return true
		}
	}
	status, _ := c.Probe(screen)
	return status == "waiting"
}

// claudeDialogRegion is the part of a pane without a ruled composer where a
// dialog can still be live: what stands under a composer drawn in a box,
// nothing when a bare prompt line ends the screen (that is the composer), else
// everything from the last transcript line down. A dialog's own indented cursor
// line is not a transcript line.
func claudeDialogRegion(lines []string) []string {
	if span, found := claudeBoxedComposer(lines); found && !claudeOptionCursor.MatchString(lines[span.first]) {
		return lines[span.end+1:]
	}
	end := trimTrailingBlank(lines, len(lines))
	if end > 0 && hasAnyPrefix(lines[end-1], "❯", ">") && isClaudePromptLine(lines[end-1]) {
		return nil
	}
	for i := end - 1; i >= 0; i-- {
		if isClaudeTranscriptLine(lines[i]) && !isIndentedPromptLine(lines[i]) {
			return lines[i:]
		}
	}
	return lines
}

// ShellMode reports Claude's composer in shell mode (`!`).
func (Claude) ShellMode(screen string) bool {
	lines := plainLines(styledLines(screen))
	if span, found := claudeRuledComposer(lines); found {
		return strings.HasPrefix(lines[span.first], "!")
	}
	span, found := claudeBoxedComposer(lines)
	return found && strings.HasPrefix(claudeInBox(lines[span.first]), "!")
}

// PromptReady reports whether Claude's composer is on the screen, empty, with
// no dialog over it: a draft, a startup screen with no composer yet and a
// dialog are all not ready, so the Ctrl-U that opens the push plan can never
// discard a user's draft.
func (c Claude) PromptReady(screen string) bool {
	lines, ok := c.Composer(screen)
	return ok && ComposerHolds(lines, "") == ComposerEmpty
}

// Composer is what Claude's composer holds. Claude draws its `Try "..."`
// placeholder and its suggestions faint, so they are not typed text, while a
// draft that reads the same is. Only what Claude itself draws there is taken
// off, by where it stands: the frame, the prompt glyph and the space after it,
// and the indent of a further line. The same characters typed are text.
func (c Claude) Composer(screen string) ([]string, bool) {
	styled := styledLines(screen)
	plain := plainLines(styled)
	if c.dialogOn(plain) {
		return nil, false
	}
	span, ok := claudeComposerSpan(plain)
	if !ok {
		return nil, false
	}
	var lines []string
	for i := span.first; i < span.end; i++ {
		line := styled[i]
		if span.boxed {
			if line, ok = line.unboxed(); !ok {
				return nil, false
			}
		}
		if i == span.first {
			line = line.afterGlyph()
		} else {
			line = line.trimLeft()
		}
		lines = append(lines, line.typed())
	}
	return claudeWithoutCursorRow(lines, span.width), true
}

// claudeSpan is where a composer stands on the screen.
type claudeSpan struct {
	// first is the prompt line, end the line after the composer's last one.
	first, end int
	// boxed says that each line stands between two side borders.
	boxed bool
	// width is that of the frame, 0 for a composer drawn without one.
	width int
}

// claudeComposerSpan finds the composer: between its two rules, or in its box,
// or, drawn with neither, from the last line that starts with the prompt glyph.
// Earlier glyph lines are echoed turns, and so is one that newer output follows.
// A composer in shell mode (`!`) is not a prompt.
func claudeComposerSpan(lines []string) (claudeSpan, bool) {
	if span, found := claudeRuledComposer(lines); found {
		return span, !strings.HasPrefix(lines[span.first], "!")
	}
	if span, found := claudeBoxedComposer(lines); found {
		return span, !strings.HasPrefix(claudeInBox(lines[span.first]), "!")
	}
	for i := len(lines) - 1; i >= 0; i-- {
		if hasAnyPrefix(lines[i], "❯", ">") {
			return claudeSpan{first: i, end: claudeUnframedEnd(lines, i)}, !newerOutput(lines[i+1:])
		}
	}
	return claudeSpan{}, false
}

// claudeRuledComposer is the composer that the last rule on the screen closes.
func claudeRuledComposer(lines []string) (claudeSpan, bool) {
	end := len(lines) - 1
	for end >= 0 && !isSeparatorLine(strings.TrimSpace(lines[end])) {
		end--
	}
	// A rule drawn for a wider pane is wrapped onto a second line, which is the
	// frame still: a draft's further lines are indented.
	for end > 0 && strings.HasPrefix(lines[end-1], "─") && isSeparatorLine(strings.TrimRight(lines[end-1], " ")) {
		end--
	}
	for i := end - 1; i > 0; i-- {
		if !isClaudeDraftLine(lines[i]) {
			return claudeSpan{first: i, end: end, width: utf8.RuneCountInString(lines[end])},
				hasAnyPrefix(lines[i], "❯", ">", "!") && strings.HasPrefix(lines[i-1], "─")
		}
	}
	return claudeSpan{}, false
}

// claudeBoxedComposer is the composer in the last box on the screen. A box
// that does not open with the prompt glyph is Claude's banner.
func claudeBoxedComposer(lines []string) (claudeSpan, bool) {
	end := len(lines) - 1
	for end >= 0 && !hasAnyPrefix(lines[end], "╰", "└") {
		end--
	}
	first := end
	for first > 0 && strings.HasPrefix(lines[first-1], "│") {
		first--
	}
	if first < 1 || first == end || !hasAnyPrefix(lines[first-1], "╭", "┌") {
		return claudeSpan{}, false
	}
	return claudeSpan{first: first, end: end, boxed: true, width: utf8.RuneCountInString(lines[end])},
		hasAnyPrefix(claudeInBox(lines[first]), "❯", ">", "!")
}

// claudeInBox is a box's line from its first character on.
func claudeInBox(line string) string {
	return strings.TrimLeft(strings.TrimPrefix(line, "│"), " ")
}

// claudeUnframedEnd is the line after a composer drawn without a frame: the
// first border in column 0 under its prompt line, or the last text on the
// screen. A rule that is indented is a line of the draft.
func claudeUnframedEnd(lines []string, prompt int) int {
	for i := prompt + 1; i < len(lines); i++ {
		if hasAnyPrefix(lines[i], "╰", "└", "╭", "┌") || isSeparatorLine(strings.TrimRight(lines[i], " ")) {
			return i
		}
	}
	return max(prompt+1, trimTrailingBlank(lines, len(lines)))
}

// claudeFrameMargin is the most columns the frame, the glyph and the cursor
// take from a composer's line.
const claudeFrameMargin = 8

// claudeWithoutCursorRow drops the empty row the cursor stands on after text
// that fills its line. Under a shorter line an empty row is a typed line break.
func claudeWithoutCursorRow(lines []string, width int) []string {
	last := len(lines) - 1
	if last > 0 && lines[last] == "" && lines[last-1] != "" && ansi.StringWidth(lines[last-1])+claudeFrameMargin >= width {
		return lines[:last]
	}
	return lines
}
