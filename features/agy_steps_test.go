package features

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/cucumber/godog"

	"github.com/n-orlov/deck/internal/racebuild"
	"github.com/n-orlov/deck/internal/testexec"
)

// agyWaitingReconcile is the reconcile interval of the client the R498
// scenarios start: long enough that "two passes" is a bound a loaded host
// keeps, and nothing next to the hour its config puts stale_after at.
const agyWaitingReconcile = 2 * time.Second

// registerAgySessionSteps binds the steps of the agy lifecycle scenarios. The
// pane and state assertions they share with the qwen ones are bound by
// registerQwenSessionSteps.
func registerAgySessionSteps(sc *godog.ScenarioContext) {
	sc.Step(`^a long-running fake "agy" binary is on PATH for future deck clients$`, longRunningFakeAgyOnPATHForFutureClients)
	sc.Step(`^a long-running fake "agy" binary drawing its screen is on PATH for future deck clients$`, func(ctx context.Context) error {
		return fakeAgyOnPATH(ctx, "FAKE_AGY_SCREEN=1")
	})
	sc.Step(`^a long-running fake "agy" binary that asks to trust the folder is on PATH for future deck clients$`, func(ctx context.Context) error {
		return fakeAgyOnPATH(ctx, "FAKE_AGY_SCREEN=1 FAKE_AGY_TRUST=1")
	})
	sc.Step(`^the deck config probes agent panes only after an hour$`, deckConfigProbesAfterAnHour)
	sc.Step(`^deck client "([^"]+)" is started reconciling every two seconds$`, clientStartedReconcilingEveryTwoSeconds)
	sc.Step(`^within two reconcile passes the state database session "([^"]+)" has probe status "waiting" with reason "([^"]+)"$`, sessionWaitsWithinTwoPasses)
	sc.Step(`^the fake agy of session "([^"]+)" is told (\{.*\})$`, func(ctx context.Context, name, command string) error {
		return typePromptIntoQwenPane(ctx, command, name)
	})
	sc.Step(`^"([^"]+)" is typed into the agy pane of session "([^"]+)"$`, typePromptIntoQwenPane)
	sc.Step(`^session "([^"]+)" still holds its remembered conversation id$`, sessionStillHoldsRememberedConversationID)
}

// deckConfigProbesAfterAnHour puts stale_after far above the time a scenario
// runs, so no verdict in it is ever stale enough for an ordinary probe.
func deckConfigProbesAfterAnHour(ctx context.Context) error {
	h, err := scenarioHarness(ctx)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(h.Home, "config.toml"), []byte("stale_after = 3600\n"), 0o600); err != nil {
		return fmt.Errorf("write scenario config.toml: %w", err)
	}
	return nil
}

func clientStartedReconcilingEveryTwoSeconds(ctx context.Context, name string) error {
	h, err := scenarioHarness(ctx)
	if err != nil {
		return err
	}
	client, err := h.StartNamedClient(ctx, name, fmt.Sprintf("DECK_RECONCILE_MS=%d", agyWaitingReconcile.Milliseconds()))
	if err != nil {
		return err
	}
	return client.WaitForFrame(ctx, false, "deck - sessions")
}

// sessionWaitsWithinTwoPasses runs once the pane shows the dialog: the row
// must be waiting by a probe before two passes have gone by. Time is this
// step's subject; a race build only waits 20s longer.
func sessionWaitsWithinTwoPasses(ctx context.Context, name, reason string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := openObservedDatabase(h)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	bound := 2 * agyWaitingReconcile
	if racebuild.Enabled {
		bound += 20 * time.Second
	}
	return pollUntil(bound, func() error {
		var status, source, got string
		if err := db.QueryRowContext(ctx, `SELECT status, status_source, COALESCE(status_reason, '') FROM sessions WHERE name = ?`, name).Scan(&status, &source, &got); err != nil {
			return err
		}
		if status != "waiting" || source != "probe" || got != reason {
			return fmt.Errorf("session %q verdict = %q/%q reason %q, want waiting/probe reason %q", name, status, source, got, reason)
		}
		return nil
	})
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
	return fakeAgyOnPATH(ctx, "")
}

// fakeAgyOnPATH is longRunningFakeAgyOnPATHForFutureClients with more of the
// fixture's variables, as shell assignments, in the wrapper.
func fakeAgyOnPATH(ctx context.Context, variables string) error {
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
	script := "#!/bin/sh\n" + variables + " FAKE_AGY_COMMANDS=1 exec \"" + realBinary + "\" \"$@\"\n"
	if err := testexec.WriteFile(filepath.Join(dir, "agy"), []byte(script), 0o700); err != nil {
		return fmt.Errorf("write agy fixture wrapper: %w", err)
	}
	h.agentPATHDir, h.agentHOMEDir = dir, homeDir
	return nil
}
