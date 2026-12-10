package features

import (
	"context"
	"fmt"
	"strings"

	"github.com/cucumber/godog"
)

// registerReplaySteps registers the steps a resume-replay scenario
// (durable_identity.feature, same_directory.feature) uses around the replay
// assertion sessionReplaysOwnMessageNotAnothers.
func registerReplaySteps(sc *godog.ScenarioContext) {
	sc.Step(`^deck creates claude session "([^"]+)" in the scenario's working directory with permission profile "([^"]+)" and first prompt "([^"]+)"$`, ctlCreatesClaudeSessionWithFirstPrompt)
	sc.Step(`^the last turns sessions "([^"]+)" and "([^"]+)" saved before the resume are noted$`, noteLastSavedTurnsBeforeResume)
}

// ctlCreatesClaudeSessionWithFirstPrompt creates a claude session through
// `deck -ctl new` (the service the TUI's create dialog uses) in the working
// directory every session of the scenario shares, with prompt as its first
// prompt. That is deck's own first-prompt channel (SPEC §3.4): the prompt
// reaches the agent's launch command line for that launch only, the row's
// launch_args and every resume argv hold none of it, and the audit log's
// launch line records only its length. So the prompt is the conversation's
// first saved turn, and no audit line or later launch carries it. The run
// must exit 0; a failure names its exit code and stderr, which never holds
// the prompt.
func ctlCreatesClaudeSessionWithFirstPrompt(ctx context.Context, name, profile, prompt string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	if err := ensureScenarioWorkingDir(h); err != nil {
		return err
	}
	argv := []string{"-ctl", "new", "--agent", "claude", "--name", name, "--cwd", h.workingDir, "--permission", profile, "--", prompt}
	if err := ctlRunDeckInput(ctx, argv, false, ""); err != nil {
		return fmt.Errorf("create claude session %q through deck -ctl new: %w", name, err)
	}
	if run := h.ctlLast; run.exitCode != 0 {
		return fmt.Errorf("deck -ctl new for claude session %q exited %d (stderr %d bytes: %q)", name, run.exitCode, len(run.stderr), withoutText(run.stderr, prompt))
	}
	return nil
}

// withoutText is s with every occurrence of text replaced by a size marker,
// so a diagnostic can quote deck's own output without the pane-bound text.
func withoutText(s, text string) string {
	if text == "" {
		return s
	}
	return strings.ReplaceAll(s, text, fmt.Sprintf("<%d bytes withheld>", len(text)))
}

// noteLastSavedTurnsBeforeResume reads, before any resume, the last turn each
// named session's conversation has saved (the fixture transcript at the real
// agent's path, sessionLastMessage) and keeps it on the harness, in memory
// only, as the history a later resume of that session must replay. A session
// whose conversation has saved no turn yet fails here, since nothing could be
// replayed. Diagnostics name sessions and sizes only.
func noteLastSavedTurnsBeforeResume(ctx context.Context, first, second string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	if h.notedTurns == nil {
		h.notedTurns = map[string]string{}
	}
	for _, name := range []string{first, second} {
		turn, err := sessionLastMessage(h, name)
		if err != nil {
			return err
		}
		if turn == "" {
			return fmt.Errorf("session %q's conversation has saved no turn before its resume", name)
		}
		h.notedTurns[name] = turn
	}
	return nil
}
