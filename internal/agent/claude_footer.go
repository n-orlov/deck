package agent

import "strings"

// claudeModes are the mode texts Claude's footer names when a mode is on
// (R483).
var claudeModes = []string{"auto mode on", "manual mode on", "plan mode on", "accept edits on", "bypass permissions on"}

// claudeInput reads the input area at the bottom of a Claude pane: whether the
// composer is drawn, and the footer under it, one trimmed line per entry. With
// no composer the only footer a pane can show is a mode line that is its last
// line (a resized pane whose composer rules wrapped, a composer scrolled off by
// a long draft). Text anywhere else, the transcript and the draft included, is
// never footer.
func claudeInput(pane string) (composer bool, footer []string) {
	lines := strings.Split(strings.ReplaceAll(pane, "\r\n", "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if !isSeparatorLine(strings.TrimSpace(lines[i])) {
			continue
		}
		if claudeComposerAbove(lines, i) {
			return true, nonBlankLines(strings.Join(lines[i+1:], "\n"))
		}
		break
	}
	rest := nonBlankLines(pane)
	if len(rest) > 0 && isClaudeModeLine(rest[len(rest)-1]) {
		return false, rest[len(rest)-1:]
	}
	return false, nil
}

// claudeComposerAbove reports whether the rule at line bottom closes Claude's
// composer: above it, past the draft's indented, blank or ruled lines, is a
// prompt line drawn from column 0 right under the composer's top rule (which
// may carry the session name).
func claudeComposerAbove(lines []string, bottom int) bool {
	for i := bottom - 1; i > 0; i-- {
		line := lines[i]
		if isClaudeDraftLine(line) {
			continue
		}
		return hasAnyPrefix(line, "❯", ">", "!") && strings.HasPrefix(lines[i-1], "─")
	}
	return false
}

// isClaudeDraftLine reports a line that can sit between the composer's prompt
// line and its bottom rule.
func isClaudeDraftLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	return trimmed == "" || isSeparatorLine(trimmed) || strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")
}

// isClaudeModeLine reports the footer line that names the mode that is on: it
// starts with `⏵⏵` or `⏸`, with or without the `(shift+tab to cycle)` hint and
// the background-shell count after the mode.
func isClaudeModeLine(line string) bool {
	line = strings.TrimSpace(line)
	if !hasAnyPrefix(line, "⏵⏵", "⏸") {
		return false
	}
	for _, mode := range claudeModes {
		if strings.Contains(line, mode) {
			return true
		}
	}
	return false
}

// claudeFooterRunning reports a turn in flight: the footer says
// `esc to interrupt`.
func claudeFooterRunning(pane string) bool {
	_, footer := claudeInput(pane)
	return strings.Contains(strings.Join(footer, "\n"), "esc to interrupt")
}

// claudeFooterIdle reports a footer that names a mode that is on. The running
// rule is ahead of it, so a footer with `esc to interrupt` never gets here.
func claudeFooterIdle(pane string) bool {
	_, footer := claudeInput(pane)
	for _, line := range footer {
		if isClaudeModeLine(line) {
			return true
		}
	}
	return false
}

// claudeInputReplaced reports that neither the composer nor a footer is drawn,
// which is how a pane looks while a dialog has taken their place (R484). Dialog
// words quoted above a live composer are transcript.
func claudeInputReplaced(pane string) bool {
	composer, footer := claudeInput(pane)
	return !composer && len(footer) == 0
}

// claudeChoiceDialog reports a dialog with the selection cursor on a numbered
// option in the input area's place: the question and plan approval dialogs.
func claudeChoiceDialog(pane string) bool {
	if !claudeInputReplaced(pane) {
		return false
	}
	for _, line := range strings.Split(pane, "\n") {
		if claudeOptionCursor.MatchString(line) {
			return true
		}
	}
	return false
}

// claudeTrustOption starts the option that grants Claude's folder trust (R514).
const claudeTrustOption = "Yes, I trust this"

// claudeFolderTrust reports either of Claude's folder-trust dialogs: the newer
// wording (claudeTrustDialog), or `Do you trust the files in this folder` in the
// live region (R311) of a pane whose composer and footer it replaced.
func claudeFolderTrust(pane string) bool {
	if claudeTrustDialog(pane) {
		return true
	}
	return claudeInputReplaced(pane) && strings.Contains(claudeLiveRegion(pane), "Do you trust the files in this folder")
}

// claudeTrustDialog reports Claude's folder-trust dialog in the composer's and
// footer's place: a title starting `Trust this ` and ending `?` with an option
// starting `Yes, I trust this` below it, wherever the cursor is, and no
// transcript line after them.
func claudeTrustDialog(pane string) bool {
	if !claudeInputReplaced(pane) {
		return false
	}
	titled, offered := false, false
	for _, line := range strings.Split(pane, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case hasAnyPrefix(line, "●", "⎿"):
			titled, offered = false, false
		case strings.HasPrefix(line, "Trust this ") && strings.HasSuffix(line, "?"):
			titled = true
		case strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(line, "❯")), claudeTrustOption):
			offered = offered || titled
		}
	}
	return offered
}
