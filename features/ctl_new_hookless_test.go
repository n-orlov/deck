package features

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/cucumber/godog"

	"github.com/n-orlov/deck/internal/testexec"
)

// registerCtlNewHooklessSteps drives `-ctl new --wait` against an agent whose
// hooks never reach deck, so only the wait's own pane probe sees its turn.
func registerCtlNewHooklessSteps(sc *godog.ScenarioContext) {
	sc.Step(`^the long-running fake "codex" agent whose prompt and stop hooks never reach deck is on PATH for deck runs$`, ctlHooklessFakeCodexOnPATH)
	sc.Step(`^the deck config probes and captures agent panes every second$`, ctlConfigCapturesEverySecond)
	sc.Step(`^the fake "claude" agent that shows the folder-trust dialog is on PATH for deck runs$`, ctlTrustingFakeClaudeOnPATH)
	sc.Step(`^the fake "claude" agent's folder-trust dialog received no key$`, ctlFakeClaudeTrustDialogGotNoKey)
	sc.Step(`^the fake "claude" agent that shows the folder-trust dialog, then holds after SessionStart, is on PATH for deck runs$`, ctlHoldingTrustingFakeClaudeOnPATH)
	sc.Step(`^I run deck with the arguments "([^"]*)" and a pipe on stdin, releasing the fake "claude" agent session "([^"]+)" holds once deck is still waiting after (\d+) ms$`, ctlRunWhileTrustedClaudeHeld)
	sc.Step(`^the fake "claude" agent's folder-trust dialog received one Down and one Enter$`, ctlFakeClaudeTrustDialogGotDownEnter)
	sc.Step(`^I run deck -ctl new for a "([a-z]+)" session named "([^"]+)" with the arguments "([^"]*)" and the agent's pane ends its turn once the session is running$`, ctlRunNewPaneEndsTurn)
	sc.Step(`^the long-running fake "claude" agent whose prompt and stop hooks never reach deck is on PATH for deck runs$`, ctlHooklessFakeClaudeOnPATH)
	sc.Step(`^the long-running fake "claude" agent that writes its reply only when its Stop hook fires is on PATH for deck runs$`, ctlReplyOnStopFakeClaudeOnPATH)
	sc.Step(`^the long-running fake "claude" agent whose stop hook never reaches deck is on PATH for deck runs$`, ctlStopLessFakeClaudeOnPATH)
	sc.Step(`^the deck config probes and captures agent panes every second, the fake agent rendering the claude probe corpus$`, ctlConfigCapturesEverySecondWithCorpus)
	sc.Step(`^I run deck -ctl new for a "([a-z]+)" session named "([^"]+)" with the arguments "([^"]*)" and the agent's pane shows "([^"]+)" while the session is ([a-z]+), then "([^"]+)" once deck has waited (\d+) seconds$`, ctlRunNewPaneScreens)
	sc.Step(`^I run deck -ctl new for a "([a-z]+)" session named "([^"]+)" with the arguments "([^"]*)" and the agent's pane shows "([^"]+)" once the session is created$`, ctlRunNewPaneShows)
	sc.Step(`^I run deck -ctl new for a "([a-z]+)" session named "([^"]+)" with the arguments "([^"]*)" and the agent's pane shows "([^"]+)" once the session is running, then the agent fires "([A-Za-z]+)" once deck has waited (\d+) seconds on the idle row$`, ctlRunNewStaleIdleThenHook)
}

// ctlHooklessFakeCodexOnPATH installs the long-running fake codex behind a
// wrapper that rewrites deck's UserPromptSubmit and Stop hook overrides to run
// `true`: the fixture still fires both, but neither reaches deck, so the
// session's turn is seen only by the pane probe. SessionStart still runs, so
// the session adopts its conversation and its transcript can be read.
func ctlHooklessFakeCodexOnPATH(ctx context.Context) error {
	if err := ctlFakeAgentOnPATH(ctx, "codex", true); err != nil {
		return err
	}
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	realBinary := filepath.Join(h.agentPATHDir, "fake-codex-real")
	script := "#!/bin/sh\n" +
		"for a; do shift\n" +
		"  case \"$a\" in\n" +
		"    hooks.UserPromptSubmit=*) a='hooks.UserPromptSubmit=[{hooks=[{type=\"command\",command=\"true\"}]}]' ;;\n" +
		"    hooks.Stop=*) a='hooks.Stop=[{hooks=[{type=\"command\",command=\"true\"}]}]' ;;\n" +
		"  esac\n" +
		"  set -- \"$@\" \"$a\"\n" +
		"done\n" +
		"FAKE_CODEX_COMMANDS=1 exec \"" + realBinary + "\" \"$@\"\n"
	if err := testexec.WriteFile(filepath.Join(h.agentPATHDir, "codex"), []byte(script), 0o700); err != nil {
		return fmt.Errorf("write the hookless codex wrapper: %w", err)
	}
	return nil
}

