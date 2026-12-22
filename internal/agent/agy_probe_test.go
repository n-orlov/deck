package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func agyGolden(t *testing.T, name string) string {
	t.Helper()
	pane, err := os.ReadFile(filepath.Join("testdata", "probes", "agy", name))
	if err != nil {
		t.Fatalf("read golden %s: %v", name, err)
	}
	return string(pane)
}

// agyIdleWithQuote is the captured idle pane with quoted at the end of its
// transcript and, when draft is given, that draft in the composer and the
// footer a draft leaves (the model's name only).
func agyIdleWithQuote(t *testing.T, quoted []string, draft []string) string {
	t.Helper()
	pane := agyGolden(t, "idle.txt")
	lines := strings.Split(strings.TrimRight(pane, "\n"), "\n")
	// The capture ends: rule, composer, rule, footer.
	n := len(lines)
	if n < 4 || lines[n-3] != ">" || !strings.HasPrefix(lines[n-1], "? for shortcuts") {
		t.Fatalf("golden does not end in an empty composer:\n%s", pane)
	}
	top, composer, bottom, footer := lines[n-4], []string{lines[n-3]}, lines[n-2], lines[n-1]
	if len(draft) > 0 {
		composer = []string{"> " + draft[0]}
		for _, line := range draft[1:] {
			composer = append(composer, "  "+line)
		}
		footer = strings.Replace(footer, "? for shortcuts", "               ", 1)
	}
	out := append([]string{}, lines[:n-4]...)
	out = append(out, quoted...)
	out = append(out, top)
	out = append(out, composer...)
	return strings.Join(append(out, bottom, footer), "\n")
}

func assertAgyIdle(t *testing.T, panes map[string]string, word string) {
	t.Helper()
	for name, pane := range panes {
		if !strings.Contains(pane, word) {
			t.Fatalf("%s: the quote is not in the pane:\n%s", name, pane)
		}
		if status, reason := NewAgy().Probe(pane); status != "idle" || reason != "composer ready" {
			t.Errorf("%s: Probe = (%q, %q), want (idle, composer ready)\n%s", name, status, reason, pane)
		}
	}
}

// TestAgyQuotedRunningWordsStayIdle pins R497: the working footer quoted in the
// transcript or the draft of an idle pane is no evidence of a turn.
func TestAgyQuotedRunningWordsStayIdle(t *testing.T) {
	footer := "esc to cancel                                   Gemini Hydrogen · high"
	assertAgyIdle(t, map[string]string{
		"transcript":     agyIdleWithQuote(t, []string{"  While it works the last line is:", "  " + footer}, nil),
		"draft":          agyIdleWithQuote(t, nil, []string{"why does the pane say", footer}),
		"one-line draft": agyIdleWithQuote(t, nil, []string{"esc to cancel does nothing"}),
		"draft holding a rule": agyIdleWithQuote(t, nil, []string{
			"a pasted pane:", strings.Repeat("─", 60), ">", strings.Repeat("─", 60), footer,
		}),
	}, "esc to cancel")
}

// TestAgyQuotedWaitingWordsStayIdle pins R497: a dialog's words quoted in the
// transcript or the draft of an idle pane are not a dialog.
func TestAgyQuotedWaitingWordsStayIdle(t *testing.T) {
	for _, file := range []string{"waiting-permission.txt", "waiting-question.txt", "waiting-trust.txt"} {
		t.Run(file, func(t *testing.T) {
			dialog := strings.Split(strings.TrimRight(agyGolden(t, file), "\n"), "\n")
			assertAgyIdle(t, map[string]string{
				"transcript": agyIdleWithQuote(t, dialog, nil),
				"draft":      agyIdleWithQuote(t, nil, append([]string{"what is this:"}, dialog...)),
			}, "↑/↓ Navigate")
		})
	}
}

// TestAgyWorkingFooterWithADraftIsRunning: a turn in flight stays running when
// the composer holds a draft, whatever the draft says.
func TestAgyWorkingFooterWithADraftIsRunning(t *testing.T) {
	pane := agyGolden(t, "running.txt")
	composer := "\n>\n"
	if !strings.Contains(pane, composer) {
		t.Fatalf("golden has no empty composer:\n%s", pane)
	}
	pane = strings.Replace(pane, composer, "\n> ↑/↓ Navigate · enter Confirm\n  Requesting permission for:\n", 1)
	if status, reason := NewAgy().Probe(pane); status != "running" || reason != "working indicator" {
		t.Fatalf("Probe = (%q, %q), want (running, working indicator)\n%s", status, reason, pane)
	}
}

// TestAgyPaneWithoutComposerFooterOrDialogHasNoVerdict: a starting screen and a
// menu no capture shows are not classified.
func TestAgyPaneWithoutComposerFooterOrDialogHasNoVerdict(t *testing.T) {
	for name, pane := range map[string]string{
		"blank":        "\n\n",
		"starting":     "Signing in...\n",
		"unknown menu": "Pick one\n> a\n  b\n  ↑/↓ Navigate · enter Confirm\n      Gemini Hydrogen · high\n",
	} {
		if status, reason := NewAgy().Probe(pane); status != "" || reason != "" {
			t.Errorf("%s: Probe = (%q, %q), want no verdict", name, status, reason)
		}
	}
}
