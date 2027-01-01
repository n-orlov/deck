package agent

import "strings"

// copilotFrameMargin is the columns of a Copilot composer's row that take no
// text: its glyph, the space after it and three at the right.
const copilotFrameMargin = 5

// Composer is what Copilot's composer holds, on a pane of unknown width.
func (c Copilot) Composer(screen string) ([]string, bool) {
	return c.ComposerOfWidth(screen, 0)
}

// ComposerOfWidth is what Copilot's composer holds (R538). Only what Copilot
// itself draws there is taken off, by where it stands: the frame's two rules,
// the "❯" glyph and the space after it, the two columns that indent a further
// line and the row the cursor stands on after text that fills its line. A
// composer in shell mode (`!`) is not a prompt, and a dialog has none.
func (c Copilot) ComposerOfWidth(screen string, width int) ([]string, bool) {
	if c.DialogFocused(screen) {
		return nil, false
	}
	styled := styledLines(screen)
	first, end, ok := copilotComposerSpan(plainLines(styled))
	if !ok {
		return nil, false
	}
	lines := []string{styled[first].afterGlyph().typed()}
	for _, line := range styled[first+1 : end] {
		lines = append(lines, line.withoutIndent(2).typed())
	}
	return withoutCursorRow(lines, width, copilotFrameMargin), true
}

// copilotComposerSpan is the composer's prompt line and its lower rule: the
// last two rules drawn from column 0, with the "❯" line right under the upper
// one. A rule that is typed is indented, so it is never one of them.
func copilotComposerSpan(lines []string) (first, end int, ok bool) {
	end = copilotRuleBefore(lines, len(lines))
	top := copilotRuleBefore(lines, end)
	if top < 0 || !strings.HasPrefix(lines[top+1], "❯") {
		return 0, 0, false
	}
	return top + 1, end, true
}

// ShellMode reports Copilot's composer in shell mode (`!`).
func (Copilot) ShellMode(screen string) bool {
	return copilotShellMode(plainLines(styledLines(screen)))
}

// copilotShellMode is ShellMode for the lines of a screen without their styles.
func copilotShellMode(lines []string) bool {
	top := copilotRuleBefore(lines, copilotRuleBefore(lines, len(lines)))
	return top >= 0 && strings.HasPrefix(lines[top+1], "!")
}

// copilotRuleBefore is the index of the last rule in column 0 above line
// before, -1 if there is none.
func copilotRuleBefore(lines []string, before int) int {
	for i := before - 1; i >= 0; i-- {
		if strings.HasPrefix(lines[i], "─") && isSeparatorLine(strings.TrimRight(lines[i], " ")) {
			return i
		}
	}
	return -1
}

// ClearComposer is Ctrl-U, which empties Copilot's input line, wrapped or not.
func (Copilot) ClearComposer() []string { return []string{composerClearLine} }

// PromptReady reports whether Copilot's composer is on the screen, empty, on a
// screen the pane probe knows (SPEC §8.4). A draft, a dialog and any other
// screen are not ready.
func (c Copilot) PromptReady(screen string) bool {
	lines, ok := c.Composer(screen)
	if !ok || ComposerHolds(lines, "") != ComposerEmpty {
		return false
	}
	status, _ := c.Probe(unstyled(screen))
	return status != ""
}

// unstyled is screen without its escape and control sequences.
func unstyled(screen string) string {
	return strings.Join(plainLines(styledLines(screen)), "\n")
}
