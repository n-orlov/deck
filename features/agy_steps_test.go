package features

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/cucumber/godog"
)

// registerAgySessionSteps binds the steps of the agy lifecycle scenarios. The
// pane and state assertions they share with the qwen ones are bound by
// registerQwenSessionSteps.
func registerAgySessionSteps(sc *godog.ScenarioContext) {
	sc.Step(`^a long-running fake "agy" binary is on PATH for future deck clients$`, longRunningFakeAgyOnPATHForFutureClients)
	sc.Step(`^the fake agy of session "([^"]+)" is told (\{.*\})$`, func(ctx context.Context, name, command string) error {
		return typePromptIntoQwenPane(ctx, command, name)
	})
	sc.Step(`^"([^"]+)" is typed into the agy pane of session "([^"]+)"$`, typePromptIntoQwenPane)
	sc.Step(`^session "([^"]+)" still holds its remembered conversation id$`, sessionStillHoldsRememberedConversationID)
}

// sessionStillHoldsRememberedConversationID checks that the row holds the
// conversation id remembered for it.
func sessionStillHoldsRememberedConversationID(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	old, err := rememberedConversationID(h, name)
	if err != nil {
		return err
	}
	id, err := sessionConversationID(h, name)
	if err != nil {
		return err
	}
	if id != old {
		return fmt.Errorf("session %q holds conversation id %q, want %q", name, id, old)
	}
	return nil
}

// longRunningFakeAgyOnPATHForFutureClients builds cmd/fake-agy into the
// scenario's shared fake agent PATH directory as a binary named exactly "agy",
// in its commands mode so the pane stays up like a real agy waiting for input.
// Its transcripts go under the fixture HOME's .gemini, never the operator's.
func longRunningFakeAgyOnPATHForFutureClients(ctx context.Context) error {
	h, err := scenarioHarness(ctx)
	if err != nil {
		return err
	}
	root, err := repositoryRoot()
	if err != nil {
		return err
	}
	dir := filepath.Join(h.Home, "fake-agent-path")
	homeDir := filepath.Join(h.Home, "agent-fixture-home")
	for _, d := range []string{dir, homeDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("create fake agy fixture directory: %w", err)
		}
	}
	realBinary := filepath.Join(dir, "fake-agy-real")
	if output, err := memoGoBuild(ctx, root, realBinary, "./cmd/fake-agy"); err != nil {
		return fmt.Errorf("build fake agy fixture: %w\n%s", err, output)
	}
	script := "#!/bin/sh\nFAKE_AGY_COMMANDS=1 exec \"" + realBinary + "\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "agy"), []byte(script), 0o700); err != nil {
		return fmt.Errorf("write agy fixture wrapper: %w", err)
	}
	h.agentPATHDir, h.agentHOMEDir = dir, homeDir
	return nil
}
