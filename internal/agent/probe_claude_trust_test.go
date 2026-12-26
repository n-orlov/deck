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

// TestClaudeTrustDialogOnANarrowOrShortPane (R514, R522): a wrapped key hint,
// and a rule that has scrolled off, leave the dialog the last content.
func TestClaudeTrustDialogOnANarrowOrShortPane(t *testing.T) {
	base := claudeTrustCapture(t, "waiting-trust-folder.txt")
	_, unruled, _ := strings.Cut(strings.TrimLeft(base, "\n"), "\n")
	for name, pane := range map[string]string{
		"wrapped hint":      claudeTrustEdited(t, base, "esc to cancel", "esc\n to cancel"),
		"rule scrolled off": unruled,
		"history above":     "● Trust this folder?\n\n⎿  done\n" + base,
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
