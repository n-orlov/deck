package agent

import (
	"regexp"
	"strings"
)

// Qwen Code draws its input area at the bottom of the pane: a rule, the
// composer, then a rule that carries the mode and qwenModeHint. A turn in
// flight adds a working line straight above the top rule and leaves the
// composer on screen; a permission or question dialog takes the composer's
// place and ends the pane with qwenWaitingLine (testdata/probes/qwen/, see
// qwen-PROVENANCE.md). Everything is read by position, so the same words in
// the transcript or in a draft decide nothing.
const qwenModeHint = "(shift + tab to cycle)"

var (
	// qwenWaitingLine is a dialog's last line, under its animated spinner.
	qwenWaitingLine = regexp.MustCompile(`^(?:[\x{2800}-\x{28FF}]\s+)?Waiting for user confirmation\.\.\.$`)
	// qwenWorkingLine ends in a parenthetical closed by "esc to cancel".
	qwenWorkingLine = regexp.MustCompile(`\([^()]*esc to cancel\)$`)
)

// qwenDialogWaiting reports a pane that ends in a dialog's waiting line. With a
// composer drawn the pane ends in the footer under it instead.
func qwenDialogWaiting(pane string) bool {
	lines := nonBlankLines(pane)
	return len(lines) > 0 && qwenWaitingLine.MatchString(lines[len(lines)-1])
}

// qwenComposerTop is the index of the composer's top rule in lines, or -1 when
// the pane draws no composer. The bottom rule is the last line that is a rule
// carrying the mode; the top one is the nearest plain rule above it. A draft's
// further lines are indented by four columns, the frame's rules by two, so a
// rule inside a draft is not taken for the top.
func qwenComposerTop(lines []string) int {
	bottom := len(lines) - 1
	for bottom >= 0 && !isQwenModeRule(lines[bottom]) {
		bottom--
	}
	for i := bottom - 1; i >= 0; i-- {
		indent := len(lines[i]) - len(strings.TrimLeft(lines[i], " "))
		if indent < 4 && isSeparatorLine(strings.TrimSpace(lines[i])) {
			return i
		}
	}
	return -1
}

// isQwenModeRule reports the composer's bottom rule.
func isQwenModeRule(line string) bool {
	line = strings.TrimSpace(line)
	return strings.HasPrefix(line, "─") && strings.Contains(line, qwenModeHint)
}

// qwenWorking reports a turn in flight: the line straight above the composer is
// the working line. A transcript line quoting it has a blank line between it
// and the composer.
func qwenWorking(pane string) bool {
	lines := strings.Split(strings.ReplaceAll(pane, "\r\n", "\n"), "\n")
	top := qwenComposerTop(lines)
	return top > 0 && qwenWorkingLine.MatchString(strings.TrimSpace(lines[top-1]))
}

// qwenComposerDrawn reports a pane that shows the composer. The working rule is
// ahead of the idle one, so a turn in flight never gets here.
func qwenComposerDrawn(pane string) bool {
	return qwenComposerTop(strings.Split(strings.ReplaceAll(pane, "\r\n", "\n"), "\n")) >= 0
}
