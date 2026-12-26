package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// claudeTrustCapture reads a real capture of Claude's folder-trust dialog.
func claudeTrustCapture(t *testing.T, name string) string {
	t.Helper()
	pane, err := os.ReadFile(filepath.Join("..", "..", "docs", "spikes", "captures", "claude", name))
	if err != nil {
		t.Fatalf("read capture %s: %v", name, err)
	}
	return string(pane)
}

// claudeTrustEdited changes one piece of a capture, which must hold it.
func claudeTrustEdited(t *testing.T, pane, old, replacement string) string {
	t.Helper()
	if !strings.Contains(pane, old) {
		t.Fatalf("capture lacks %q", old)
	}
	return strings.Replace(pane, old, replacement, 1)
}

// TestClaudeTrustDialogProbesWaiting (R514): the captures, the other titles and
// the cursor on either option are `waiting` for `folder trust`, with the dialog
// focused so no rename is typed into it.
func TestClaudeTrustDialogProbesWaiting(t *testing.T) {
	base := claudeTrustCapture(t, "waiting-trust-folder.txt")
	repository := claudeTrustEdited(t, base, "Trust this folder?", "Trust this repository?")
	home := claudeTrustEdited(t, base, "Trust this folder?", "Trust this repository and your home folder?")
	home = claudeTrustEdited(t, home, "Yes, I trust this folder", "Yes, I trust this repository and my home folder")
	onYes := claudeTrustEdited(t, base, "❯ No, exit", "  No, exit")
	onYes = claudeTrustEdited(t, onYes, "   Yes, I trust this folder", " ❯ Yes, I trust this folder")
	for name, pane := range map[string]string{
		"capture 80":        base,
		"capture 160":       claudeTrustCapture(t, "waiting-trust-folder-160.txt"),
		"repository":        repository,
		"repository + home": home,
		"cursor on yes":     onYes,
		"carriage returns":  strings.ReplaceAll(base, "\n", "\r\n"),
	} {
		t.Run(name, func(t *testing.T) {
			status, reason := NewClaude().Probe(pane)
			if status != "waiting" || reason != "folder trust" {
				t.Fatalf("Probe = (%q, %q), want (waiting, folder trust)", status, reason)
			}
			if !(Claude{}).DialogFocused(pane) {
				t.Fatal("DialogFocused = false with the dialog up")
			}
			if (Claude{}).PromptReady(pane) {
				t.Fatal("PromptReady = true with the dialog up")
			}
		})
	}
}

// TestClaudeQuotedTrustDialogIsNotWaiting (R514): the dialog quoted in a
// transcript above a live footer or composer is history.
func TestClaudeQuotedTrustDialogIsNotWaiting(t *testing.T) {
	dialog := strings.TrimRight(claudeTrustCapture(t, "waiting-trust-folder.txt"), "\n")
	quoted := "● The dialog reads:\n\n" + dialog + "\n\n● That is all.\n\n"
	for name, pane := range map[string]string{
		"above composer and footer": quoted + claudeComposer,
		"above a bare mode footer":  quoted + "  ⏵⏵ bypass permissions on (shift+tab to cycle)\n",
		"last words above a footer": dialog + "\n  ⏵⏵ bypass permissions on (shift+tab to cycle)\n",
	} {
		t.Run(name, func(t *testing.T) {
			if status, reason := NewClaude().Probe(pane); status != "idle" {
				t.Fatalf("Probe = (%q, %q), want idle", status, reason)
			}
			if (Claude{}).DialogFocused(pane) {
				t.Fatal("DialogFocused = true for a quoted dialog")
			}
		})
	}
}

