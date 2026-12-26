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

// claudeTrustOption starts the option that grants Claude's folder trust (R514).
const claudeTrustOption = "Yes, I trust this"

// claudeTrustHint starts the key hint that ends Claude's `Trust this …?`
// dialog, and claudeTrustFullHint is that hint as the captures draw it.
const (
	claudeTrustHint     = "enter to confirm"
	claudeTrustFullHint = claudeTrustHint + " · esc to cancel"
)

// claudeFolderTrust reports either of Claude's folder-trust dialogs: the newer
// wording (claudeTrustDialog), or `Do you trust the files in this folder` in the
// live region (R311) of a pane whose composer and footer it replaced.
func claudeFolderTrust(pane string) bool {
	return claudeTrustDialog(pane) ||
		strings.Contains(claudeLiveRegion(pane), claudeAskTrust) && claudeAsks(claudeAskTrust)(pane)
}

// claudeTrustDialog reports Claude's folder-trust dialog standing in the
// composer's and footer's place: the last content on the screen is its key
// hint, the option block above the hint offers `Yes, I trust this …` (wherever
// the cursor is), and the dialog is headed by a title starting `Trust this `
// and ending `?`. The same text quoted above or inside another dialog is that
// dialog's text: the other dialog's options or hint are what end the screen.
func claudeTrustDialog(pane string) bool {
	if !claudeInputReplaced(pane) {
		return false
	}
	lines := strings.Split(pane, "\n")
	hint := claudeClosingHint(lines)
	if hint < 0 {
		return false
	}
	title := claudeDialogHead(lines[:hint])
	return strings.HasPrefix(title, "Trust this ") && strings.HasSuffix(title, "?") &&
		claudeTrustOffered(blockAbove(pane, claudeTrustHint))
}

// claudeClosingHint is the index of the trust dialog's key hint when it is the
// last content of lines, whole or wrapped by a narrow pane, and -1 when anything
// else ends the screen.
func claudeClosingHint(lines []string) int {
	start, closing := closingBlock(lines)
	for i := range closing {
		if !strings.HasPrefix(closing[i], claudeTrustHint) {
			continue
		}
		if i == len(closing)-1 || strings.Join(closing[i:], " ") == claudeTrustFullHint {
			return start + i
		}
		break
	}
	return -1
}

// closingBlock is the last run of non-blank lines, trimmed, and the index of
// its first line.
func closingBlock(lines []string) (start int, block []string) {
	end := len(lines)
	for end > 0 && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	start = end
	for start > 0 && strings.TrimSpace(lines[start-1]) != "" {
		start--
	}
	for _, line := range lines[start:end] {
		block = append(block, strings.TrimSpace(line))
	}
	return start, block
}

// claudeDialogHead is the line that heads the dialog ending below lines: the
// first non-blank one under the last rule, or on the screen when its rule has
// scrolled off. A dialog's own rule starts in column 0; an indented one belongs
// to quoted text. A later transcript line (`●`, `⎿`) or key hint takes the head's
// place, for what is below that is no longer the same dialog.
func claudeDialogHead(lines []string) string {
	head := ""
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		switch {
		case isSeparatorLine(line) && strings.HasPrefix(raw, line[:1]):
			head = ""
		case head == "" || hasAnyPrefix(line, "●", "⎿", claudeTrustHint):
			head = line
		}
	}
	return head
}

// claudeTrustOffered reports an option block that offers folder trust.
func claudeTrustOffered(options []string) bool {
	for _, line := range options {
		if strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(line, "❯")), claudeTrustOption) {
			return true
		}
	}
	return false
}
