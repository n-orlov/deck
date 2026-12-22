package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func qwenGolden(t *testing.T, name string) string {
	t.Helper()
	pane, err := os.ReadFile(filepath.Join("testdata", "probes", "qwen", name))
	if err != nil {
		t.Fatalf("read golden %s: %v", name, err)
	}
	return string(pane)
}

// replaceOnce replaces old in pane, failing when the golden no longer holds it.
func replaceOnce(t *testing.T, pane, old, with string) string {
	t.Helper()
	if !strings.Contains(pane, old) {
		t.Fatalf("golden does not hold %q:\n%s", old, pane)
	}
	return strings.Replace(pane, old, with, 1)
}

// qwenIdleWithQuote is the captured idle pane with quoted as the end of its
// reply, one blank line above the composer, and draft in the composer.
func qwenIdleWithQuote(t *testing.T, quoted []string, draft []string) string {
	t.Helper()
	pane := qwenGolden(t, "idle.txt")
	lines := strings.Split(pane, "\n")
	top := qwenComposerTop(lines)
	if top < 1 {
		t.Fatalf("golden has no composer:\n%s", pane)
	}
	out := append([]string{}, lines[:top]...)
	out = append(out, quoted...)
	out = append(out, "", lines[top])
	rest := lines[top+1:]
	if len(draft) > 0 {
		out = append(out, "  > "+draft[0])
		for _, line := range draft[1:] {
			out = append(out, "    "+line)
		}
		rest = rest[1:]
	}
	return strings.Join(append(out, rest...), "\n")
}

// TestQwenQuotedRunningWordsStayIdle pins R492: the working line quoted in the
// transcript or the draft of an idle pane is no evidence of a turn.
func TestQwenQuotedRunningWordsStayIdle(t *testing.T) {
	working := ".. (3s · ↑ 51 tokens · esc to cancel)"
	panes := map[string]string{
		"transcript": qwenIdleWithQuote(t, []string{"  ◆︎ While it works the pane shows:", "    " + working}, nil),
		"draft":      qwenIdleWithQuote(t, nil, []string{"why does it say", working}),
		"draft holding a rule": qwenIdleWithQuote(t, nil, []string{
			"a pasted pane:", working, strings.Repeat("─", 72), "Enter to steer · Ctrl+Q to queue",
		}),
		"one-line draft": qwenIdleWithQuote(t, nil, []string{"explain " + working}),
	}
	for name, pane := range panes {
		if !strings.Contains(pane, "esc to cancel)") {
			t.Fatalf("%s: the quote is not in the pane:\n%s", name, pane)
		}
		if status, reason := NewQwen().Probe(pane); status != "idle" || reason != "composer ready" {
			t.Errorf("%s: Probe = (%q, %q), want (idle, composer ready)\n%s", name, status, reason, pane)
		}
	}
}

// TestQwenQuotedWaitingWordsStayIdle pins R492: a dialog's words quoted in the
// transcript or the draft of an idle pane are not a dialog.
func TestQwenQuotedWaitingWordsStayIdle(t *testing.T) {
	waiting := "⠏ Waiting for user confirmation..."
	panes := map[string]string{
		"transcript": qwenIdleWithQuote(t, []string{"  ◆︎ A dialog reads:", "   Allow execution of: 'sleep'?", "   › 1. Yes, allow once", "  " + waiting}, nil),
		"draft":      qwenIdleWithQuote(t, nil, []string{"what is this:", "Allow execution of: 'sleep'?", waiting}),
	}
	for name, pane := range panes {
		if !strings.Contains(pane, "Waiting for user confirmation...") {
			t.Fatalf("%s: the quote is not in the pane:\n%s", name, pane)
		}
		if status, reason := NewQwen().Probe(pane); status != "idle" || reason != "composer ready" {
			t.Errorf("%s: Probe = (%q, %q), want (idle, composer ready)\n%s", name, status, reason, pane)
		}
	}
}

// TestQwenWorkingLineBesideADraftIsRunning: a turn in flight stays running when
// the composer holds a draft, whatever the draft says.
func TestQwenWorkingLineBesideADraftIsRunning(t *testing.T) {
	pane := replaceOnce(t, qwenGolden(t, "running.txt"), "  >   Type your message or @path/to/file",
		"  > Waiting for user confirmation...\n    "+strings.Repeat("─", 40))
	if status, reason := NewQwen().Probe(pane); status != "running" || reason != "working indicator" {
		t.Fatalf("Probe = (%q, %q), want (running, working indicator)\n%s", status, reason, pane)
	}
}

// TestQwenPaneWithoutComposerOrDialogHasNoVerdict: a mode rule with no top
// rule (a draft that filled the pane) and a pane with neither give no verdict.
func TestQwenPaneWithoutComposerOrDialogHasNoVerdict(t *testing.T) {
	for name, pane := range map[string]string{
		"blank":                 "\n\n",
		"starting":              "Loading...\n",
		"top rule scrolled off": "    more draft\n  ──── ⏸ Ask permissions (shift + tab to cycle) ──\n  ➜ work\n",
	} {
		if status, reason := NewQwen().Probe(pane); status != "" || reason != "" {
			t.Errorf("%s: Probe = (%q, %q), want no verdict", name, status, reason)
		}
	}
}
