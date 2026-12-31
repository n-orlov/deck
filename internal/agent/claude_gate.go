package agent

import (
	"regexp"
	"strings"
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
	plain, _ := splitStyled(screen)
	return c.dialogOn(strings.Join(plain, "\n"))
}

// dialogOn is DialogFocused for a screen without its SGR sequences.
func (c Claude) dialogOn(screen string) bool {
	for _, marker := range claudeDialogMarkers {
		if strings.Contains(screen, marker) {
			return true
		}
	}
	for _, line := range strings.Split(screen, "\n") {
		if claudeOptionCursor.MatchString(line) {
			return true
		}
	}
	status, _ := c.Probe(screen)
	return status == "waiting"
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
// draft that reads the same is.
func (c Claude) Composer(screen string) ([]string, bool) {
	plain, typed := splitStyled(screen)
	if c.dialogOn(strings.Join(plain, "\n")) {
		return nil, false
	}
	first, end, ok := claudeComposerSpan(plain)
	if !ok {
		return nil, false
	}
	lines := []string{claudeAfterGlyph(typed[first])}
	for _, line := range typed[first+1 : end] {
		lines = append(lines, strings.TrimSpace(strings.Trim(line, " \t\r│|")))
	}
	return lines, true
}

// claudeComposerSpan finds the composer's prompt line and the line after its
// last one: between its two rules when it is drawn with them, else the last
// line that starts with the prompt glyph (after any box border) and what is
// under it down to a border. Earlier glyph lines are echoed turns. A composer
// in shell mode (`!`) is not a prompt.
func claudeComposerSpan(lines []string) (first, end int, ok bool) {
	if first, end, found := claudeRuledComposer(lines); found {
		return first, end, !strings.HasPrefix(lines[first], "!")
	}
	for i := len(lines) - 1; i >= 0; i-- {
		if hasAnyPrefix(strings.Trim(lines[i], " \t\r│|"), "❯", ">") {
			return i, claudeComposerEnd(lines, i), true
		}
	}
	return 0, 0, false
}

// claudeRuledComposer is the composer that the last rule on the screen closes.
func claudeRuledComposer(lines []string) (first, end int, ok bool) {
	end = len(lines) - 1
	for end >= 0 && !isSeparatorLine(strings.TrimSpace(lines[end])) {
		end--
	}
	for i := end - 1; i > 0; i-- {
		if !isClaudeDraftLine(lines[i]) {
			return i, end, hasAnyPrefix(lines[i], "❯", ">", "!") && strings.HasPrefix(lines[i-1], "─")
		}
	}
	return 0, 0, false
}

// claudeComposerEnd is the line after an unruled composer: the first border
// under its prompt line, or the end of the screen.
func claudeComposerEnd(lines []string, prompt int) int {
	for i := prompt + 1; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if isSeparatorLine(line) || hasAnyPrefix(line, "╰", "└", "╭") {
			return i
		}
	}
	return len(lines)
}

// claudeAfterGlyph is the typed text of the prompt line after its glyph.
func claudeAfterGlyph(line string) string {
	line = strings.Trim(line, " \t\r│|")
	for _, glyph := range []string{"❯", ">"} {
		if rest, ok := strings.CutPrefix(line, glyph); ok {
			line = rest
			break
		}
	}
	return strings.TrimSpace(strings.Trim(strings.TrimSpace(line), "│|"))
}