// TestClaudeTrustDialogNeedsTitleAndOption (R514): neither half alone, the
// option above the title, nor a dialog with newer output below it is the dialog.
func TestClaudeTrustDialogNeedsTitleAndOption(t *testing.T) {
	const title, option = " Trust this folder?\n\n", "   Yes, I trust this folder\n"
	const hint = "\n enter to confirm · esc to cancel\n"
	if status, reason := NewClaude().Probe(title + option + hint); status != "waiting" || reason != "folder trust" {
		t.Fatalf("control: Probe = (%q, %q), want (waiting, folder trust)", status, reason)
	}
	for name, pane := range map[string]string{
		"title only":        title + hint,
		"option only":       option + hint,
		"option first":      option + "\n" + title + hint,
		"no hint":           title + option,
		"other hint":        title + option + "\n esc to cancel\n",
		"title no query":    " Trust this folder\n\n" + option + hint,
		"newer output":      title + option + hint + "● Done.\n",
		"text after hint":   title + option + hint + "\n and so on\n",
		"text under hint":   title + option + hint + " and so on\n",
		"output in between": title + "● Done.\n\n" + option + hint,
		"other title":       " Do you Trust this folder?\n\n" + option + hint,
		"other heading":     " Pick one\n\n" + title + option + hint,
		"option mid-line":   title + " say Yes, I trust this folder\n" + hint,
		"option not last":   title + option + "\n   No, exit\n" + hint,
		"transcript title":  "● Trust this folder?\n\n" + option + hint,
	} {
		t.Run(name, func(t *testing.T) {
			if status, _ := NewClaude().Probe(pane); status == "waiting" {
				t.Fatalf("Probe(%q) = waiting", pane)
			}
		})
	}
}

// claudeQuotedTrust is the real trust capture as other text carries it: every
// line indented, with its rule or without.
func claudeQuotedTrust(t *testing.T, indent string, rule bool) string {
	t.Helper()
	var quoted []string
	for _, line := range strings.Split(strings.Trim(claudeTrustCapture(t, "waiting-trust-folder.txt"), "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "─") && !rule:
		case line == "":
			quoted = append(quoted, "")
		default:
			quoted = append(quoted, indent+line)
		}
	}
	return strings.Join(quoted, "\n")
}

// TestClaudeTrustDialogQuotedByAnotherDialog (R514, R522): the trust capture
// quoted above or inside another real dialog leaves that dialog's own reason,
// and no trust dialog is read from it.
func TestClaudeTrustDialogQuotedByAnotherDialog(t *testing.T) {
	question := claudeTrustCapture(t, "waiting-question.txt")
	plan := claudeTrustCapture(t, "waiting-plan.txt")
	permission := claudeTrustCapture(t, "waiting-permission.txt")
	for quoting, quote := range map[string]string{
		"with rule":      claudeQuotedTrust(t, "  ", true),
		"without rule":   claudeQuotedTrust(t, "  ", false),
		"not indented":   claudeQuotedTrust(t, "", true),
		"cut after hint": strings.TrimRight(claudeQuotedTrust(t, "    ", true), "\n "),
	} {
		for name, tc := range map[string]struct{ pane, before, reason string }{
			"above the question":     {question, "  Ask · Color\n", "question"},
			"in the question's text": {question, "  ❯ 1. Red\n", "question"},
			"in the plan body":       {plan, "   Verification\n", "plan approval"},
			"above plan's options":   {plan, "   Would you like to proceed?\n", "plan approval"},
			"under the permission":   {permission, " Do you want to proceed?\n", "permission prompt"},
		} {
			t.Run(name+", "+quoting, func(t *testing.T) {
				pane := claudeTrustEdited(t, tc.pane, tc.before, quote+"\n\n"+tc.before)
				if status, reason := NewClaude().Probe(pane); status != "waiting" || reason != tc.reason {
					t.Fatalf("Probe = (%q, %q), want (waiting, %s)", status, reason, tc.reason)
				}
				if got, ok := ReadTrustDialog(NewClaude(), pane); ok {
					t.Fatalf("ReadTrustDialog = %+v, want none", got)
				}
			})
		}
	}
}

// claudeQuestionAsking is the real question capture with another question and
// the options Continue and Stop, so that no option of its own says `Yes`.
func claudeQuestionAsking(t *testing.T, question string) string {
	t.Helper()
	pane := claudeTrustEdited(t, claudeTrustCapture(t, "waiting-question.txt"), "  Red or blue?\n", "  "+question+"\n")
	pane = claudeTrustEdited(t, pane, "❯ 1. Red\n       Choose red.", "❯ 1. Continue\n       Go on.")
	return claudeTrustEdited(t, pane, "  2. Blue\n       Choose blue.", "  2. Stop\n       Do not.")
}