// ctlConfigCapturesEverySecond writes stale_after = 1 and capture_min_interval
// = 1 (both keys' schema minimum) to the scenario's config.toml, so the scoped
// wait samples a fresh row's pane within about a second rather than after the
// 45 s and 5 s defaults.
func ctlConfigCapturesEverySecond(ctx context.Context) error {
	h, err := scenarioHarness(ctx)
	if err != nil {
		return err
	}
	path := filepath.Join(h.Home, "config.toml")
	if err := os.WriteFile(path, []byte("stale_after = 1\ncapture_min_interval = 1\n"), 0o600); err != nil {
		return fmt.Errorf("write scenario config.toml: %w", err)
	}
	return nil
}

// ctlRunNewPaneEndsTurn runs `-ctl new ... --wait` and, once the session reads
// running, tells the fake agent's pane to end its turn (its "stop" command:
// the Stop hook, which never runs here, then the idle screen). deck must still
// be waiting while the session runs; the settled pane is what ends the wait.
func ctlRunNewPaneEndsTurn(ctx context.Context, kind, name, args string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	argv, err := ctlNewArgv(h, kind, name, args)
	if err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- ctlRunDeckInput(ctx, argv, false, "") }()
	fail := func(err error) error {
		select {
		case <-done:
		case <-time.After(ctlRunDeadline + 5*time.Second):
		}
		return err
	}
	if err := ctlWaitForStatus(ctx, h, name, "running", done); err != nil {
		return fail(err)
	}
	select {
	case err := <-done:
		return errors.Join(fmt.Errorf("deck exited while session %q was running its first turn: %+v", name, h.ctlLast), err)
	case <-time.After(500 * time.Millisecond):
	}
	slug, err := sessionSlugByName(h, name)
	if err != nil {
		return fail(err)
	}
	if err := ctlPaneEndTurn(ctx, h, "deck_"+slug); err != nil {
		return fail(err)
	}
	return <-done
}

// ctlPaneEndTurn tells the fake codex in target to end its turn and, once its
// pane shows the settled screen, drops the pane's scrollback. Real codex
// redraws its working indicator in place, so a finished turn leaves no
// "esc to interrupt" behind; the fixture clears its screen instead, which tmux
// keeps in the history the probe reads, so the history is cleared to match.
func ctlPaneEndTurn(ctx context.Context, h *ScenarioHarness, target string) error {
	request, _ := json.Marshal(map[string]any{"command": "stop", "message": "turn settled"})
	if _, err := tmuxOutput(ctx, h, "send-keys", "-t", target, "-l", string(request)); err != nil {
		return err
	}
	if _, err := tmuxOutput(ctx, h, "send-keys", "-t", target, "Enter"); err != nil {
		return err
	}
	deadline := time.Now().Add(ctlNewObserveDeadline)
	for {
		captured, err := tmuxOutput(ctx, h, "capture-pane", "-p", "-t", target)
		if err != nil {
			return err
		}
		screen := string(captured)
		if strings.Contains(screen, "• turn settled") && !strings.Contains(screen, "esc to interrupt") {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the pane of %s never showed its settled turn:\n%s", target, screen)
		}
		time.Sleep(20 * time.Millisecond)
	}
	_, err := tmuxOutput(ctx, h, "clear-history", "-t", target)
	return err
}

