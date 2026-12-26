package features

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/creack/pty"
	"github.com/cucumber/godog"
)

// registerCtlNewOptionSteps drives `deck -ctl new`'s options: message sources,
// --json, --wait and --attach.
func registerCtlNewOptionSteps(sc *godog.ScenarioContext) {
	registerCtlNewHooklessSteps(sc)
	sc.Step(`^I run deck -ctl new for a "([a-z]+)" session named "([^"]+)" with the arguments "([^"]*)"$`, func(ctx context.Context, kind, name, args string) error {
		return ctlRunNewWithArguments(ctx, kind, name, args, "")
	})
	sc.Step(`^I run deck -ctl new for a "([a-z]+)" session named "([^"]+)" with the arguments "([^"]*)" and the stdin "((?:[^"\\]|\\.)*)"$`, func(ctx context.Context, kind, name, args, input string) error {
		return ctlRunNewWithArguments(ctx, kind, name, args, ctlMessageText(input))
	})
	sc.Step(`^I run deck -ctl new for a "([a-z]+)" session named "([^"]+)" with the arguments "([^"]*)" and a stdin of (\d+) bytes$`, func(ctx context.Context, kind, name, args string, size int) error {
		return ctlRunNewWithArguments(ctx, kind, name, args, strings.Repeat("x", size))
	})
	sc.Step(`^I run deck -ctl new for a "([a-z]+)" session named "([^"]+)" with the arguments "([^"]*)" and the agent fires "([A-Za-z]+)" once the session is running$`, ctlRunNewWaitingForTurn)
	sc.Step(`^I run deck -ctl new for a "([a-z]+)" session named "([^"]+)" with the arguments "([^"]*)" and the agent fires "([A-Za-z]+)" which leaves the session idle, then "([A-Za-z]+)"$`, ctlRunNewIdleBeforeTurnEnds)
	sc.Step(`^I run deck -ctl new for a "([a-z]+)" session named "([^"]+)" with the arguments "([^"]*)" on a terminal and detach once the session is attached$`, ctlRunNewAttached)
	sc.Step(`^the deck stdout JSON object has "([^"]+)" equal to the new-session directory$`, ctlStdoutFieldIsNewCWD)
	sc.Step(`^deck stdout lists "([^"]+)" as agent "([^"]+)", status "([^"]+)", source "([^"]+)" in the new-session directory$`, ctlStdoutListsNewSession)
	sc.Step(`^the state database session "([^"]+)" has the id the deck stdout JSON object names$`, ctlSessionHasStdoutID)
	sc.Step(`^deck stdout is exactly "([^"]*)"$`, ctlStdoutIsExactly)
}

// ctlSplitArguments splits a step's argument text on spaces; a word may be
// quoted with single quotes to hold spaces.
func ctlSplitArguments(text string) []string {
	var words []string
	var word strings.Builder
	quoted, started := false, false
	for _, r := range text {
		switch {
		case r == '\'':
			quoted, started = !quoted, true
		case r == ' ' && !quoted:
			if started {
				words = append(words, word.String())
				word.Reset()
				started = false
			}
		default:
			word.WriteRune(r)
			started = true
		}
	}
	if started {
		words = append(words, word.String())
	}
	return words
}

func ctlNewArgv(h *ScenarioHarness, kind, name, args string) ([]string, error) {
	cwd, err := ctlNewCWD(h)
	if err != nil {
		return nil, err
	}
	argv := []string{"-ctl", "new", "--agent", kind, "--name", name, "--cwd", cwd}
	return append(argv, ctlSplitArguments(args)...), nil
}

func ctlRunNewWithArguments(ctx context.Context, kind, name, args, input string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	argv, err := ctlNewArgv(h, kind, name, args)
	if err != nil {
		return err
	}
	return ctlRunDeckInput(ctx, argv, false, input)
}

// ctlRunNewWaitingForTurn runs `-ctl new ... --wait` while the fake agent's pane
// is told, once the session is running its first prompt, to fire event. It
// fails if deck has already exited while the session was running, because the
// first turn had not ended: deck's exit is what the event must cause.
func ctlRunNewWaitingForTurn(ctx context.Context, kind, name, args, event string) error {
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
	if err := ctlFireHookInPane(ctx, h, name, event); err != nil {
		return fail(err)
	}
	return <-done
}

// ctlRunNewIdleBeforeTurnEnds runs `-ctl new ... --wait` while the session is
// running its first prompt, fires idleEvent (a hook that leaves the row `idle`
// although the prompt's turn has not ended: Claude's SessionStart, Copilot's
// sessionStart after its prompt), waits for the row to read idle, and requires
// deck to still be waiting some poll intervals later; only endEvent may end it.
func ctlRunNewIdleBeforeTurnEnds(ctx context.Context, kind, name, args, idleEvent, endEvent string) error {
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
	if err := ctlFireHookInPane(ctx, h, name, idleEvent); err != nil {
		return fail(err)
	}
	if err := ctlWaitForStatus(ctx, h, name, "idle", done); err != nil {
		return fail(err)
	}
	select {
	case err := <-done:
		return errors.Join(fmt.Errorf("deck exited on %q's idle row before the first turn's own end: %+v", name, h.ctlLast), err)
	case <-time.After(2 * time.Second):
	}
	if err := ctlFireHookInPane(ctx, h, name, endEvent); err != nil {
		return fail(err)
	}
	return <-done
}