// TestClaudeQuotedTrustAddsNothingToTheDialog (R514, R522): the `Yes, …` option,
// the unnumbered cursor and the hint of a quoted trust capture never complete
// another dialog's words, wherever in the dialog the quote is: the reason is the
// one the dialog has without it.
func TestClaudeQuotedTrustAddsNothingToTheDialog(t *testing.T) {
	permission := claudeTrustCapture(t, "waiting-permission.txt")
	plan := claudeTrustCapture(t, "waiting-plan.txt")
	question := claudeTrustCapture(t, "waiting-question.txt")
	cases := map[string]struct{ pane, before, reason string }{
		"permission, in an option's label": {permission, "   3. Yes, and switch", "permission prompt"},
		"permission, above its rule":       {permission, "● Sleeping 25 seconds", "permission prompt"},
		"plan, under its options":          {plan, "   ctrl+g to edit in nano", "plan approval"},
		"plan that says Do you want to proceed?": {
			claudeTrustEdited(t, plan, "   Verification\n", "   Do you want to proceed?\n\n   Verification\n"), "   Verification\n", "plan approval"},
		"plan that says enter to select": {
			claudeTrustEdited(t, plan, "   Verification\n", "   Press enter to select.\n\n   Verification\n"), "   Verification\n", "plan approval"},
		"question, in an option's description": {question, "    2. Blue\n", "question"},
		"question, cursor on its last option": {
			claudeTrustEdited(t, claudeTrustEdited(t, question, "❯ 1. Red", "  1. Red"), "  3. Type", "❯ 3. Type"), "    2. Blue\n", "question"},
		"question, wrapped hint": {
			claudeTrustEdited(t, question, "enter to select", "enter to\n  select"), "  ❯ 1. Red\n", "question"},
	}
	for _, ask := range claudeAskTexts {
		for _, before := range []string{"  " + ask, "  ❯ 1. Continue\n"} {
			cases["question that says "+ask+", before"+before] = struct{ pane, before, reason string }{claudeQuestionAsking(t, ask), before, "question"}
		}
	}
	for name, tc := range cases {
		for quoting, quote := range map[string]string{
			"no quote":     "",
			"with rule":    claudeQuotedTrust(t, "    ", true) + "\n\n",
			"without rule": claudeQuotedTrust(t, "    ", false) + "\n\n",
		} {
			t.Run(name+", "+quoting, func(t *testing.T) {
				pane := claudeTrustEdited(t, tc.pane, tc.before, quote+tc.before)
				if status, reason := NewClaude().Probe(pane); status != "waiting" || reason != tc.reason {
					t.Fatalf("Probe = (%q, %q), want (waiting, %s)", status, reason, tc.reason)
				}
				if got, ok := ReadTrustDialog(NewClaude(), pane); ok {
					t.Fatalf("ReadTrustDialog = %+v, want none", got)
				}
			})
		}
	}
}

// TestClaudeQuotedTrustNeverOffersYes (R514): a numbered dialog that asks a
// known ask but has no `Yes` option gets none from the trust capture it quotes.
func TestClaudeQuotedTrustNeverOffersYes(t *testing.T) {
	for _, ask := range claudeAskTexts {
		quote, options := claudeQuotedTrust(t, "  ", false)+"\n\n", " ❯ 1. Continue\n   2. Stop\n"
		for _, pane := range []string{" " + ask + "\n\n" + quote + options, quote + " " + ask + "\n" + options} {
			if status, reason := NewClaude().Probe(pane); status != "" {
				t.Errorf("%q: Probe = (%q, %q), want none", ask, status, reason)
			}
		}
	}
}

// TestClaudeAnsweredChoiceAboveNewerOutputIsHistory (R311): a numbered dialog
// left on the screen above newer output does not stand, so the region is cut at
// the bare prompt and the newer output decides.
func TestClaudeAnsweredChoiceAboveNewerOutputIsHistory(t *testing.T) {
	for _, dialog := range []string{"waiting.txt", "waiting-question.txt", "waiting-plan.txt"} {
		pane := readClaudeGolden(t, dialog) + readClaudeGolden(t, "starting.txt") + readClaudeGolden(t, "error.txt")
		if status, reason := NewClaude().Probe(pane); status != "error" || reason != "api error" {
			t.Errorf("%s: Probe = (%q, %q), want (error, api error)", dialog, status, reason)
		}
	}
}

// TestClaudeTrustDialogQuotedLastInAMessage (R514): a message that ends with the
// quoted dialog and its indented rule is not the dialog, even on a pane whose
// composer is not on the screen.
func TestClaudeTrustDialogQuotedLastInAMessage(t *testing.T) {
	pane := "● The dialog reads:\n\n" + claudeQuotedTrust(t, "  ", true) + "\n"
	if status, reason := NewClaude().Probe(pane); status != "" {
		t.Fatalf("Probe = (%q, %q), want none", status, reason)
	}
}

