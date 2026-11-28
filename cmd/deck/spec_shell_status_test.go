package main

import (
	"regexp"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/notify"
)

// R444: a shell is never pane-classified (internal/agent/shell.go's Probe
// always declines and internal/service/reconcile.go never probes a shell row);
// its status comes from tmux liveness alone. No SPEC sentence may call a shell
// probe- or heuristic-classified, nor say an unattended shell never changes
// status, since a `-ctl wait` or `_hook`'s lazy pass promotes one with no TUI.
func TestSpecNeverCallsAShellPaneClassified(t *testing.T) {
	spec := readCtlSpec(t)
	if status, _ := agent.NewShell().Probe(" Do you trust the files in this folder?\n ❯ 1. Yes, proceed\n"); status != "" {
		t.Fatalf("the shell probe classified a screen as %q; this test's premise is gone", status)
	}
	banned := []*regexp.Regexp{
		regexp.MustCompile(`(?i)\(\x60bash\x60\)\s+are classified by pane heuristics`),
		regexp.MustCompile(`(?i)probe-classified shell`),
		regexp.MustCompile(`(?im)\| probe \(sampled\) \|[ \t]*$`),
		regexp.MustCompile(`(?i)unattended they change status`),
		regexp.MustCompile(`(?i)shell[^.|]{0,60}\b(is|are) (probe-classified|classified by pane heuristics|sampled by the probe)`),
		regexp.MustCompile(`tmux supplies liveness\s+and nothing more`),
	}
	for _, re := range banned {
		if loc := re.FindStringIndex(spec); loc != nil {
			t.Errorf("SPEC.md still has %q: %q", re.String(), spec[loc[0]:loc[1]])
		}
	}
}

// R444: each SPEC passage that names a shell's status draws the line between
// liveness promotion and the agent probe, and between a row-only change and an
// event-hook dispatch. The cases: §3's honest limitation, §3.4's wait, §8's
// adapter table, §10.4's dispatcher list and offers-nothing list, §10.3 limit 2.
func TestSpecDistinguishesShellLivenessFromProbeAndDispatch(t *testing.T) {
	spec := readCtlSpec(t)
	checks := []struct{ anchor, want string }{
		{"**Honest limitation to surface in the UI:**", "so it is never pane-classified"},
		{"**Honest limitation to surface in the UI:**", "Its status comes from\ntmux liveness alone"},
		{"**Honest limitation to surface in the UI:**", "a `-ctl wait` on it promotes a live\nshell from `starting` to `running`"},
		{"**Honest limitation to surface in the UI:**", "the TUI shows neither badge on its row"},
		{"- **`-ctl wait` needs no TUI.**", "the shell promotion is the one place tmux supplies more than liveness"},
		{"| **status** | **hooks → `deck _hook`** (live) |", "| **tmux liveness only**: never probed (its probe always declines)"},
		{"**Whichever deck process records the event**", "a shell is never probe-classified, §3"},
		{"Every other stored kind (", "`tmux.shell_live`"},
		{"2. **Probe-classified agents fire only while a TUI runs.**", "has no event source of its own (§8) and is never probed"},
		{"2. **Probe-classified agents fire only while a TUI runs.**", "a status change is not a\n   dispatch"},
		{"2. **Probe-classified agents fire only while a TUI runs.**", "A `-ctl wait` on the shell writes them to the row only, with no event and no event\n   hook (§3.4)"},
		{"2. **Probe-classified agents fire only while a TUI runs.**", "the promotion (`tmux.shell_live`) offers nothing"},
	}
	for _, c := range checks {
		if p := specParagraph(t, spec, c.anchor); !strings.Contains(p, c.want) {
			t.Errorf("paragraph of %q lacks %q:\n%s", c.anchor, c.want, p)
		}
	}
	// What the passages say about dispatch is what notify maps.
	if offered, ok := notify.OfferedKind("tmux.shell_live", "tmux pane is alive"); ok {
		t.Errorf("tmux.shell_live offers %q, but SPEC says it offers nothing", offered)
	}
	for stored, want := range map[string]string{"tmux.pane_dead": "error", "tmux.session_gone": "ended"} {
		if offered, ok := notify.OfferedKind(stored, ""); !ok || offered != want {
			t.Errorf("%s offers %q (%v), but SPEC says a shell death offers %q", stored, offered, ok, want)
		}
	}
}