// ctlHooklessFakeClaudeOnPATH installs the long-running fake claude behind a
// wrapper that renames the UserPromptSubmit and Stop hooks in deck's
// --settings, so the fixture fires neither: the session's turn (its prompt and
// reply, written to the transcript at launch) is seen by no hook at all, as a
// turn that ran between two probe samples.
func ctlHooklessFakeClaudeOnPATH(ctx context.Context) error {
	if err := ctlFakeAgentOnPATH(ctx, "claude", true); err != nil {
		return err
	}
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	realBinary := filepath.Join(h.agentPATHDir, "fake-claude-real")
	script := "#!/bin/sh\n" +
		"for a; do shift\n" +
		"  a=$(printf '%s' \"$a\" | sed 's/\"UserPromptSubmit\"/\"UserPromptSubmitUnwired\"/; s/\"Stop\"/\"StopUnwired\"/')\n" +
		"  set -- \"$@\" \"$a\"\n" +
		"done\n" +
		"FAKE_CLAUDE_COMMANDS=1 exec \"" + realBinary + "\" \"$@\"\n"
	if err := testexec.WriteFile(filepath.Join(h.agentPATHDir, "claude"), []byte(script), 0o700); err != nil {
		return fmt.Errorf("write the hookless claude wrapper: %w", err)
	}
	return nil
}

// ctlConfigCapturesEverySecondWithCorpus is ctlConfigCapturesEverySecond with
// FAKE_AGENT_FIXTURE_DIR set to the claude probe corpus, so the fake's
// "fixture" pane command renders a real Claude screen.
func ctlConfigCapturesEverySecondWithCorpus(ctx context.Context) error {
	h, err := scenarioHarness(ctx)
	if err != nil {
		return err
	}
	root, err := repositoryRoot()
	if err != nil {
		return err
	}
	corpus := filepath.Join(root, "internal", "agent", "testdata", "probes", "claude")
	config := fmt.Sprintf("stale_after = 1\ncapture_min_interval = 1\n[env]\nFAKE_AGENT_FIXTURE_DIR = %q\n", corpus)
	if err := os.WriteFile(filepath.Join(h.Home, "config.toml"), []byte(config), 0o600); err != nil {
		return fmt.Errorf("write scenario config.toml: %w", err)
	}
	return nil
}

// ctlRunNewPaneScreens runs `-ctl new ... --wait`, renders the corpus screen
// first in the fake's pane once the session reads status, checks deck is still
// waiting after the given seconds, then clears the pane and renders then.
func ctlRunNewPaneScreens(ctx context.Context, kind, name, args, first, status, then string, seconds int) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	argv, err := ctlNewArgv(h, kind, name, args)
	if err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- ctlRunDeckInput(ctx, argv, false, "") }()
	fail := ctlFailAfterDeck(done)
	if err := ctlWaitForStatus(ctx, h, name, status, done); err != nil {
		return fail(err)
	}
	if err := ctlWaitForPane(ctx, h, name, done); err != nil {
		return fail(err)
	}
	slug, err := sessionSlugByName(h, name)
	if err != nil {
		return fail(err)
	}
	if err := ctlPaneShow(ctx, h, "deck_"+slug, first); err != nil {
		return fail(err)
	}
	if err := ctlStillWaiting(done, name, h, seconds); err != nil {
		return fail(err)
	}
	if err := ctlPaneShow(ctx, h, "deck_"+slug, then); err != nil {
		return fail(err)
	}
	return <-done
}

// ctlRunNewStaleIdleThenHook runs `-ctl new ... --wait` and, once its prompt
// hook has made the session running, renders screen in the fake's pane (a
// screen the probe reads idle, as the agent's startup footer still in view
// after the prompt). deck must not take the probe's idle row for the turn's
// end: it is still waiting the given seconds after the row reads idle, and
// ends only once the agent fires the end hook.
func ctlRunNewStaleIdleThenHook(ctx context.Context, kind, name, args, screen, endEvent string, seconds int) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	argv, err := ctlNewArgv(h, kind, name, args)
	if err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- ctlRunDeckInput(ctx, argv, false, "") }()
	fail := ctlFailAfterDeck(done)
	if err := ctlWaitForStatus(ctx, h, name, "running", done); err != nil {
		return fail(err)
	}
	slug, err := sessionSlugByName(h, name)
	if err != nil {
		return fail(err)
	}
	if err := ctlPaneShow(ctx, h, "deck_"+slug, screen); err != nil {
		return fail(err)
	}
	if err := ctlWaitForStatus(ctx, h, name, "idle", done); err != nil {
		return fail(err)
	}
	if err := ctlStillWaiting(done, name, h, seconds); err != nil {
		return fail(err)
	}
	if err := ctlFireHookInPane(ctx, h, name, endEvent); err != nil {
		return fail(err)
	}
	return <-done
}

