package agent

import (
	"strings"
	"testing"
)

// claudePaneWithTranscript is the captured idle pane with a background shell
// (idle-shell-manual.txt) with quoted added to its transcript, right above the
// composer and its live footer.
func claudePaneWithTranscript(t *testing.T, quoted ...string) string {
	t.Helper()
	pane := readClaudeGolden(t, "idle-shell-manual.txt")
	rule := strings.Repeat("─", 80) + "\n❯"
	if !strings.Contains(pane, rule) {
		t.Fatalf("golden has no composer:\n%s", pane)
	}
	return strings.Replace(pane, rule, strings.Join(quoted, "\n")+"\n\n"+rule, 1)
}

// TestClaudeQuotedInterruptHintIsNotRunning pins R483: `esc to interrupt`
// outside the footer, in the transcript or in a draft, is no evidence of a turn.
func TestClaudeQuotedInterruptHintIsNotRunning(t *testing.T) {
	panes := map[string]string{
		"transcript": claudePaneWithTranscript(t, "● A turn in flight shows esc to interrupt", "  in the footer: ✳ Working… (12s · esc to interrupt)"),
		"draft":      strings.Replace(readClaudeGolden(t, "idle-shell-manual.txt"), "❯", "❯ what does esc to interrupt do", 1),
	}
	for name, pane := range panes {
		if status, reason := NewClaude().Probe(pane); status != "idle" || reason != "idle footer" {
			t.Errorf("%s: Probe = (%q, %q), want (idle, idle footer)\n%s", name, status, reason, pane)
		}
	}
}

// TestClaudeQuotedDialogsAboveALiveFooterStayIdle pins R484: a transcript that
// quotes a dialog's words above a live composer and footer is not waiting.
func TestClaudeQuotedDialogsAboveALiveFooterStayIdle(t *testing.T) {
	quotes := map[string][]string{
		"question": {
			"● The dialog reads:", "  Red or blue?", "  ❯ 1. Red", "    2. Blue", "",
			"  ↑/↓ to navigate · enter to select · esc to cancel",
		},
		"plan approval": {
			"● Plan approval asks:", "   Would you like to proceed?", "", "   ❯ 1. Yes, and use auto mode",
			"     2. Yes, manually approve edits", "", "   ctrl+g to edit in nano · esc to cancel",
		},
		"permission": {"● The prompt reads:", " Do you want to proceed?", " ❯ 1. Yes", "   2. No"},
	}
	for name, quoted := range quotes {
		pane := claudePaneWithTranscript(t, quoted...)
		if status, reason := NewClaude().Probe(pane); status != "idle" || reason != "idle footer" {
			t.Errorf("%s: Probe = (%q, %q), want (idle, idle footer)\n%s", name, status, reason, pane)
		}
	}
}

// TestClaudeFooterShapes: the footer is read below the composer whatever the
// composer's top rule, draft or pane size, and only a mode line counts where
// the composer cannot be seen.
func TestClaudeFooterShapes(t *testing.T) {
	rule := strings.Repeat("─", 40)
	cases := []struct{ name, pane, status string }{
		{"named top rule", "● hi\n" + rule[:len("─")*20] + " my session ─\n❯ \n" + rule + "\n  ⏸ plan mode on\n", "idle"},
		{"draft holding a rule and a blank line", rule + "\n❯ first\n  ───\n\n  esc to interrupt\n" + rule + "\n  ⏵⏵ accept edits on\n", "idle"},
		{"statusline above the mode line", rule + "\n❯ \n" + rule + "\n  main · 3% context\n  ⏵⏵ auto mode on (shift+tab to cycle)\n", "idle"},
		{"composer rules wrapped by a narrow pane", rule + "\n" + rule[:len("─")*9] + "\n❯ \n" + rule + "\n  ⏸ manual mode on · esc to interrupt\n", "running"},
		{"composer scrolled off by a long draft", "  more draft\n" + rule + "\n  ⏸ manual mode on · 1 shell · ↓ to manage\n", "idle"},
		{"a mode line followed by transcript", "  ⏸ manual mode on · esc to interrupt\n● done\n", ""},
		{"an unnamed mode marker", "  ⏸ paused\n", ""},
	}
	for _, tc := range cases {
		if status, reason := NewClaude().Probe(tc.pane); status != tc.status {
			t.Errorf("%s: Probe = (%q, %q), want status %q\n%s", tc.name, status, reason, tc.status, tc.pane)
		}
	}
}

// TestClaudeQuestionDialogWithARuleOfItsOwnIsWaiting: a rule inside a dialog
// does not hide the dialog's options above it.
func TestClaudeQuestionDialogWithARuleOfItsOwnIsWaiting(t *testing.T) {
	rule := strings.Repeat("─", 80)
	pane := strings.Replace(readClaudeGolden(t, "waiting-question.txt"), "    3. Type something else",
		rule+"\n    3. Type something else", 1)
	if status, reason := NewClaude().Probe(pane); status != "waiting" || reason != "question" {
		t.Fatalf("Probe = (%q, %q), want (waiting, question)\n%s", status, reason, pane)
	}
}
