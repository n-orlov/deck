package features

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"
)

// registerCtlNewHooklessSteps drives `-ctl new --wait` against an agent whose
// hooks never reach deck, so only the wait's own pane probe sees its turn.
func registerCtlNewHooklessSteps(sc *godog.ScenarioContext) {
	sc.Step(`^the long-running fake "codex" agent whose prompt and stop hooks never reach deck is on PATH for deck runs$`, ctlHooklessFakeCodexOnPATH)
	sc.Step(`^the deck config probes and captures agent panes every second$`, ctlConfigCapturesEverySecond)
	sc.Step(`^I run deck -ctl new for a "([a-z]+)" session named "([^"]+)" with the arguments "([^"]*)" and the agent's pane ends its turn once the session is running$`, ctlRunNewPaneEndsTurn)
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
	if err := os.WriteFile(filepath.Join(h.agentPATHDir, "codex"), []byte(script), 0o700); err != nil {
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
