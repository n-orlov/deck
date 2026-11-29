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
		"recorded on the next TUI tick, the\n  next pass of a `-ctl wait`",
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

// R444: a `-ctl wait` detects status but never dispatches an event hook (its
// pass sets NoEvents, internal/service/session_watch.go), so no paragraph may
// put a wait among the processes that dispatch, and each paragraph that names
// a wait beside the unattended event-hook paths says it writes the row only.
// The cases: the crash paragraph's retained crash and its clean disappearance
// (§7), §10.4's dispatcher list, and §10.3's "process death" limit.
func TestSpecNeverHasCtlWaitDispatchTheEventHook(t *testing.T) {
	spec := readCtlSpec(t)
	crash := specParagraph(t, spec, "- **Crash detection is not instantaneous when unattended.**")
	for _, want := range []string{
		"Status detection and event dispatch part ways here.",
		"A TUI or a `_hook` that records the\n  `error` writes its event row and dispatches its event hook (§10.4).",
		"A `-ctl wait` that gets\n  there first writes the `error`, `pane_exit_status` and `crash_tail` to the session row only:\n  no `events` row, no audit transition line and no event-hook spawn",
		"no later TUI tick or `_hook` records an event for that crash either,\n  so its event hook is never offered",
		"a TUI or `_hook` that\n  records it offers `ended`, and a `-ctl wait` that records it writes the row only.",
	} {
		if !strings.Contains(crash, want) {
			t.Errorf("crash paragraph lacks %q:\n%s", want, crash)
		}
	}
	for _, banned := range []string{
		"the transition to `error` — and its event hook — happens",
		"the process that records the `error`\n  dispatches its event hook",
	} {
		if strings.Contains(crash, banned) {
			t.Errorf("crash paragraph still has a wait dispatching the event hook: %q", banned)
		}
	}

	who := specParagraph(t, spec, "**Whichever deck process records the event**")
	if !strings.Contains(who, "`deck -ctl wait` is never one of these processes") ||
		!strings.Contains(who, "so it has nothing to dispatch and spawns no event hook (§3.4)") {
		t.Errorf("§10.4 does not exclude `-ctl wait` from the dispatchers:\n%s", who)
	}

	death := specParagraph(t, spec, "3. **Process death is detected late.**")
	if !strings.Contains(death, "A `-ctl wait` on that session can record the `error` sooner, but on the row only, with no\n   event and no event hook, and a crash a wait recorded first is never offered later (§7).") {
		t.Errorf("§10.3 limit 3 does not say a wait's crash verdict is row-only:\n%s", death)
	}

	wait := specParagraph(t, spec, "- **`-ctl wait` needs no TUI.**")
	if !strings.Contains(wait, "no event-hook spawn") {
		t.Errorf("-ctl wait paragraph no longer says it spawns no event hook:\n%s", wait)
	}
}

// R434: `new --wait` with a delivered message does not take an idle row left by
// the agent's start (nor a probe's idle of the screen before its turn is under
// way) for the end of that message's turn, and takes the pane probe's view of
// the turn, with its transcript's reply, when its hooks (or only its end hook)
// never reach deck.
func TestSpecNewWaitNamesTheOwnTurnRule(t *testing.T) {
	p := specParagraph(t, readCtlSpec(t), "**`--wait`** blocks, after the message is delivered")
	for _, want := range []string{
		"only once the turn of the message just delivered has ended",
		"The turn has begun at its first sign",
		"`probe.running` event, or a pass of this wait whose pane probe\n  finds the agent working",
		"it is the boundary of that turn",
		"does not hide a working sample of the turn itself",
		"with no `stop` hook and no transcript reply needed",
		"A working\n  sample of this wait is dated by the moment its probe sampled the pane, not by the row's `status_at`",
		"or is `idle` while a later pass of this wait reads the pane `idle`",
		"is dated by the moment its\n  capture of the pane was issued, never by the moment the capture returned",
		"dated at or before that event's moment",
		"or one in the hook's own millisecond, which cannot be ordered after it",
		"the `idle` sample dated after that working sample",
		"`stop_failure` event follows that sign",
		"`idle` by a probe taken after a probe saw the agent working in that turn",
		"when the agent's transcript holds an assistant message and a pane\n  probe taken after that message was read reads `idle`, whether or not a `user_prompt_submitted` event exists",
		"whose end hook was missed, shows neither a `stop` event nor a working probe",
		"Neither a probe's `idle` alone nor an assistant message alone is the end",
		"or whose end hook alone is missed, still ends the wait on what the pane probe saw",
		"`wait` itself takes the\n  row's `idle` as it finds it",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("new --wait paragraph lacks %q", want)
		}
	}
}

