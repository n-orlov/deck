package features

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/cucumber/godog"
)

func registerCtlLifecycleSteps(sc *godog.ScenarioContext) {
	sc.Step(`^I run deck with the arguments "([^"]*)" and a terminal on stdin where the answer "([^"]*)" is typed$`, func(ctx context.Context, args, answer string) error {
		return ctlRunDeckInput(ctx, ctlSplitArguments(args), true, answer+"\n")
	})
	sc.Step(`^the tmux session of "([^"]+)" is up$`, ctlTmuxSessionUp)
	sc.Step(`^the state database session "([^"]+)" is not stopped$`, ctlSessionNotStopped)
	sc.Step(`^the fake "claude" transcript of session "([^"]+)" has a "(custom-title)" record titled "([^"]+)"$`, ctlClaudeTranscriptHasTitle)
}

// ctlClaudeTranscriptHasTitle waits for the fake claude agent of a session made
// by `-ctl new` to record a title, in the transcript that session's cwd names.
func ctlClaudeTranscriptHasTitle(ctx context.Context, name, kind, title string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(ctlNewObserveDeadline)
	for {
		var titles [][2]string
		path, pathErr := ctlClaudeTranscriptPath(h, name)
		if pathErr == nil {
			if titles, err = transcriptTitles(path); err != nil {
				return err
			}
			if hasTitleRecord(titles, kind, title) {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the fake claude transcript of session %q never showed a %s record titled %q (records %v): %w", name, kind, title, titles, pathErr)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// ctlTmuxSessionUp waits for the session's private tmux session to exist; unlike
// `has a live tmux pane` it starts nothing.
func ctlTmuxSessionUp(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	slug, err := sessionSlugByName(h, name)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(ctlNewObserveDeadline)
	for {
		out, _ := tmuxOutput(ctx, h, "list-sessions", "-F", "#{session_name}")
		if strings.Contains(string(out), "deck_"+slug) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the tmux session of %q never came up", name)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// ctlSessionNotStopped checks the row has left `stopped`: a resume put it in
// `starting`, and the agent's own hooks move it on from there.
func ctlSessionNotStopped(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	s, err := ctlSeededSession(ctx, h, name)
	if err != nil {
		return err
	}
	if s.Status == "stopped" {
		return fmt.Errorf("session %q is still stopped after a resume", name)
	}
	return nil
}
