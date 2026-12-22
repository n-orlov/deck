package features

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/n-orlov/deck/internal/store"
)

// ctlSentinel is the line a scenario types into a pane itself, to prove what
// deck typed before it: the fake agent records lines in the order it reads them.
const ctlSentinel = "deck-ctl-sentinel"

func registerCtlSendSteps(sc *godog.ScenarioContext) {
	sc.Step(`^a (claude|qwen|agy) session "([^"]+)" is created and set to the status "([^"]+)"$`, ctlCreateSession)
	sc.Step(`^a shell session "([^"]+)" is created and set to the status "([^"]+)"$`, ctlCreateShellSession)
	sc.Step(`^a claude session "([^"]+)" is created and no hook fires for it$`, ctlCreateHooklessClaudeSession)
	sc.Step(`^the state database session "([^"]+)" reaches the status "([^"]+)"$`, ctlSessionReachesStatus)
	sc.Step(`^I run deck with the arguments "((?:[^"\\]|\\.)*)" and the stdin "((?:[^"\\]|\\.)*)"$`, ctlRunWithStdinText)
	sc.Step(`^I run deck with the arguments "([^"]*)" and a stdin of (\d+) bytes$`, func(ctx context.Context, args string, size int) error {
		return ctlRunDeckInput(ctx, ctlSplitArguments(args), false, strings.Repeat("x", size))
	})
	sc.Step(`^the fake "(claude|qwen|agy)" agent received "((?:[^"\\]|\\.)+)" as one pasted prompt followed by one submit in session "([^"]+)"$`, ctlReceivedOnePaste)
	sc.Step(`^deck typed nothing into the shell session "([^"]+)": its pane never shows "([^"]+)"$`, ctlShellTypedNothing)
	sc.Step(`^deck typed nothing into the session "([^"]+)"$`, ctlTypedNothing)
	sc.Step(`^I run deck with the arguments "([^"]*)" and a pipe on stdin while the session "([^"]+)" is set to "([^"]+)" by its hook after (\d+) ms, with no prompt recorded by its fake agent until then$`, ctlRunWhileHookNoPrompt)
	sc.Step(`^the session "([^"]+)" is stopped: its pane is killed and its launch lease cleared$`, ctlStopSession)
	sc.Step(`^I run deck with the arguments "([^"]*)" and a pipe on stdin while the fake agent of session "([^"]+)" fires "([A-Za-z]+)" once the session is starting, with no prompt recorded until then$`, ctlRunWhileResumed)
	sc.Step(`^the launch lease of session "([^"]+)" is held by a launch$`, ctlLaunchLeaseHeld)
}

// ctlSetStatus writes session name's status the way an agent's hook does.
func ctlSetStatus(ctx context.Context, h *ScenarioHarness, name, status string) error {
	s, err := ctlSeededSession(ctx, h, name)
	if err != nil {
		return err
	}
	db, err := ctlOpenStore(h)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	return db.UpdateSessionStatus(ctx, store.StatusUpdateInput{
		SessionID: s.ID, Status: status, Reason: "the agent's hook said so", Source: "hook",
		At: time.Now().UnixMilli(), EventKind: "hook." + status,
	})
}

func ctlCreateShellSession(ctx context.Context, name, status string) error {
	return ctlCreateSession(ctx, "shell", name, status)
}

func ctlCreateSession(ctx context.Context, kind, name, status string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	if err := ctlNewSession(ctx, h, kind, name); err != nil {
		return err
	}
	return ctlSetStatus(ctx, h, name, status)
}

// ctlCreateHooklessClaudeSession creates a claude session and writes no status
// for it: only deck's own sources move the row.
func ctlCreateHooklessClaudeSession(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	return ctlNewSession(ctx, h, "claude", name)
}

// ctlNewSession creates one session with `-ctl new`.
func ctlNewSession(ctx context.Context, h *ScenarioHarness, kind, name string) error {
	argv, err := ctlNewArgv(h, kind, name, "")
	if err != nil {
		return err
	}
	if err := ctlRunDeckArgv(ctx, argv, false); err != nil {
		return err
	}
	return ctlExitCodeIs(ctx, 0)
}

