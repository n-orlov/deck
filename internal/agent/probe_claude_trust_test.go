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
	const title, option = " Trust this folder?\n", "   Yes, I trust this folder\n"
	for name, pane := range map[string]string{
		"title only":       title,
		"option only":      option,
		"option first":     option + title,
		"title no query":   " Trust this folder\n" + option,
		"newer output":     title + option + "● Done.\n",
		"other title":      " Do you Trust this folder?\n" + option,
		"option mid-line":  title + " say Yes, I trust this folder\n",
		"transcript title": "● Trust this folder?\n" + option,
	} {
		t.Run(name, func(t *testing.T) {
			if status, _ := NewClaude().Probe(pane); status == "waiting" {
				t.Fatalf("Probe(%q) = waiting", pane)
			}
		})
	}
}
