package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// copilotCapture is a pane of real copilot 1.0.93, 80 columns wide, captured
// with its styles.
func copilotCapture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "composer", "copilot", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// R538 line 9: Copilot's prompt gate over the probe captures. An empty composer
// is ready; a draft, a dialog and a screen it does not know are not.
func TestCopilotPromptReady(t *testing.T) {
	rule := strings.Repeat("─", 40) + "\n"
	frame := " /tmp/work\n" + rule + "❯\n" + rule
	cases := []struct {
		name, screen string
		ready        bool
	}{
		{"idle.txt", "", true},
		{"idle-wrapped-80.txt", "", true},
		{"allow-all-footer.txt", "", true},
		{"warning.txt", "", true},
		{"working.txt", "", true},
		{"working-edit-prompt.txt", "", true},
		{"error.txt", "", true},
		{"idle-draft.txt", "", false},
		{"permission.txt", "", false},
		{"question.txt", "", false},
		{"trust.txt", "", false},
		{"blank", "\n\n", false},
		{"shell", "$ ls\n$ \n", false},
		{"a composer under an unknown footer", frame + " something else\n", false},
		{"a styled draft", frame + "\x1b[2m" + rule + "\x1b[0m❯ half\n" + rule + " Interactive · / commands\n", false},
		{"a styled empty composer", "\x1b[2m" + rule + "\x1b[0m❯\n\x1b[2m" + rule + "\x1b[0m \x1b[1m←\x1b[0m open · Interactive · \x1b[1m/\x1b[0m commands\n", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			screen := tc.screen
			if screen == "" {
				screen = copilotPane(t, tc.name)
			}
			if ready, gated := PromptReady(NewCopilot(), screen); !gated || ready != tc.ready {
				t.Fatalf("ready = %v, gated = %v, want %v", ready, gated, tc.ready)
			}
		})
	}
}

// R538 lines 8 and 10 for Copilot: the composer as the real CLI draws it, a
// wrapped command, the cursor's row under a full line and a typed line break.
func TestCopilotComposerOfRealCaptures(t *testing.T) {
	long := "/rename alpha bravo charlie delta echo foxtrot golf hotel india juliett kilo lima mike november oscar papa quebec"
	full := "/rename " + strings.Repeat("n", 67)
	cases := []struct {
		capture, command string
		width            int
		want             ComposerHolding
	}{
		{"empty", "/rename new name", 80, ComposerEmpty},
		{"draft", "/rename new name", 80, ComposerOther},
		{"command-wrapped", long, 80, ComposerCommand},
		{"command-full-line", full, 80, ComposerCommand},
		{"command-full-line", full, 0, ComposerOther},
		{"command-line-break", "/rename new name", 80, ComposerOther},
	}
	for _, tc := range cases {
		lines, ok := ReadComposer(NewCopilot(), copilotCapture(t, tc.capture), tc.width)
		if !ok {
			t.Fatalf("%s: no composer", tc.capture)
		}
		if got := ComposerHolds(lines, tc.command); got != tc.want {
			t.Errorf("%s at width %d: holding %d of %q, want %d", tc.capture, tc.width, got, lines, tc.want)
		}
	}
	if lines, ok := NewCopilot().Composer(copilotCapture(t, "shell-mode")); ok {
		t.Errorf("shell mode read as a composer: %q", lines)
	}
}

// What is typed stays text, whatever it looks like.
func TestCopilotComposerKeepsTypedFrameCharacters(t *testing.T) {
	rule := strings.Repeat("─", 40)
	for _, composer := range []string{
		"❯ /rename x |", "❯ /rename x │", "❯ /rename x\n  ❯", "❯ /rename x\n  " + rule, "❯ ❯ /rename x", "❯  /rename x", "❯ /rename x\ny",
	} {
		lines, ok := NewCopilot().Composer("● done\n" + rule + "\n" + composer + "\n" + rule + "\n · / commands\n")
		if !ok {
			t.Fatalf("%q: no composer", composer)
		}
		if got := ComposerHolds(lines, "/rename x"); got != ComposerOther {
			t.Errorf("%q: holding %d of %q, want other text", composer, got, lines)
		}
	}
}

// The pane is read with its styles, which must not hide a dialog.
func TestCopilotDialogIsSeenThroughStyles(t *testing.T) {
	screen := "Do you want \x1b[1mto \x1b[0mrun this command?\n\x1b[1m↑/↓\x1b[0m to navigate · \x1b[1menter\x1b[0m to select · esc to cancel\n"
	if !NewCopilot().DialogFocused(screen) {
		t.Fatal("a styled permission dialog was not seen")
	}
	if ComposerClearer(NewCopilot()).ClearComposer()[0] != "\x15" {
		t.Fatal("Copilot's composer is not cleared with Ctrl-U")
	}
}
