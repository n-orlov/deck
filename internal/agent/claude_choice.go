package agent

import (
	"regexp"
	"strings"
)

// The words Claude's numbered-option dialogs ask with, on the last such line
// above their options.
const (
	claudeAskProceed = "Do you want to proceed?"
	claudeAskEdit    = "Do you want to make this edit"
	claudeAskCreate  = "Do you want to create"
	claudeAskTrust   = "Do you trust the files in this folder"
	claudeAskPlan    = "Would you like to proceed?"
)

var claudeAskTexts = []string{claudeAskProceed, claudeAskEdit, claudeAskCreate, claudeAskTrust, claudeAskPlan}

// claudeOption matches a numbered option of a dialog, under the cursor or not,
// and claudeFirstOption the first one.
var (
	claudeOption      = regexp.MustCompile(`^[│|\s]*[❯>]?\s*\d+\.\s`)
	claudeFirstOption = regexp.MustCompile(`^[│|\s]*[❯>]?\s*1\.\s`)
)

// claudeChoice is a dialog with the selection cursor on a numbered option in
// the input area's place, cut at its first option.
type claudeChoice struct {
	above, options []string
}

// claudeStandingChoice reads the numbered-option dialog on screen: the last
// numbered option under the cursor is its, and its options start at the nearest
// `1.` from there up. Such an option above a standing `Trust this …?` dialog, or
// above newer output, is history.
func claudeStandingChoice(pane string) (claudeChoice, bool) {
	if !claudeInputReplaced(pane) || claudeTrustDialog(pane) {
		return claudeChoice{}, false
	}
	lines := strings.Split(strings.ReplaceAll(pane, "\r\n", "\n"), "\n")
	cursor := lastMatch(lines, claudeOptionCursor)
	if cursor < 0 || newerOutput(lines[cursor+1:]) {
		return claudeChoice{}, false
	}
	first := lastMatch(lines[:cursor+1], claudeFirstOption)
	if first < 0 {
		first = cursor
	}
	return claudeChoice{above: lines[:first], options: lines[first:]}, true
}

// newerOutput reports a message, an echoed turn or a bare prompt in column 0,
// which no dialog draws under its options.
func newerOutput(lines []string) bool {
	for _, line := range lines {
		if hasAnyPrefix(line, "●", "⎿", "❯", ">") {
			return true
		}
	}
	return false
}

// lastMatch is the index of the last line that re matches, or -1.
func lastMatch(lines []string, re *regexp.Regexp) int {
	for i := len(lines) - 1; i >= 0; i-- {
		if re.MatchString(lines[i]) {
			return i
		}
	}
	return -1
}

// claudeChoiceDialog reports a dialog with the selection cursor on a numbered
// option in the input area's place.
func claudeChoiceDialog(pane string) bool {
	_, ok := claudeStandingChoice(pane)
	return ok
}

// claudeQuestionDialog reports the question dialog: `enter to select` in the
// key hint that ends the screen under its options. What the question, or an
// option's description, says does not count.
func claudeQuestionDialog(pane string) bool {
	choice, ok := claudeStandingChoice(pane)
	if !ok {
		return false
	}
	_, closing := closingBlock(choice.options)
	hint := strings.Join(closing, " ")
	return strings.Contains(hint, "enter to select") && strings.Contains(hint, "esc to cancel")
}

// claudeAsks is the test of a dialog that asks ask and takes a `Yes`. With
// numbered options on screen both are read where the dialog has them, so text
// the dialog quotes (another dialog's `Yes, …` included) decides nothing.
func claudeAsks(ask string) func(pane string) bool {
	return func(pane string) bool {
		choice, ok := claudeStandingChoice(pane)
		if !ok {
			return claudeInputReplaced(pane)
		}
		return choice.asks() == ask && choice.offersYes()
	}
}

// claudePlanDialog reports the plan approval dialog.
func claudePlanDialog(pane string) bool {
	return claudeChoiceDialog(pane) && claudeAsks(claudeAskPlan)(pane)
}

// asks is the ask text nearest above the options, or "".
func (c claudeChoice) asks() string {
	for i := len(c.above) - 1; i >= 0; i-- {
		for _, ask := range claudeAskTexts {
			if strings.Contains(c.above[i], ask) {
				return ask
			}
		}
	}
	return ""
}

// offersYes reports a numbered option that says `Yes`.
func (c claudeChoice) offersYes() bool {
	for _, line := range c.options {
		if claudeOption.MatchString(line) && strings.Contains(line, "Yes") {
			return true
		}
	}
	return false
}