// ctlFireHookInPane tells the fake agent in session name's pane to fire the
// hook event, as a pane command typed into it.
func ctlFireHookInPane(ctx context.Context, h *ScenarioHarness, name, event string) error {
	slug, err := sessionSlugByName(h, name)
	if err != nil {
		return err
	}
	request, _ := json.Marshal(map[string]any{"command": "hook", "event": event, "payload": map[string]any{}})
	if _, err := tmuxOutput(ctx, h, "send-keys", "-t", "deck_"+slug, "-l", string(request)); err != nil {
		return err
	}
	_, err = tmuxOutput(ctx, h, "send-keys", "-t", "deck_"+slug, "Enter")
	return err
}

// ctlWaitForStatus polls the state database until session name has status;
// finished ends the wait early with an error when deck has already returned.
func ctlWaitForStatus(ctx context.Context, h *ScenarioHarness, name, status string, finished <-chan error) error {
	deadline := time.Now().Add(ctlNewObserveDeadline)
	last := "no such session"
	for time.Now().Before(deadline) {
		if _, err := os.Stat(h.Home + "/state.db"); err == nil {
			s, err := ctlSeededSession(ctx, h, name)
			if err == nil && s.Status == status {
				return nil
			}
			last = fmt.Sprint(s.Status, err)
		}
		select {
		case err := <-finished:
			return errors.Join(fmt.Errorf("deck exited before session %q was %s (status %s): %+v", name, status, last, h.ctlLast), err)
		case <-time.After(20 * time.Millisecond):
		}
	}
	return fmt.Errorf("session %q never became %s (status %s)", name, status, last)
}

// ctlRunNewAttached runs `-ctl new ... --attach` with stdin and stdout on a
// real terminal, waits for a tmux client to attach to the new session, and
// detaches it; deck then ends with the exit code the scenario asserts.
func ctlRunNewAttached(ctx context.Context, kind, name, args string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	argv, err := ctlNewArgv(h, kind, name, args)
	if err != nil {
		return err
	}
	runCtx, cancel := context.WithTimeout(ctx, ctlRunDeadline)
	defer cancel()
	cmd := exec.CommandContext(runCtx, h.Binary, argv...)
	cmd.Env = append(append(os.Environ(), "DECK_PROFILE=", "TERM=xterm-256color"), h.Environment(h.ctlEnv...)...)
	ptmx, tty, err := pty.Open()
	if err != nil {
		return fmt.Errorf("open a pseudo-terminal: %w", err)
	}
	defer ptmx.Close()
	defer tty.Close()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
	var screen bytes.Buffer
	copied := make(chan struct{})
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start deck %v: %w", argv, err)
	}
	go func() { _, _ = io.Copy(&screen, ptmx); close(copied) }()
	var runErr error
	exited := make(chan struct{})
	go func() { runErr = cmd.Wait(); close(exited) }()
	attachErr := ctlDetachWhenAttached(runCtx, h, name, exited)
	<-exited
	_ = tty.Close()
	select {
	case <-copied:
	case <-time.After(time.Second):
	}
	if attachErr != nil {
		return fmt.Errorf("%w; terminal output so far: %q", attachErr, screen.String())
	}
	code := 0
	var exitErr *exec.ExitError
	switch {
	case runErr == nil:
	case errors.As(runErr, &exitErr):
		code = exitErr.ExitCode()
	default:
		return fmt.Errorf("run deck %v: %w", argv, runErr)
	}
	h.ctlLast = &ctlRun{args: argv, stdout: screen.String(), exitCode: code}
	return nil
}

// ctlDetachWhenAttached waits until a tmux client is attached to session name
// and detaches every client of it.
func ctlDetachWhenAttached(ctx context.Context, h *ScenarioHarness, name string, exited <-chan struct{}) error {
	deadline := time.Now().Add(ctlNewObserveDeadline)
	var slug string
	for time.Now().Before(deadline) {
		if slug == "" {
			slug, _ = sessionSlugByName(h, name)
		}
		if slug != "" {
			out, err := tmuxOutput(ctx, h, "list-clients", "-t", "deck_"+slug)
			if err == nil && strings.TrimSpace(string(out)) != "" {
				_, err := tmuxOutput(ctx, h, "detach-client", "-s", "deck_"+slug)
				return err
			}
		}
		select {
		case <-exited:
			return fmt.Errorf("deck exited before a client attached to session %q", name)
		case <-time.After(20 * time.Millisecond):
		}
	}
	return fmt.Errorf("no tmux client attached to session %q within %s", name, ctlNewObserveDeadline)
}

func ctlStdoutIsExactly(ctx context.Context, want string) error {
	_, run, err := ctlLastRun(ctx)
	if err != nil {
		return err
	}
	if run.stdout != ctlMessageText(want) {
		return fmt.Errorf("deck %v stdout = %q, want %q", run.args, run.stdout, ctlMessageText(want))
	}
	return nil
}

func ctlStdoutFieldIsNewCWD(ctx context.Context, key string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	cwd, err := ctlNewCWD(h)
	if err != nil {
		return err
	}
	return ctlStdoutObjectField(ctx, key, cwd)
}

// ctlStdoutListsNewSession passes when the last run's stdout holds the plain
// `list` line of a session created in the new-session directory: name, agent,
// status, status source and cwd, and nothing else.
func ctlStdoutListsNewSession(ctx context.Context, name, kind, status, source string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	cwd, err := ctlNewCWD(h)
	if err != nil {
		return err
	}
	return ctlStdoutLineFields(ctx, strings.Join([]string{name, kind, status, source, cwd}, ","))
}

func ctlSessionHasStdoutID(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	objects, err := ctlStdoutObjects(ctx)
	if err != nil {
		return err
	}
	s, err := ctlSeededSession(ctx, h, name)
	if err != nil {
		return err
	}
	if len(objects) != 1 || objects[0]["id"] != s.ID {
		return fmt.Errorf("deck stdout names id %v, the state database holds id %q for %q", objects[0]["id"], s.ID, name)
	}
	return nil
}
