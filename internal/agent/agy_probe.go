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
	// agyCursor marks the option under the cursor.
	agyCursor = ">"
	// agyTrustQuestion and agyTrustPermission are the folder-trust dialog's two
	// paragraphs: the whole of the first and the start of the second.
	agyTrustQuestion   = "Do you trust the contents of this project?"
	agyTrustPermission = "Antigravity CLI requires permission"
)

// agyDialogOpen reports a pane that ends in a dialog: its key hint, then the
// footer. With a composer drawn the line above the footer is its lower rule.
func agyDialogOpen(pane string) bool {
	lines := nonBlankLines(pane)
	return len(lines) > 1 && strings.HasPrefix(lines[len(lines)-2], agyNavigateHint)
}

// agyTrustDialog reports a pane that ends in the folder-trust dialog, read as
// its block going up from the key hint: the options, each on one line that
// starts `Yes, ` or `No, ` after the cursor mark, the permission paragraph and
// the question (R530). Without the block the wording is text the pane quotes.
func agyTrustDialog(pane string) bool {
	if !agyDialogOpen(pane) {
		return false
	}
	above := paragraphsAbove(pane, agyNavigateHint)
	if len(above) < 3 {
		return false
	}
	for _, line := range above[0] {
		if !hasAnyPrefix(strings.TrimSpace(strings.TrimPrefix(line, agyCursor)), "Yes, ", "No, ") {
			return false
		}
	}
	return strings.HasPrefix(unwrapped(above[1]...), unwrapped(agyTrustPermission)) &&
		unwrapped(above[2]...) == unwrapped(agyTrustQuestion)
}

// unwrapped is lines without any white space, so a paragraph reads the same
// wherever a narrow pane broke it.
func unwrapped(lines ...string) string {
	return strings.Join(strings.Fields(strings.Join(lines, " ")), "")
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