// SPEC §7: a probe verdict is dated by the moment its capture was issued
// (TestProbeVerdictIsDatedWhenItsCaptureWasIssued), which §3.4's own-turn rule
// orders against the prompt hook.
func TestSpecDatesAProbeVerdictByItsCapture(t *testing.T) {
	p := specParagraph(t, readCtlSpec(t), "**A probe verdict is dated by its capture.**")
	for _, want := range []string{
		"takes its moment when it issues the pane\n  capture, before the capture runs",
		"its `probe.*` event's `at`",
		"a capture that began before a hook and returned after it is never dated after the hook",
		"a verdict dated before the row's `status_at`",
		"leaves the row\n  untouched",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("§7 probe-dating paragraph lacks %q", want)
		}
	}
}

// SPEC §3.4: the first-turn wait's --timeout covers the transcript inspection
// (TestNewWaitDeadlineCoversATranscriptReadInFlight; the lookup's own stop is
// TestPiLookupStopsScanningEntriesOnceDone and TestCodexLookupStopsWalkingOnceDone;
// its never blocking on a non-directory is TestCodexDirectoryWalkSkipsYearLevelFIFO
// and the other cases in internal/agent/transcript_lookup_nonblocking_test.go).
func TestSpecNewWaitDeadlineCoversTranscriptInspection(t *testing.T) {
	spec := readCtlSpec(t)
	for _, want := range []string{
		"store write or transcript inspection (the lookup of the agent's transcript, the read of its file and the parse of what was read",
		"a transcript inspection is told to stop and its caller released at that moment",
		"the lookup lists and scans no further directory entry, and the read reads and parses no further chunk or line",
		"a reply it would have found a moment later is never accepted as the turn's end",
		"the lookup descends only into directories and opens each without blocking, so a FIFO, device or file where a directory would be is passed over, never waited on",
	} {
		if !strings.Contains(spec, want) {
			t.Errorf("SPEC §3.4 lacks %q", want)
		}
	}
}

// SPEC §3.4: a stop is ordered against the delivered prompt by its own moment,
// insertion order breaking a tie (TestNewWaitOrdersEvidenceByItsMomentNotItsCommit,
// TestFirstTurnVerdictReadsOnlyEvidenceOfTheTurn,
// TestFirstTurnProgressReadsOnlyTheSessionsOwnPromptAndStop,
// TestProbeOlderThanTheRowLosesToIt).
func TestSpecOrdersAStopAgainstThePromptByItsMoment(t *testing.T) {
	spec := readCtlSpec(t)
	for _, want := range []string{
		"dated before it however late it committed",
		"one dated in the prompt's own millisecond is ordered by insertion, so one\n  inserted after it ends the turn",
		"A `stop` or `stop_failure` dated after the prompt event is the turn's however early\n  its write committed",
	} {
		if !strings.Contains(spec, want) {
			t.Errorf("§3.4 lacks %q", want)
		}
	}
}

// R434, R444: SPEC §3.4 says a status dated before the prompt event is no
// outcome of the delivered turn, and what decides it instead
// (TestNewWaitHoldsAStatusDatedBeforeThePrompt,
// TestNewWaitJudgesTheTurnByMomentWhateverCommitsLate,
// TestNewWaitTurnOutcomeTakesTheTurnsOwnEventOverAnOlderRow and
// TestNewWaitTurnsOwnStopOutranksALatePrePromptProbeRow pin the runtime).
func TestSpecHoldsAStatusDatedBeforeThePrompt(t *testing.T) {
	spec := readCtlSpec(t)
	for _, want := range []string{
		"The same boundary holds for `waiting` and `error`",
		"`waiting` or `error` status whose `status_at` is before the prompt event's moment is no outcome of the\n  delivered turn",
		"the newest `stop` (`idle`),\n  `stop_failure` (`error`) or question",
		"`stopped` ends it whatever its date",
		"orders the turn's evidence by the moment each piece was taken,\n  never by the moment its write committed",
		"a status dated no later than it, a start-up hook or probe\n  committed after it included, does not replace it",
		"a working or `idle` sample this wait took is evidence of its own moment",
	} {
		if !strings.Contains(spec, want) {
			t.Errorf("§3.4 lacks %q", want)
		}
	}
}
