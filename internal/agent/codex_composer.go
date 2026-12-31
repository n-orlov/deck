package agent

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// codexFrameMargin is the columns of a Codex composer's row that take no text:
// its glyph, the space after it and the one the cursor keeps free.
const codexFrameMargin = 3

// Composer is what Codex's composer holds, on a pane of unknown width.
func (c Codex) Composer(screen string) ([]string, bool) {
	return c.ComposerOfWidth(screen, 0)
}

// ComposerOfWidth is what Codex's composer holds (R538). Codex draws its
// placeholder faint, so it is not typed text, while a draft that reads the same
// is. Only what Codex itself draws there is taken off, by where it stands: the
// prompt glyph and the space after it, the two columns that indent a further
// line, the footer under the composer with the empty row over it, and the row
// the cursor stands on after text that fills its line. Earlier "›" lines are
// turns, never the composer.
func (c Codex) ComposerOfWidth(screen string, width int) ([]string, bool) {
	styled := styledLines(screen)
	plain := plainLines(styled)
	if codexDialogOn(plain) {
		return nil, false
	}
	first, end, ok := codexComposerSpan(plain)
	if !ok {
		return nil, false
	}
	lines := []string{styled[first].afterGlyph().typed()}
	for _, line := range styled[first+1 : end] {
		lines = append(lines, line.withoutIndent(2).typed())
	}
	return codexWithoutCursorRow(lines, width), true
}

// codexComposerSpan is the composer's first line and the line after its last
// one: from the "›" line to the empty row over the footer, or, with no footer,
// to the last text on the screen. A screen in shell mode (`!`) or under a
// dialog has no composer.
func codexComposerSpan(lines []string) (first, end int, ok bool) {
	end = trimTrailingBlank(lines, len(lines))
	first = codexComposerStart(lines, end)
	if first == end {
		return 0, 0, false
	}
	footer := end
	for footer > first && strings.TrimSpace(lines[footer-1]) != "" {
		footer--
	}
	if footer > first {
		end = footer - 1
	}
	return first, end, true
}

// codexWithoutCursorRow drops the empty row the cursor stands on after text
// that fills its line. Under a shorter line, or on a pane of unknown width, an
// empty row is a typed line break.
func codexWithoutCursorRow(lines []string, width int) []string {
	last := len(lines) - 1
	if width <= 0 || last < 1 || lines[last] != "" || lines[last-1] == "" {
		return lines
	}
	if ansi.StringWidth(lines[last-1])+codexFrameMargin < width {
		return lines
	}
	return lines[:last]
}