// ctlFailAfterDeck returns an error once the running deck has returned (or
// its run deadline passed), so a failed step leaves no deck behind.
func ctlFailAfterDeck(done <-chan error) func(error) error {
	return func(err error) error {
		select {
		case <-done:
		case <-time.After(ctlRunDeadline + 5*time.Second):
		}
		return err
	}
}

// ctlStillWaiting fails when deck returns within seconds.
func ctlStillWaiting(done <-chan error, name string, h *ScenarioHarness, seconds int) error {
	select {
	case err := <-done:
		return errors.Join(fmt.Errorf("deck ended its wait for %q before its first turn had ended: %+v", name, h.ctlLast), err)
	case <-time.After(time.Duration(seconds) * time.Second):
		return nil
	}
}

// ctlPaneShow resets the pane in target (its screen and history) and has the
// fake render the corpus screen, then waits until the pane shows its last
// line, so the next capture reads that screen alone.
func ctlPaneShow(ctx context.Context, h *ScenarioHarness, target, screen string) error {
	root, err := repositoryRoot()
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(filepath.Join(root, "internal", "agent", "testdata", "probes", "claude", screen))
	if err != nil {
		return err
	}
	if _, err := tmuxOutput(ctx, h, "send-keys", "-R", "-t", target); err != nil {
		return err
	}
	if _, err := tmuxOutput(ctx, h, "clear-history", "-t", target); err != nil {
		return err
	}
	request, _ := json.Marshal(map[string]any{"command": "fixture", "name": screen})
	if _, err := tmuxOutput(ctx, h, "send-keys", "-t", target, "-l", string(request)); err != nil {
		return err
	}
	if _, err := tmuxOutput(ctx, h, "send-keys", "-t", target, "Enter"); err != nil {
		return err
	}
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	deadline := time.Now().Add(ctlNewObserveDeadline)
	for {
		captured, err := tmuxOutput(ctx, h, "capture-pane", "-p", "-t", target)
		if err != nil {
			return err
		}
		if strings.Contains(string(captured), last) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the pane of %s never showed %s:\n%s", target, screen, captured)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// ctlRunNewPaneShows runs `-ctl new ... --wait` and, once the session row
// exists, renders the corpus screen in the fake's pane; deck's own wait then
// decides when the turn has ended.
func ctlRunNewPaneShows(ctx context.Context, kind, name, args, screen string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	argv, err := ctlNewArgv(h, kind, name, args)
	if err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- ctlRunDeckInput(ctx, argv, false, "") }()
	fail := ctlFailAfterDeck(done)
	if err := ctlWaitForPane(ctx, h, name, done); err != nil {
		return fail(err)
	}
	slug, err := sessionSlugByName(h, name)
	if err != nil {
		return fail(err)
	}
	if err := ctlPaneShow(ctx, h, "deck_"+slug, screen); err != nil {
		return fail(err)
	}
	return <-done
}

// ctlReplyOnStopFakeClaudeOnPATH installs the long-running fake claude with
// FAKE_CLAUDE_REPLY_ON_STOP=1: its reply reaches the transcript when its Stop
// hook command fires, so until then the turn the prompt hook began is
// unanswered, as a real agent's is.
func ctlReplyOnStopFakeClaudeOnPATH(ctx context.Context) error {
	return ctlWrappedFakeClaude(ctx, "FAKE_CLAUDE_REPLY_ON_STOP=1 ", "")
}

// ctlStopLessFakeClaudeOnPATH installs the long-running fake claude behind a
// wrapper that renames the Stop hook in deck's --settings: the prompt hook
// reaches deck, the end hook never does, and the reply is in the transcript at
// launch, as a turn that ran between two probe samples.
func ctlStopLessFakeClaudeOnPATH(ctx context.Context) error {
	return ctlWrappedFakeClaude(ctx, "", "s/\"Stop\"/\"StopUnwired\"/")
}

// ctlTrustingFakeClaudeOnPATH installs a fake claude that starts on its
// folder-trust dialog (R514) and records what is typed at it.
func ctlTrustingFakeClaudeOnPATH(ctx context.Context) error {
	return ctlWrappedFakeClaude(ctx, "FAKE_CLAUDE_TRUST=1 ", "")
}

// ctlFakeClaudeTrustDialogGotNoKey reads the fake's key record: it exists (the
// dialog was shown) and is empty.
func ctlFakeClaudeTrustDialogGotNoKey(ctx context.Context) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	keys, err := os.ReadFile(filepath.Join(h.Home, "log", "fake-claude-trust-keys.log"))
	if err != nil {
		return fmt.Errorf("read the trust dialog's key record: %w", err)
	}
	if len(keys) != 0 {
		return fmt.Errorf("the trust dialog received %d key bytes: %q", len(keys), keys)
	}
	return nil
}

