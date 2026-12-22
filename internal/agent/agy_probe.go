package agent

import "strings"

// Antigravity CLI draws its composer between two rules with a footer line
// under the lower one. A dialog takes the composer's place, and its key hint
// is the line above the footer (testdata/probes/agy/, see agy-PROVENANCE.md).
// Everything is read by position, so the same words in the transcript or in a
// draft decide nothing.
const (
	// agyNavigateHint leads a dialog's key hint.
	agyNavigateHint = "↑/↓ Navigate"
	// agyCancelHint leads the footer during a turn, and under the permission
	// and question dialogs too.
	agyCancelHint = "esc to cancel"
)

// agyDialogOpen reports a pane that ends in a dialog: its key hint, then the
// footer. With a composer drawn the line above the footer is its lower rule.
func agyDialogOpen(pane string) bool {
	lines := nonBlankLines(pane)
	return len(lines) > 1 && strings.HasPrefix(lines[len(lines)-2], agyNavigateHint)
}

// agyWorking reports a footer that offers to cancel. A dialog's footer does
// too, so the dialog rules are ahead of this one.
func agyWorking(pane string) bool {
	lines := nonBlankLines(pane)
	return len(lines) > 0 && strings.HasPrefix(lines[len(lines)-1], agyCancelHint)
}

// agyComposerDrawn reports a pane that ends in the composer's lower rule and
// the footer. The footer's text is not read: with a draft in the composer only
// the model's name is left on it.
func agyComposerDrawn(pane string) bool {
	lines := nonBlankLines(pane)
	return len(lines) > 1 && isSeparatorLine(lines[len(lines)-2])
}
