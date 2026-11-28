package main

import (
	"os"
	"strings"
	"testing"
)

func readCtlSpec(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("../../SPEC.md")
	if err != nil {
		t.Fatalf("read SPEC.md: %v", err)
	}
	return string(data)
}

// specParagraph returns the blank-line-delimited block holding anchor.
func specParagraph(t *testing.T, spec, anchor string) string {
	t.Helper()
	i := strings.Index(spec, anchor)
	if i < 0 {
		t.Fatalf("SPEC.md has no %q", anchor)
	}
	start := strings.LastIndex(spec[:i], "\n\n") + 1
	end := strings.Index(spec[i:], "\n\n")
	if end < 0 {
		end = len(spec) - i
	}
	return spec[start : i+end]
}

// R444: SPEC describes `-ctl wait` as an additional short-lived, session-scoped
// liveness/probe driver, so no sentence restricts reconcile or probing work to
// an open TUI or `_hook` while the code also runs it from `-ctl wait`.
func TestSpecNamesCtlWaitBesideEveryTUIOnlyProbeStatement(t *testing.T) {
	spec := readCtlSpec(t)
	anchors := []string{
		"Liveness is reconciled by whichever TUI is running",
		"which only run while a TUI is open",
		"pane heuristics belong to the TUI",
		"it applies only on the probing paths of the TUI",
		"no TUI and no `-ctl wait` running nothing collects",
		"next TUI tick, the next pass of a `-ctl wait`",
		"**Probe-classified agents fire only while a TUI runs.**",
		"its `error` event waits for the next TUI tick",
		"**Probe cadence when no TUI runs.**",
	}
	for _, anchor := range anchors {
		if p := specParagraph(t, spec, anchor); !strings.Contains(p, "`-ctl wait`") {
			t.Errorf("paragraph of %q does not name `-ctl wait`:\n%s", anchor, p)
		}
	}
}

func TestSpecCtlWaitDistinguishesShellLivenessFromAgentProbe(t *testing.T) {
	p := specParagraph(t, readCtlSpec(t), "- **`-ctl wait` needs no TUI.**")
	for _, want := range []string{
		"short-lived, session-scoped driver",
		"never\n  a daemon",
		"**liveness verdict**",
		"promotes a live `shell` row to `running`",
		"**agent pane probe**",
		"scoped to the one session",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("-ctl wait paragraph lacks %q", want)
		}
	}
}

func TestSpecStillPromisesNoDaemonAndNoBackgroundProbing(t *testing.T) {
	spec := readCtlSpec(t)
	for _, want := range []string{
		"**a\ndaemon or any listener**",
		"No daemon. Nothing runs when you",
		"**No daemon, by construction.**",
		"never a daemon, and nothing runs it periodically in the background",
		"nothing schedules it in the background",
		"allow an opt-in periodic probe (which reintroduces something daemon-shaped)?",
	} {
		if !strings.Contains(spec, want) {
			t.Errorf("SPEC.md lost the no-daemon promise %q", want)
		}
	}
	// The wait paragraph never promises a daemon or periodic background work.
	p := specParagraph(t, spec, "- **`-ctl wait` needs no TUI.**")
	for _, banned := range []string{"periodic", "background probe", "runs as a daemon"} {
		if strings.Contains(p, banned) {
			t.Errorf("-ctl wait paragraph promises %q", banned)
		}
	}
}