// ctlWrappedFakeClaude installs the long-running fake claude, run with envs
// set, and with sedExpr (when not empty) applied to every argument.
func ctlWrappedFakeClaude(ctx context.Context, envs, sedExpr string) error {
	if err := ctlFakeAgentOnPATH(ctx, "claude", true); err != nil {
		return err
	}
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	realBinary := filepath.Join(h.agentPATHDir, "fake-claude-real")
	script := "#!/bin/sh\n"
	if sedExpr != "" {
		script += "for a; do shift\n  a=$(printf '%s' \"$a\" | sed '" + sedExpr + "')\n  set -- \"$@\" \"$a\"\ndone\n"
	}
	script += envs + "FAKE_CLAUDE_COMMANDS=1 exec \"" + realBinary + "\" \"$@\"\n"
	if err := testexec.WriteFile(filepath.Join(h.agentPATHDir, "claude"), []byte(script), 0o700); err != nil {
		return fmt.Errorf("write the claude wrapper: %w", err)
	}
	return nil
}

// ctlHoldingTrustingFakeClaudeOnPATH is the trusting fake claude that, once
// accepted, holds after SessionStart until it is released.
func ctlHoldingTrustingFakeClaudeOnPATH(ctx context.Context) error {
	return ctlWrappedFakeClaude(ctx, "FAKE_CLAUDE_TRUST=1 FAKE_CLAUDE_TRUST_HOLD=1 ", "")
}

// ctlRunWhileTrustedClaudeHeld runs deck and, after delayMS, checks that the
// fake has started its session and deck has not returned, then releases the
// fake's held first message.
func ctlRunWhileTrustedClaudeHeld(ctx context.Context, args, name string, delayMS int) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	var returned atomic.Bool
	released := make(chan error, 1)
	go func() {
		time.Sleep(time.Duration(delayMS) * time.Millisecond)
		released <- ctlReleaseTrustedClaude(ctx, h, name, &returned)
	}()
	runErr := ctlRunDeckArgv(ctx, ctlSplitArguments(args), false)
	returned.Store(true)
	return errors.Join(runErr, <-released)
}

// ctlReleaseTrustedClaude always releases the fake, so a failed check does not
// leave deck waiting.
func ctlReleaseTrustedClaude(ctx context.Context, h *ScenarioHarness, name string, returned *atomic.Bool) error {
	session, err := ctlSeededSession(ctx, h, name)
	if err != nil {
		return err
	}
	pane, captureErr := exec.Command("tmux", "-L", h.Socket, "capture-pane", "-p", "-S", "-", "-t", "deck_"+session.Slug).CombinedOutput()
	var held error
	switch {
	case returned.Load():
		held = errors.New("deck returned while the fake held at SessionStart")
	case captureErr != nil || !strings.Contains(string(pane), "hook fired: SessionStart"):
		held = errors.Join(captureErr, fmt.Errorf("the held fake has not fired SessionStart: %s", pane))
	}
	return errors.Join(held, os.WriteFile(filepath.Join(h.Home, "log", "fake-claude-trust-release"), nil, 0o600))
}

// ctlFakeClaudeTrustDialogGotDownEnter reads the fake's key record.
func ctlFakeClaudeTrustDialogGotDownEnter(ctx context.Context) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	keys, err := os.ReadFile(filepath.Join(h.Home, "log", "fake-claude-trust-keys.log"))
	if err != nil {
		return fmt.Errorf("read the trust dialog's key record: %w", err)
	}
	if got := string(keys); got != "\x1b[B\r" && got != "\x1bOB\r" {
		return fmt.Errorf("the trust dialog received %q, want one Down and one Enter", got)
	}
	return nil
}