func ctlSessionReachesStatus(ctx context.Context, name, status string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(ctlNewObserveDeadline)
	for {
		s, err := ctlSeededSession(ctx, h, name)
		if err == nil && s.Status == status {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.Join(fmt.Errorf("session %q never reached the status %q (now %q)", name, status, s.Status), err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// ctlPromptsOf is the prompts the fake claude agent has recorded for the
// session so far; a session whose transcript does not exist has none.
func ctlPromptsOf(h *ScenarioHarness, name string) []string {
	prompts, err := ctlFakePrompts(h, "claude", name)
	if err != nil {
		return nil
	}
	return prompts
}

// ctlTypedNothing types the sentinel into the pane itself and, once the
// session's fake agent has recorded it, checks that it recorded nothing before it: whatever
// deck typed would have been read first.
func ctlTypedNothing(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	slug, err := sessionSlugByName(h, name)
	if err != nil {
		return err
	}
	if _, err := tmuxOutput(ctx, h, "send-keys", "-t", "deck_"+slug, "-l", ctlSentinel); err != nil {
		return err
	}
	if _, err := tmuxOutput(ctx, h, "send-keys", "-t", "deck_"+slug, "Enter"); err != nil {
		return err
	}
	kind, err := ctlSessionKind(ctx, h, name)
	if err != nil {
		return err
	}
	prompts, err := ctlWaitForPrompts(h, kind, name, func(p []string) bool { return slices.Contains(p, ctlSentinel) })
	if err != nil {
		return err
	}
	if len(prompts) != 1 {
		return fmt.Errorf("the fake agent recorded %q before the sentinel, want nothing typed by deck", prompts)
	}
	return nil
}

// ctlSessionKind is the agent kind of session name's row.
func ctlSessionKind(ctx context.Context, h *ScenarioHarness, name string) (string, error) {
	db, err := ctlOpenStore(h)
	if err != nil {
		return "", err
	}
	defer func() { _ = db.Close() }()
	var kind string
	err = db.DB().QueryRowContext(ctx, `SELECT agent FROM sessions WHERE name = ? AND deleted_at = 0`, name).Scan(&kind)
	return kind, err
}

func ctlRunWhileHookNoPrompt(ctx context.Context, args, name, status string, delayMS int) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	return ctlRunWhile(ctx, args, delayMS, func() error {
		if prompts := ctlPromptsOf(h, name); len(prompts) != 0 {
			return fmt.Errorf("the fake agent had recorded %q before the session was %s", prompts, status)
		}
		return ctlSetStatus(ctx, h, name, status)
	})
}

func ctlStopSession(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	slug, err := sessionSlugByName(h, name)
	if err != nil {
		return err
	}
	if _, err := tmuxOutput(ctx, h, "kill-session", "-t", "deck_"+slug); err != nil {
		return err
	}
	if err := ctlSetStatus(ctx, h, name, "stopped"); err != nil {
		return err
	}
	db, err := ctlOpenStore(h)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	_, err = db.DB().ExecContext(ctx, `UPDATE sessions SET launch_lease_owner = '', launch_lease_until = 0 WHERE name = ?`, name)
	return err
}

// ctlRunWhileResumed runs deck (a `send --resume`) and, once the resume has put
// the session in `starting` with its pane up, checks that nothing has been
// typed yet and tells the fake agent in the pane to fire event.
func ctlRunWhileResumed(ctx context.Context, args, name, event string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- ctlRunDeckInput(ctx, strings.Fields(args), false, "") }()
	fail := func(err error) error {
		select {
		case <-done:
		case <-time.After(ctlRunDeadline + 5*time.Second):
		}
		return err
	}
	if err := ctlWaitForStatus(ctx, h, name, "starting", done); err != nil {
		return fail(err)
	}
	if err := ctlWaitForPane(ctx, h, name, done); err != nil {
		return fail(err)
	}
	select {
	case err := <-done:
		return errors.Join(fmt.Errorf("deck exited while session %q was starting: %+v", name, h.ctlLast), err)
	case <-time.After(500 * time.Millisecond):
	}
	if prompts := ctlPromptsOf(h, name); len(prompts) != 0 {
		return fail(fmt.Errorf("the fake agent had recorded %q before the session was idle", prompts))
	}
	if err := ctlFireHookInPane(ctx, h, name, event); err != nil {
		return fail(err)
	}
	return <-done
}

// ctlWaitForPane waits for session name's tmux session to exist.
func ctlWaitForPane(ctx context.Context, h *ScenarioHarness, name string, finished <-chan error) error {
	deadline := time.Now().Add(ctlNewObserveDeadline)
	for time.Now().Before(deadline) {
		if slug, err := sessionSlugByName(h, name); err == nil {
			if _, err := tmuxOutput(ctx, h, "has-session", "-t", "deck_"+slug); err == nil {
				return nil
			}
		}
		select {
		case err := <-finished:
			return errors.Join(fmt.Errorf("deck exited before session %q had a pane: %+v", name, h.ctlLast), err)
		case <-time.After(20 * time.Millisecond):
		}
	}
	return fmt.Errorf("session %q never had a pane", name)
}

func ctlLaunchLeaseHeld(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := ctlOpenStore(h)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	var owner string
	if err := db.DB().QueryRowContext(ctx, `SELECT launch_lease_owner FROM sessions WHERE name = ?`, name).Scan(&owner); err != nil {
		return err
	}
	if owner == "" {
		return fmt.Errorf("session %q names no launch lease owner: no launch lease was taken", name)
	}
	return nil
}

// ctlRunWithStdinText runs deck with the step's arguments (a quoted word may
// hold spaces; \n is a newline) and stdin holding exactly the step's text.
func ctlRunWithStdinText(ctx context.Context, args, input string) error {
	return ctlRunDeckInput(ctx, ctlSplitArguments(ctlMessageText(args)), false, ctlMessageText(input))
}

// ctlReceivedOnePaste checks that the fake agent of kind read message as ONE
// prompt, the lines of a bracketed paste, and that exactly one submit followed
// it: the scenario types a sentinel itself afterwards, and anything deck typed
// before it, a stray second Enter included, would be recorded before it.
func ctlReceivedOnePaste(ctx context.Context, kind, message, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	want := ctlMessageText(message)
	if _, err := ctlWaitForPrompts(h, kind, name, func(p []string) bool { return len(p) > 0 }); err != nil {
		return err
	}
	if err := ctlTypeSentinel(ctx, h, name); err != nil {
		return err
	}
	prompts, err := ctlWaitForPrompts(h, kind, name, func(p []string) bool { return slices.Contains(p, ctlSentinel) })
	if err != nil {
		return err
	}
	if !slices.Equal(prompts, []string{want, ctlSentinel}) {
		return fmt.Errorf("the fake agent recorded %q, want the one prompt %q and then the sentinel", prompts, want)
	}
	return nil
}

// ctlTypeSentinel types the sentinel line into session name's pane.
func ctlTypeSentinel(ctx context.Context, h *ScenarioHarness, name string) error {
	slug, err := sessionSlugByName(h, name)
	if err != nil {
		return err
	}
	if _, err := tmuxOutput(ctx, h, "send-keys", "-t", "deck_"+slug, "-l", ctlSentinel); err != nil {
		return err
	}
	_, err = tmuxOutput(ctx, h, "send-keys", "-t", "deck_"+slug, "Enter")
	return err
}

// ctlShellTypedNothing has the shell run a sentinel command and, once its output
// is on the pane, checks the pane never showed token: whatever deck had typed
// would have reached the shell, and been echoed, before the sentinel.
func ctlShellTypedNothing(ctx context.Context, name, token string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	slug, err := sessionSlugByName(h, name)
	if err != nil {
		return err
	}
	for _, keys := range [][]string{{"-l", "echo " + ctlSentinel}, {"Enter"}} {
		if _, err := tmuxOutput(ctx, h, append([]string{"send-keys", "-t", "deck_" + slug}, keys...)...); err != nil {
			return err
		}
	}
	if err := ctlPaneShowsLine(ctx, name, ctlSentinel); err != nil {
		return err
	}
	out, err := tmuxOutput(ctx, h, "capture-pane", "-p", "-S", "-", "-t", "deck_"+slug)
	if err != nil {
		return err
	}
	if strings.Contains(string(out), token) {
		return fmt.Errorf("the pane of session %q shows %q, which deck must not have typed:\n%s", name, token, out)
	}
	return nil
}
