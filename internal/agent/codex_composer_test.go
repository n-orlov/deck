package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// codexCapture is a real codex-cli 0.171.0 pane, 80 columns wide, captured with
// its styles. Every one holds an old turn that reads like the placeholder.
func codexCapture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "composer", "codex", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// R538 lines 8 and 10 for Codex: the composer is the last "›" line with its
// further lines, never an old turn, the footer or the cursor's own row.
func TestCodexComposerReadsRealPanes(t *testing.T) {
	const wrapped = "/rename a rather long name that wraps onto a second line abcdefghijklmnopqrstuvwxyz0123456789"
	full := "/rename " + strings.Repeat("n", 69)
	for _, tc := range []struct {
		capture, command string
		width            int
		want             ComposerHolding
		ready            bool
	}{
		{"empty", "/rename x", 80, ComposerEmpty, true},
		{"draft", "/rename x", 80, ComposerOther, false},
		{"command-wrapped", wrapped, 80, ComposerCommand, false},
		{"command-full-line", full, 80, ComposerCommand, false},
		// The same rows under a shorter text are a typed line break.
		{"command-line-break", "/rename new name", 80, ComposerOther, false},
		// A pane that does not say its width keeps every empty row.
		{"command-full-line", full, 0, ComposerOther, false},
	} {
		screen := codexCapture(t, tc.capture)
		lines, ok := ReadComposer(NewCodex(), screen, tc.width)
		if !ok {
			t.Fatalf("%s: no composer", tc.capture)
		}
		if got := ComposerHolds(lines, tc.command); got != tc.want {
			t.Errorf("%s at width %d holds %q: %v, want %v", tc.capture, tc.width, lines, got, tc.want)
		}
		if got, _ := PromptReady(NewCodex(), screen); got != tc.ready {
			t.Errorf("%s: PromptReady = %v, want %v", tc.capture, got, tc.ready)
		}
	}
	if lines, ok := NewCodex().Composer(codexCapture(t, "shell-mode")); ok {
		t.Errorf("shell mode read as a composer: %q", lines)
	}
}

// Only what Codex draws is taken off the composer: the same characters typed
// are text. A dialog has the keyboard, and a screen with no footer is read to
// its last line.
func TestCodexComposerHoldsExactlyWhatWasTyped(t *testing.T) {
	const command = "/rename new name"
	footer := "\n\n  fake-model default · /tmp/work\n"
	for _, tc := range []struct {
		name, composer string
		want           ComposerHolding
	}{
		{"the command", "› " + command + footer, ComposerCommand},
		{"a pipe after it", "› " + command + " |" + footer, ComposerOther},
		{"a second glyph", "› › " + command + footer, ComposerOther},
		{"a space before it", "›  " + command + footer, ComposerOther},
		{"wrapped", "› /rename new\n  name" + footer, ComposerCommand},
		{"a border under it", "› " + command + "\n  │" + footer, ComposerOther},
		{"text after a line break", "› " + command + "\n\n  and mine" + footer, ComposerOther},
		{"no footer", "› " + command + "\n", ComposerCommand},
		{"faint hint", "› \x1b[2mAsk Codex to do anything\x1b[0m" + footer, ComposerEmpty},
	} {
		lines, ok := NewCodex().Composer("• done\n\n" + tc.composer)
		if !ok {
			t.Fatalf("%s: no composer", tc.name)
		}
		if got := ComposerHolds(lines, command); got != tc.want {
			t.Errorf("%s: %q = %v, want %v", tc.name, lines, got, tc.want)
		}
	}
	dialog := "› " + command + "\n\n  \x1b[1mPress enter\x1b[0m to confirm or esc to cancel\n"
	if _, ok := NewCodex().Composer(dialog); ok || !DialogFocused(NewCodex(), dialog) {
		t.Error("a styled dialog was read as a composer")
	}
}