// TestClaudeTrustDialogQuotedByAnEditOrCreateDialog (R514): the file dialogs
// keep their own reason over a quoted trust capture and its rule.
func TestClaudeTrustDialogQuotedByAnEditOrCreateDialog(t *testing.T) {
	for _, tc := range []struct{ golden, before, reason string }{
		{"waiting-edit.txt", " Do you want to make this edit", "file edit confirmation"},
		{"waiting-create.txt", " Do you want to create", "file create confirmation"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			golden, err := os.ReadFile(filepath.Join("testdata", "probes", "claude", tc.golden))
			if err != nil {
				t.Fatal(err)
			}
			quoted := claudeTrustEdited(t, string(golden), tc.before, claudeQuotedTrust(t, " ", true)+"\n\n"+tc.before)
			for _, pane := range []string{quoted, quoted + "\n Esc to cancel · Tab to amend\n"} {
				if status, reason := NewClaude().Probe(pane); status != "waiting" || reason != tc.reason {
					t.Fatalf("Probe = (%q, %q), want (waiting, %s)", status, reason, tc.reason)
				}
				if got, ok := ReadTrustDialog(NewClaude(), pane); ok {
					t.Fatalf("ReadTrustDialog = %+v, want none", got)
				}
			}
		})
	}
}

// TestClaudeTrustDialogQuotedByAConfirmDialog (R514): a dialog that ends with
// the same key hint but offers other things is not the trust dialog it quotes,
// whether or not the quote brings its own rule.
func TestClaudeTrustDialogQuotedByAConfirmDialog(t *testing.T) {
	for name, rule := range map[string]bool{"with rule": true, "without rule": false} {
		t.Run(name, func(t *testing.T) {
			pane := strings.Repeat("─", 80) + "\n Send this text?\n\n" + claudeQuotedTrust(t, "   ", rule) +
				"\n\n ❯ Yes, send it\n   No, exit\n\n enter to confirm · esc to cancel\n"
			if _, reason := NewClaude().Probe(pane); reason == "folder trust" {
				t.Fatal("Probe reason = folder trust for a dialog that only quotes it")
			}
			if got, ok := ReadTrustDialog(NewClaude(), pane); ok {
				t.Fatalf("ReadTrustDialog = %+v, want none", got)
			}
		})
	}
}

// TestClaudeTrustDialogQuotedByAnotherTrustQuestion (R514): a dialog that offers
// to trust something else and ends with the same hint is not the folder-trust
// dialog it quotes.
func TestClaudeTrustDialogQuotedByAnotherTrustQuestion(t *testing.T) {
	for name, rule := range map[string]bool{"with rule": true, "without rule": false} {
		pane := strings.Repeat("─", 80) + "\n" + claudeQuotedTrust(t, "", rule) +
			"\n\n Use this server?\n\n ❯ No, exit\n   Yes, I trust this server\n\n enter to confirm · esc to cancel\n"
		if got, ok := ReadTrustDialog(NewClaude(), pane); ok {
			t.Errorf("%s: ReadTrustDialog = %+v, want none", name, got)
		}
	}
}

// TestClaudeTrustDialogOnANarrowOrShortPane (R514, R522): a wrapped key hint,
// and a rule that has scrolled off, leave the dialog the last content.
func TestClaudeTrustDialogOnANarrowOrShortPane(t *testing.T) {
	base := claudeTrustCapture(t, "waiting-trust-folder.txt")
	_, unruled, _ := strings.Cut(strings.TrimLeft(base, "\n"), "\n")
	for name, pane := range map[string]string{
		"wrapped hint":      claudeTrustEdited(t, base, "esc to cancel", "esc\n to cancel"),
		"rule scrolled off": unruled,
		"history above":     "● Trust this folder?\n\n⎿  done\n" + base,
		"dialogs above":     claudeTrustCapture(t, "waiting-permission.txt") + claudeTrustCapture(t, "waiting-question.txt") + base,
		"a prompt above":    claudeTrustCapture(t, "waiting-permission.txt") + base,
	} {
		t.Run(name, func(t *testing.T) {
			if status, reason := NewClaude().Probe(pane); status != "waiting" || reason != "folder trust" {
				t.Fatalf("Probe = (%q, %q), want (waiting, folder trust)", status, reason)
			}
			if _, ok := ReadTrustDialog(NewClaude(), pane); !ok {
				t.Fatal("ReadTrustDialog read no dialog")
			}
		})
	}
}
