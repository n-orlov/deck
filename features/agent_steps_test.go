package features

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"
	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/racebuild"
	"github.com/n-orlov/deck/internal/testexec"
)

// registerAgentSessionSteps extends the black-box assertion surface with the
// facts a real coding-agent session needs (task 022): creating one with a
// named agent/profile/cwd through the real TUI, reading its conversation_id
// back from the store, asserting launch-audit argv content, counting launch
// records per session, counting tmux sessions matching a slug, and pressing
// `r` on a named row from a named client. It deliberately reuses the
// existing harness (ScenarioHarness, tmuxOutput, readAudit, sql.Open) rather
// than growing a second one.
func registerAgentSessionSteps(sc *godog.ScenarioContext) {
	sc.Step(`^a fake "claude" binary is on PATH for future deck clients$`, fakeClaudeOnPATHForFutureClients)
	sc.Step(`^a long-running fake "claude" binary is on PATH for future deck clients$`, longRunningFakeClaudeOnPATHForFutureClients)
	sc.Step(`^a fake "pi" binary is on PATH for future deck clients$`, fakePiOnPATHForFutureClients)
	sc.Step(`^a fake "codex" binary is on PATH for future deck clients$`, fakeCodexOnPATHForFutureClients)
	sc.Step(`^a long-running fake "codex" binary is on PATH for future deck clients$`, longRunningFakeCodexOnPATHForFutureClients)
	sc.Step(`^a long-running fake "copilot" binary is on PATH for future deck clients$`, longRunningFakeCopilotOnPATHForFutureClients)
	sc.Step(`^a long-running fake "copilot" binary rendering its screen is on PATH for future deck clients$`, longRunningFakeCopilotScreenOnPATHForFutureClients)
	sc.Step(`^the fake "claude" binary is removed from PATH$`, fakeClaudeRemovedFromPATH)
	sc.Step(`^the fake "pi" binary is removed from PATH$`, fakePiRemovedFromPATH)
	sc.Step(`^the fake "codex" binary is removed from PATH$`, fakeCodexRemovedFromPATH)
	sc.Step(`^the deck config allows yolo$`, deckConfigAllowsYolo)
	sc.Step(`^the deck config allows yolo and defaults new sessions to it$`, deckConfigAllowsYoloWithDefault)
	sc.Step(`^the deck config defaults new sessions to yolo without allowing it$`, deckConfigDefaultsYoloWithoutAllowing)
	sc.Step(`^the deck config runs global pre_launch command "([^"]+)"$`, deckConfigRunsGlobalPreLaunch)
	sc.Step(`^deck client "([^"]+)" opens the create modal for agent "([^"]+)"$`, clientOpensCreateModalForAgent)
	sc.Step(`^deck client "([^"]+)" screen does not contain "([^"]+)"$`, clientScreenDoesNotContain)
	sc.Step(`^deck client "([^"]+)" screen stops showing "([^"]+)"$`, clientScreenStopsShowing)
	sc.Step(`^deck client "([^"]+)" row "([^"]+)" does not contain "([^"]+)"$`, clientRowDoesNotContain)
	sc.Step(`^deck client "([^"]+)" opens detail for session "([^"]+)"$`, clientOpensDetailForSession)
	sc.Step(`^the state database session "([^"]+)" is marked degraded from requesting permission profile "([^"]+)" on agent "([^"]+)"$`, sessionMarkedDegraded)
	sc.Step(`^the state database session "([^"]+)" has permission profile "([^"]+)"$`, sessionHasPermissionProfile)
	sc.Step(`^the state database does not contain session "([^"]+)"$`, stateDatabaseDoesNotContainSession)
	sc.Step(`^deck client "([^"]+)" creates ([a-z]+) session "([^"]+)" with permission profile "([^"]+)"$`, clientCreatesAgentSessionWithProfile)
	sc.Step(`^deck client "([^"]+)" creates ([a-z]+) session "([^"]+)" with permission profile "([^"]+)" and message "([^"]+)"$`, clientCreatesAgentSessionWithProfileAndMessage)
	sc.Step(`^deck client "([^"]+)" creates ([a-z]+) session "([^"]+)" with permission profile "([^"]+)" and env "([^"]+)"$`, clientCreatesAgentSessionWithProfileAndEnv)
	sc.Step(`^the audit log's most recent launch record for session "([^"]+)" names environment key "([^"]+)"$`, mostRecentLaunchRecordHasEnvKey)
	sc.Step(`^the audit log file never contains "([^"]+)"$`, auditLogFileNeverContains)
	sc.Step(`^deck client "([^"]+)" presses r on session "([^"]+)"$`, clientPressesResumeOnNamedSession)
	sc.Step(`^deck client "([^"]+)" presses R on session "([^"]+)"$`, clientPressesRestartOnNamedSession)
	sc.Step(`^deck client "([^"]+)" is started with a slow reconcile interval$`, startNamedClientWithSlowReconcile)
	sc.Step(`^the state database session "([^"]+)" has a non-empty conversation id$`, sessionHasNonEmptyConversationID)
	sc.Step(`^the state database sessions "([^"]+)" and "([^"]+)" have different conversation ids$`, sessionsHaveDifferentConversationIDs)
	sc.Step(`^the audit log's most recent launch argv for session "([^"]+)" contains "([^"]+)"$`, launchArgvForSessionContains)
	sc.Step(`^the audit log's most recent launch argv for session "([^"]+)" does not contain "([^"]+)"$`, launchArgvForSessionDoesNotContain)
	sc.Step(`^the audit log's most recent launch argv for session "([^"]+)" does not contain session "([^"]+)"'s conversation id$`, launchArgvForSessionDoesNotContainOthersConversationID)
	sc.Step(`^the audit log's most recent launch argv for session "([^"]+)" contains session "([^"]+)"'s conversation id$`, launchArgvForSessionContainsOwnConversationID)
	sc.Step(`^the conversation id of session "([^"]+)" is remembered$`, rememberSessionConversationID)
	sc.Step(`^the state database session "([^"]+)" still has its remembered conversation id$`, sessionStillHasRememberedConversationID)
	sc.Step(`^the audit log's most recent launch argv for session "([^"]+)" contains its remembered conversation id$`, launchArgvContainsRememberedConversationID)
	sc.Step(`^the audit log has ([0-9]+) launch record(?:s)? for session "([^"]+)"$`, auditHasLaunchRecordCountForSession)
	sc.Step(`^the audit log records session "([^"]+)" entering starting ([0-9]+) times?$`, auditRecordsSessionEnteringStartingNTimes)
	sc.Step(`^within one configured reconcile interval the audit log has ([0-9]+) launch record(?:s)? for session "([^"]+)"$`, auditHasLaunchRecordCountForSessionWithinReconcileInterval)
	sc.Step(`^exactly ([0-9]+) private tmux session(?:s)? match(?:es)? slug "([^"]+)"$`, exactlyNPrivateSessionsMatchSlug)
	sc.Step(`^no private tmux session exists$`, noPrivateTMuxSessionExists)
	sc.Step(`^session "([^"]+)" replays its own last message, not session "([^"]+)"'s$`, sessionReplaysOwnMessageNotAnothers)
	registerReplaySteps(sc)
	sc.Step(`^the state database session "([^"]+)"'s status reason contains "([^"]+)"$`, sessionStatusReasonContains)
	sc.Step(`^the working directory shared by this scenario's sessions no longer exists$`, workingDirectoryRemoved)
	sc.Step(`^the state database session "([^"]+)"'s captured_path no longer contains the fake "claude" binary$`, sessionCapturedPathStrippedOfAgent)
	sc.Step(`^the state database session "([^"]+)"'s conversation id is cleared$`, sessionConversationIDCleared)
	sc.Step(`^deck clients "([^"]+)", "([^"]+)" and "([^"]+)" race pressing r on session "([^"]+)"$`, clientsRacePressingResumeOnNamedSession)
	sc.Step(`^at least one of deck clients "([^"]+)", "([^"]+)" and "([^"]+)" screen contains "starting elsewhere"$`, atLeastOneOfClientsShowsStartingElsewhere)
	sc.Step(`^the state database session "([^"]+)" has a launch lease held by a live process$`, sessionHasLiveLaunchLease)
	sc.Step(`^the state database session "([^"]+)" changes to a non-leasable error with reason "([^"]+)"$`, sessionChangesToNonLeasableError)
	sc.Step(`^the state database session "([^"]+)" has a launch lease owned by a dead process$`, sessionHasDeadLaunchLease)
	sc.Step(`^the state database session "([^"]+)" has an expired launch lease$`, sessionHasExpiredLaunchLease)
	sc.Step(`^the state database session "([^"]+)"'s launch lease is cleared$`, sessionLaunchLeaseIsCleared)
	sc.Step(`^deck client "([^"]+)" creates ([a-z]+) session "([^"]+)" with permission profile "([^"]+)" and login shell enabled$`, clientCreatesAgentSessionWithProfileAndLoginShell)
	sc.Step(`^the state database session "([^"]+)" has login_shell enabled$`, sessionHasLoginShellEnabled)
	sc.Step(`^the state database session "([^"]+)" has a non-empty captured_path$`, sessionHasNonEmptyCapturedPath)
	sc.Step(`^the state database session "([^"]+)" has captured_path marked advisory$`, sessionHasCapturedPathMarkedAdvisory)
	sc.Step(`^deck client "([^"]+)" creates ([a-z]+) session "([^"]+)" with permission profile "([^"]+)" and failing pre-launch command "([^"]+)"$`, clientCreatesAgentSessionWithFailingPreLaunch)
	sc.Step(`^the state database session "([^"]+)" has an event of kind "([^"]+)" with reason containing "([^"]+)"$`, sessionHasEventOfKindWithReasonContaining)
	sc.Step(`^deck client "([^"]+)" creates ([a-z]+) session "([^"]+)" with permission profile "([^"]+)" and pre-launch command "([^"]+)"$`, clientCreatesAgentSessionWithSucceedingPreLaunch)
	sc.Step(`^the private tmux session for "([^"]+)" shows "([^"]+)" before "([^"]+)"$`, privateTMuxSessionShowsTextBeforeOtherText)
}

// fakeClaudeOnPATHForFutureClients builds the repository's fake-claude
// fixture into its own directory named exactly "claude" and records that
// directory on the harness so every subsequently started named client gets
// it prepended to a real PATH (real tmux/go remain reachable; see
// clientCreatesAgentSessionWithProfile / startNamedClient for how it is
// consumed). It must run before the client it is meant to affect is started:
// a deck client's environment is fixed at process start.
func fakeClaudeOnPATHForFutureClients(ctx context.Context) (err error) {
	defer withholdPromptsFrom(ctx, &err)
	return installFakeClaudeOnPATH(ctx, false)
}

func longRunningFakeClaudeOnPATHForFutureClients(ctx context.Context) error {
	return installFakeClaudeOnPATH(ctx, true)
}

// fakePiOnPATHForFutureClients builds the repository's fake-pi fixture into
// its own directory named exactly "pi" and records that directory on the
// harness so every subsequently started named client gets it prepended to a
// real PATH, mirroring fakeClaudeOnPATHForFutureClients/
// installFakeClaudeOnPATH for the pi adapter (task 012).
func fakePiOnPATHForFutureClients(ctx context.Context) error {
	return installFakePiOnPATH(ctx, false)
}

// installFakePiOnPATH is installFakeClaudeOnPATH's pi counterpart: same
// directory, same set-environment race (deck's own CreateAgent/Resume mirror
// the launch env into the tmux session via a second round-trip tmux command
// AFTER the pane's process has already started, which races an instant-exit
// fixture unless it lingers briefly after doing its own observable work --
// see installFakeClaudeOnPATH's doc comment for the full explanation), and
// the same lingering wrapper, built from ./cmd/fake-pi instead of
// ./cmd/fake-claude.
func installFakePiOnPATH(ctx context.Context, longRunning bool) error {
	h, err := scenarioHarness(ctx)
	if err != nil {
		return err
	}
	root, err := repositoryRoot()
	if err != nil {
		return err
	}
	dir := filepath.Join(h.Home, "fake-agent-path")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create fake agent PATH directory: %w", err)
	}
	realBinary := filepath.Join(dir, "fake-pi-real")
	if output, err := memoGoBuild(ctx, root, realBinary, "./cmd/fake-pi"); err != nil {
		return fmt.Errorf("build fake pi fixture: %w\n%s", err, output)
	}
	piWrapper := filepath.Join(dir, "pi")
	script := "#!/bin/sh\n\"" + realBinary + "\" \"$@\"\ncode=$?\nsleep 0.5\nexit \"$code\"\n"
	if longRunning {
		script = "#!/bin/sh\nFAKE_PI_COMMANDS=1 exec \"" + realBinary + "\" \"$@\"\n"
	}
	if err := testexec.WriteFile(piWrapper, []byte(script), 0o700); err != nil {
		return fmt.Errorf("write pi fixture wrapper: %w", err)
	}
	h.agentPATHDir = dir
	homeDir := filepath.Join(h.Home, "agent-fixture-home")
	if err := os.MkdirAll(homeDir, 0o700); err != nil {
		return fmt.Errorf("create fixture HOME directory: %w", err)
	}
	h.agentHOMEDir = homeDir
	return nil
}

// fakeCodexOnPATHForFutureClients builds the repository's fake-codex fixture
// into its own directory named exactly "codex" and records that directory on
// the harness so every subsequently started named client gets it prepended
// to a real PATH, mirroring fakeClaudeOnPATHForFutureClients/
// installFakeClaudeOnPATH and fakePiOnPATHForFutureClients/
// installFakePiOnPATH for the codex adapter (task 022; R126 is the fake
// itself).
func fakeCodexOnPATHForFutureClients(ctx context.Context) error {
	return installFakeCodexOnPATH(ctx, false)
}

func longRunningFakeCodexOnPATHForFutureClients(ctx context.Context) error {
	return installFakeCodexOnPATH(ctx, true)
}

// installFakeCodexOnPATH is installFakeClaudeOnPATH's codex counterpart:
// same directory, same set-environment race (see installFakeClaudeOnPATH's
// doc comment for the full explanation of why the wrapper lingers 0.5s after
// the fixture's own observable work), and the same lingering wrapper, built
// from ./cmd/fake-codex instead of ./cmd/fake-claude.
func installFakeCodexOnPATH(ctx context.Context, longRunning bool) error {
	h, err := scenarioHarness(ctx)
	if err != nil {
		return err
	}
	root, err := repositoryRoot()
	if err != nil {
		return err
	}
	dir := filepath.Join(h.Home, "fake-agent-path")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create fake agent PATH directory: %w", err)
	}
	realBinary := filepath.Join(dir, "fake-codex-real")
	if output, err := memoGoBuild(ctx, root, realBinary, "./cmd/fake-codex"); err != nil {
		return fmt.Errorf("build fake codex fixture: %w\n%s", err, output)
	}
	codexWrapper := filepath.Join(dir, "codex")
	script := "#!/bin/sh\n\"" + realBinary + "\" \"$@\"\ncode=$?\nsleep 0.5\nexit \"$code\"\n"
	if longRunning {
		script = "#!/bin/sh\nFAKE_CODEX_COMMANDS=1 exec \"" + realBinary + "\" \"$@\"\n"
	}
	if err := testexec.WriteFile(codexWrapper, []byte(script), 0o700); err != nil {
		return fmt.Errorf("write codex fixture wrapper: %w", err)
	}
	h.agentPATHDir = dir
	homeDir := filepath.Join(h.Home, "agent-fixture-home")
	if err := os.MkdirAll(homeDir, 0o700); err != nil {
		return fmt.Errorf("create fixture HOME directory: %w", err)
	}
	h.agentHOMEDir = homeDir
	return nil
}

// longRunningFakeCopilotOnPATHForFutureClients builds the repository's
// fake-copilot fixture into the scenario's shared fake agent PATH directory as
// a binary named exactly "copilot", in its commands mode so the pane stays up
// like a real Copilot waiting for input (R224). It shares installFakeClaudeOnPATH's
// directory and fixture HOME; fake-copilot keeps its sessions under that HOME's
// .copilot, never the operator's.
func longRunningFakeCopilotOnPATHForFutureClients(ctx context.Context) error {
	return installFakeCopilotOnPATH(ctx, false)
}

// longRunningFakeCopilotScreenOnPATHForFutureClients is the same fixture with
// FAKE_COPILOT_SCREEN=1: it draws Copilot's full-screen TUI (footers, dialogs,
// the startup sequence), which is what the pane probe reads (R224b).
func longRunningFakeCopilotScreenOnPATHForFutureClients(ctx context.Context) error {
	return installFakeCopilotOnPATH(ctx, true)
}

func installFakeCopilotOnPATH(ctx context.Context, screen bool) error {
	h, err := scenarioHarness(ctx)
	if err != nil {
		return err
	}
	root, err := repositoryRoot()
	if err != nil {
		return err
	}
	dir := filepath.Join(h.Home, "fake-agent-path")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create fake agent PATH directory: %w", err)
	}
	realBinary := filepath.Join(dir, "fake-copilot-real")
	if output, err := memoGoBuild(ctx, root, realBinary, "./cmd/fake-copilot"); err != nil {
		return fmt.Errorf("build fake copilot fixture: %w\n%s", err, output)
	}
	environment := "FAKE_COPILOT_COMMANDS=1"
	if screen {
		environment += " FAKE_COPILOT_SCREEN=1"
	}
	script := "#!/bin/sh\n" + environment + " exec \"" + realBinary + "\" \"$@\"\n"
	if err := testexec.WriteFile(filepath.Join(dir, "copilot"), []byte(script), 0o700); err != nil {
		return fmt.Errorf("write copilot fixture wrapper: %w", err)
	}
	h.agentPATHDir = dir
	homeDir := filepath.Join(h.Home, "agent-fixture-home")
	if err := os.MkdirAll(homeDir, 0o700); err != nil {
		return fmt.Errorf("create fixture HOME directory: %w", err)
	}
	h.agentHOMEDir = homeDir
	return nil
}

// fakeClaudeRemovedFromPATH deletes the "claude" wrapper
// fakeClaudeOnPATHForFutureClients wrote into the scenario's shared fake
// agent PATH directory (h.agentPATHDir), without touching any
// already-started client's env: PATH is fixed once at process start (the
// same exemption every other agentPATHDir consumer relies on), but the
// binary FILE the create modal's live preflight (internal/service.CreateAgent,
// task 010) looks up lives on disk in that same directory for the whole
// process lifetime, so deleting it here reaches every already-running
// client immediately. This proves the create-preflight race: the Agent
// field can list claude (it was probed once, at client start) while the
// binary that would actually be exec'd has since vanished from PATH.
func fakeClaudeRemovedFromPATH(ctx context.Context) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	if h.agentPATHDir == "" {
		return errors.New("no fake agent PATH directory has been installed for this scenario")
	}
	claudeWrapper := filepath.Join(h.agentPATHDir, "claude")
	if err := os.Remove(claudeWrapper); err != nil {
		return fmt.Errorf("remove fake claude binary from PATH: %w", err)
	}
	return nil
}

// fakePiRemovedFromPATH is fakeClaudeRemovedFromPATH's pi counterpart
// (task 020): deletes only the "pi" wrapper from the scenario's shared fake
// agent PATH directory, leaving any other already-installed fixture (e.g.
// claude) untouched, so a client started AFTER this step genuinely has no
// pi binary reachable on PATH -- unlike an already-running client, whose
// env (and thus its create modal's per-open availability probe) was fixed
// at process start and is unaffected either way.
func fakePiRemovedFromPATH(ctx context.Context) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	if h.agentPATHDir == "" {
		return errors.New("no fake agent PATH directory has been installed for this scenario")
	}
	piWrapper := filepath.Join(h.agentPATHDir, "pi")
	if err := os.Remove(piWrapper); err != nil {
		return fmt.Errorf("remove fake pi binary from PATH: %w", err)
	}
	return nil
}

// fakeCodexRemovedFromPATH is fakePiRemovedFromPATH's codex counterpart
// (task 022): deletes only the "codex" wrapper from the scenario's shared
// fake agent PATH directory, leaving any other already-installed fixture
// (e.g. claude, pi) untouched.
func fakeCodexRemovedFromPATH(ctx context.Context) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	if h.agentPATHDir == "" {
		return errors.New("no fake agent PATH directory has been installed for this scenario")
	}
	codexWrapper := filepath.Join(h.agentPATHDir, "codex")
	if err := os.Remove(codexWrapper); err != nil {
		return fmt.Errorf("remove fake codex binary from PATH: %w", err)
	}
	return nil
}

func installFakeClaudeOnPATH(ctx context.Context, longRunning bool) error {
	h, err := scenarioHarness(ctx)
	if err != nil {
		return err
	}
	root, err := repositoryRoot()
	if err != nil {
		return err
	}
	dir := filepath.Join(h.Home, "fake-agent-path")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create fake agent PATH directory: %w", err)
	}
	realBinary := filepath.Join(dir, "fake-claude-real")
	if output, err := memoGoBuild(ctx, root, realBinary, "./cmd/fake-claude"); err != nil {
		return fmt.Errorf("build fake claude fixture: %w\n%s", err, output)
	}
	// deck's own CreateAgent/Resume mirror the launch env into the tmux
	// session via a second round-trip tmux command AFTER the pane's process
	// has already started (internal/tmux.Client.Create's "mirrored into the
	// session for any future pane" set-environment loop), which is safe for
	// a real, long-lived coding agent but races an instant-exit fixture: the
	// fixture's own banner/argv/replay output happens synchronously before
	// exit, so it is unaffected, but the pane (and, if it was the session's
	// only pane, the whole tmux session) can already be gone by the time
	// that second command runs, which deck correctly treats as a launch
	// failure. Wrapping the fixture so it lingers briefly after doing its
	// own observable work keeps this fixture faithful to a real agent's
	// actual lifetime for exactly that window, without changing anything
	// about deck's own contract.
	claudeWrapper := filepath.Join(dir, "claude")
	script := "#!/bin/sh\n\"" + realBinary + "\" \"$@\"\ncode=$?\nsleep 0.5\nexit \"$code\"\n"
	if longRunning {
		// Command mode reads from the pane until it receives a command or EOF,
		// providing an unsignalled live agent without sleeps or network access.
		script = "#!/bin/sh\nFAKE_CLAUDE_COMMANDS=1 exec \"" + realBinary + "\" \"$@\"\n"
	}
	if err := testexec.WriteFile(claudeWrapper, []byte(script), 0o700); err != nil {
		return fmt.Errorf("write claude fixture wrapper: %w", err)
	}
	h.agentPATHDir = dir
	homeDir := filepath.Join(h.Home, "agent-fixture-home")
	if err := os.MkdirAll(homeDir, 0o700); err != nil {
		return fmt.Errorf("create fixture HOME directory: %w", err)
	}
	h.agentHOMEDir = homeDir
	return nil
}

// clientCreatesAgentSessionWithProfile drives the real create modal by
// keystrokes only: it types the name and a fresh working directory, cycles
// the Agent field to kind, cycles the Permission profile field to profile,
// then submits. It reuses the same working-directory/sentinel setup as
// clientCreatesShellSession so the created row is comparable to a shell
// row's contract.
func clientCreatesAgentSessionWithProfile(ctx context.Context, clientName, kind, name, profile string) error {
	return clientCreatesAgentSessionWithProfileAndOptionalMessage(ctx, clientName, kind, name, profile, "")
}

// clientCreatesAgentSessionWithProfileAndMessage is the same keystroke-only
// creation flow as clientCreatesAgentSessionWithProfile, but also fills the
// Launch args (JSON array) field with a single-element JSON array holding
// message. The claude adapter appends launch_args verbatim after its own
// argv (internal/agent.Claude.Launch/Resume), and the fake-claude fixture
// records any trailing positional text as that conversation's message and
// replays it on --resume (cmd/fake-claude's replayAndRecord) — this is how
// this package proves distinct conversations replay their own message and
// never another session's (task 023).
func clientCreatesAgentSessionWithProfileAndMessage(ctx context.Context, clientName, kind, name, profile, message string) error {
	return clientCreatesAgentSessionWithProfileAndOptionalMessage(ctx, clientName, kind, name, profile, message)
}

func clientCreatesAgentSessionWithProfileAndOptionalMessage(ctx context.Context, clientName, kind, name, profile, message string) error {
	h, client, err := positionCreateModalOnProfileField(ctx, clientName, kind, name, profile)
	if err != nil {
		return err
	}
	if message != "" {
		// Down-arrow (task 025 moved field navigation off tab) onto the Launch
		// args (JSON array) field, right after Permission profile, and type a
		// one-element JSON array holding message verbatim (internal/tui.
		// createFieldRows field order).
		encoded, err := json.Marshal([]string{message})
		if err != nil {
			return fmt.Errorf("encode launch_args message %q: %w", message, err)
		}
		if err := client.Send("\x1b[B" + string(encoded)); err != nil {
			return err
		}
		time.Sleep(75 * time.Millisecond)
		if err := client.WaitForFrame(ctx, false, string(encoded)); err != nil {
			return fmt.Errorf("type Launch args field with message %q: %w", message, err)
		}
	}
	// Durable sync point, never a frame wait on the transient "starting"
	// (task 026): see waitForAgentCreateRecorded.
	offsets := auditOffsets(h)
	if err := client.Send("\r"); err != nil {
		return err
	}
	return waitForAgentCreateRecorded(ctx, h, client, name, offsets)
}

// ensureScenarioWorkingDir creates, once per scenario, the working directory
// every agent session the scenario creates shares, with its sentinel file.
func ensureScenarioWorkingDir(h *ScenarioHarness) error {
	if h.workingDir != "" {
		return nil
	}
	cwd := filepath.Join(h.Home, "agent-session-cwd")
	if err := os.MkdirAll(cwd, 0o700); err != nil {
		return fmt.Errorf("create scenario working directory: %w", err)
	}
	h.workingDir, h.sentinel = cwd, []byte("deck must not alter user cwd\n")
	if err := os.WriteFile(filepath.Join(cwd, "sentinel"), h.sentinel, 0o600); err != nil {
		return fmt.Errorf("write working-directory sentinel: %w", err)
	}
	return nil
}

// typedFieldTail is the suffix of text a scrolling text field still shows
// once everything is typed: the last 20 runes (well inside the narrowest
// field a scenario's terminal gives, which leaves room for the "..." clip
// mark and the label).
func typedFieldTail(text string) string {
	runes := []rune(text)
	if len(runes) > 20 {
		runes = runes[len(runes)-20:]
	}
	return string(runes)
}

// typedEnvFieldTails is typedFieldTail for the create modal's Env field as it
// is DRAWN (SPEC §6.4): every non-empty value of a key matching
// *TOKEN*|*SECRET*|*KEY*|*PASSWORD*|*CREDENTIAL* (case-insensitive) is the
// fixed placeholder, one candidate per glyph set.
func typedEnvFieldTails(envText string) []string {
	var tails []string
	for _, placeholder := range []string{"••••••••", "********"} {
		entries := strings.Split(envText, ",")
		for i, entry := range entries {
			key, value, ok := strings.Cut(entry, "=")
			if !ok || value == "" {
				continue
			}
			upper := strings.ToUpper(key)
			for _, secret := range []string{"TOKEN", "SECRET", "KEY", "PASSWORD", "CREDENTIAL"} {
				if strings.Contains(upper, secret) {
					entries[i] = key + "=" + placeholder
					break
				}
			}
		}
		tails = append(tails, typedFieldTail(strings.Join(entries, ",")))
	}
	return tails
}

// clientCreatesAgentSessionWithProfileAndEnv is clientCreatesAgentSessionWithProfile's
// counterpart that also fills the Env field (createFieldRows field 5, two
// down-arrows past Permission profile (task 025 moved field navigation off
// tab): 3 Permission profile, 4 Launch args, 5 Env)
// with a comma-separated key=value entry before submitting. This is how a
// launch record carrying a custom environment key gets onto the audit log
// for a real create through the released TUI (task 019 / PRD requirement
// 10) -- the create modal's Agent must be a real adapter kind, never
// "shell", for the Env field to actually reach CreateAgent's launch path
// (the "shell" option in this modal bypasses it entirely, per this
// package's own standing gotcha).
func clientCreatesAgentSessionWithProfileAndEnv(ctx context.Context, clientName, kind, name, profile, envText string) error {
	h, client, err := positionCreateModalOnProfileField(ctx, clientName, kind, name, profile)
	if err != nil {
		return err
	}
	if err := client.Send("\x1b[B\x1b[B" + envText); err != nil {
		return err
	}
	time.Sleep(75 * time.Millisecond)
	// The Env field is a horizontally scrolling single-line editor: a value
	// wider than the field shows as "..." plus its tail, never in full
	// (internal/tui/lineedit), so waiting for the whole text can never match
	// a long value. Its tail is what is on screen once the LAST typed key has
	// been applied, which makes it the stronger sync for "everything typed".
	// SPEC §6.4: the Env field draws a secret-shaped key's value as the fixed
	// placeholder (the "••••••••" glyph, "********" under DECK_ASCII), so the
	// tail to wait for is the MASKED text's, not the typed text's.
	tails := typedEnvFieldTails(envText)
	if _, err := client.WaitForFrameFunc(ctx, false, func(frame string) bool {
		for _, tail := range tails {
			if strings.Contains(frame, tail) {
				return true
			}
		}
		return false
	}); err != nil {
		return fmt.Errorf("type Env field with %q (waiting for one of %q): %w", envText, tails, err)
	}
	// Durable sync point, never a frame wait on the transient "starting"
	// (task 026): see waitForAgentCreateRecorded.
	offsets := auditOffsets(h)
	if err := client.Send("\r"); err != nil {
		return err
	}
	return waitForAgentCreateRecorded(ctx, h, client, name, offsets)
}

// clientCreatesAgentSessionWithProfileAndLoginShell drives the real create
// modal exactly like clientCreatesAgentSessionWithProfile, then continues
// past Permission profile through Launch args, Env, Pre-launch command and
// Post-destroy command (internal/tui.createFieldRows field order: 3
// Permission profile, 4 Launch args, 5 Env, 6 Pre-launch command, 7
// Post-destroy command (task 026), 8 Login shell) onto the Login shell
// field, toggles it on with space, and submits (task 017, SPEC §6.3). It
// never types anything into the fields it moves through, so they keep
// their empty defaults.
func clientCreatesAgentSessionWithProfileAndLoginShell(ctx context.Context, clientName, kind, name, profile string) error {
	h, client, err := positionCreateModalOnProfileField(ctx, clientName, kind, name, profile)
	if err != nil {
		return err
	}
	if err := client.Send("\x1b[B\x1b[B\x1b[B\x1b[B\x1b[B"); err != nil {
		return err
	}
	time.Sleep(75 * time.Millisecond)
	if err := client.WaitForFrame(ctx, false, "Login shell"); err != nil {
		return fmt.Errorf("down-arrow onto Login shell field: %w", err)
	}
	if err := client.Send(" "); err != nil {
		return err
	}
	if err := client.WaitForFrame(ctx, false, "on (space toggles)"); err != nil {
		return fmt.Errorf("toggle Login shell on: %w", err)
	}
	// Durable sync point, never a frame wait on the transient "starting"
	// (task 026): see waitForAgentCreateRecorded.
	offsets := auditOffsets(h)
	if err := client.Send("\r"); err != nil {
		return err
	}
	return waitForAgentCreateRecorded(ctx, h, client, name, offsets)
}

// clientCreatesAgentSessionWithFailingPreLaunch drives the real create modal
// exactly like clientCreatesAgentSessionWithProfile, then continues past
// Permission profile through Launch args and Env (internal/tui.createFieldRows
// field order: 3 Permission profile, 4 Launch args, 5 Env, 6 Pre-launch
// command) onto the Pre-launch command field, types command verbatim, and
// submits (task 018, SPEC §6.4). command is expected to exit non-zero so
// reconciliation observes the pane as dead-with-nonzero-status rather than a
// clean stop (internal/service.reconcile's crashedPane path), the same
// mechanism crash.feature already proves for a killed agent — a failing
// pre_launch is just another way a pane can die before the agent argv ever
// execs (buildPaneCommand's `&&` short-circuit).
func clientCreatesAgentSessionWithFailingPreLaunch(ctx context.Context, clientName, kind, name, profile, command string) error {
	h, client, err := positionCreateModalOnProfileField(ctx, clientName, kind, name, profile)
	if err != nil {
		return err
	}
	if err := client.Send("\x1b[B\x1b[B\x1b[B"); err != nil {
		return err
	}
	time.Sleep(75 * time.Millisecond)
	if err := client.WaitForFrame(ctx, false, "Pre-launch command"); err != nil {
		return fmt.Errorf("down-arrow onto Pre-launch command field: %w", err)
	}
	if err := client.Send(command); err != nil {
		return err
	}
	time.Sleep(75 * time.Millisecond)
	if err := client.WaitForFrame(ctx, false, command); err != nil {
		return fmt.Errorf("type Pre-launch command field %q: %w", command, err)
	}
	// Durable sync point, never a frame wait on the transient "starting"
	// (task 026): see waitForAgentCreateRecorded.
	offsets := auditOffsets(h)
	if err := client.Send("\r"); err != nil {
		return err
	}
	return waitForAgentCreateRecorded(ctx, h, client, name, offsets)
}

// clientCreatesAgentSessionWithSucceedingPreLaunch is task 017/I-13's
// counterpart to clientCreatesAgentSessionWithFailingPreLaunch: the same
// keystroke-only route through the create dialog's Pre-launch command
// field, but with a command that exits zero, so buildPaneCommand's `&&`
// lets the agent argv run afterward in the same pane rather than
// short-circuiting. Nothing in this codebase's black-box coverage yet
// proves pre_launch actually ran (rather than being silently skipped) on
// the path where the agent goes on to start -- crash.feature's own
// pre_launch scenario only proves the failing half. privateTMuxSessionShows
// TextBeforeOtherText is what turns "the agent started" (already proven by
// agent_session.feature) into "pre_launch ran, and ran first".
func clientCreatesAgentSessionWithSucceedingPreLaunch(ctx context.Context, clientName, kind, name, profile, command string) error {
	h, client, err := positionCreateModalOnProfileField(ctx, clientName, kind, name, profile)
	if err != nil {
		return err
	}
	if err := client.Send("\x1b[B\x1b[B\x1b[B"); err != nil {
		return err
	}
	time.Sleep(75 * time.Millisecond)
	if err := client.WaitForFrame(ctx, false, "Pre-launch command"); err != nil {
		return fmt.Errorf("down-arrow onto Pre-launch command field: %w", err)
	}
	if err := client.Send(command); err != nil {
		return err
	}
	time.Sleep(75 * time.Millisecond)
	if err := client.WaitForFrame(ctx, false, command); err != nil {
		return fmt.Errorf("type Pre-launch command field %q: %w", command, err)
	}
	// Durable sync point, never a frame wait on the transient "starting"
	// (task 026): see waitForAgentCreateRecorded.
	offsets := auditOffsets(h)
	if err := client.Send("\r"); err != nil {
		return err
	}
	return waitForAgentCreateRecorded(ctx, h, client, name, offsets)
}

// privateTMuxSessionShowsTextBeforeOtherText polls the named session's own
// private tmux pane (capture-pane -p -S -, entirely independent of deck's
// own TUI screen) until it contains both first and second, then asserts
// first's earliest occurrence precedes second's -- proving order, not just
// presence, so a pre_launch marker being found anywhere in the pane is not
// mistaken for it having run before the agent.
func privateTMuxSessionShowsTextBeforeOtherText(ctx context.Context, name, first, second string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	slug, err := sessionSlugByName(h, name)
	if err != nil {
		return err
	}
	target := "deck_" + slug
	deadline := time.Now().Add(5 * time.Second)
	var output []byte
	for {
		output, err = tmuxOutput(ctx, h, "capture-pane", "-p", "-S", "-", "-t", target)
		if err == nil && strings.Contains(string(output), first) && strings.Contains(string(output), second) {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("session %q's private tmux pane never showed both %q and %q; last capture (err=%w):\n%s", name, first, second, err, string(output))
		}
		time.Sleep(50 * time.Millisecond)
	}
	text := string(output)
	if strings.Index(text, first) >= strings.Index(text, second) {
		return fmt.Errorf("session %q's private tmux pane showed %q at or after %q, want %q first:\n%s", name, first, second, first, text)
	}
	return nil
}

// positionCreateModalOnProfileField drives the real create modal by
// keystrokes only through name, cwd, Agent (cycled to kind) and Permission
// profile (cycled to profile), leaving the modal open with the cursor on
// the Permission profile field and not yet submitted. It is the shared
// prefix behind every create-flow step in this file, including the ones
// exercising the yolo double-gate (task 025), which need to act (or
// deliberately not act) between reaching the profile field and pressing
// enter.
func positionCreateModalOnProfileField(ctx context.Context, clientName, kind, name, profile string) (*ScenarioHarness, *ScreenDriver, error) {
	h, err := assertionHarness(ctx)
	if err != nil {
		return nil, nil, err
	}
	client, err := h.Client(clientName)
	if err != nil {
		return nil, nil, err
	}
	if err := ensureScenarioWorkingDir(h); err != nil {
		return nil, nil, err
	}
	if err := client.Send("n"); err != nil {
		return nil, nil, err
	}
	// ensureCreateModalAgent waits on the title-independent Agent row and
	// leaves the Agent field already reading kind, whatever agent task 024's
	// "(last used)" pre-selection put there -- unlike a literal wait for
	// "Create shell session", which hangs the whole scenario timeout once a
	// non-shell agent was created earlier in it (the CRITICAL FINDING; this
	// scenario creates two claude sessions in a row).
	if err := ensureCreateModalAgent(ctx, client, kind); err != nil {
		return nil, nil, fmt.Errorf("position create modal on agent %q: %w", kind, err)
	}
	if name != "" { // a blank name is the unnamed launch (R248)
		if err := client.SendAwaitingVisible(ctx, name, name); err != nil {
			return nil, nil, err
		}
	}
	if err := client.SendAwaitingVisible(ctx, "\x1b[B"+h.workingDir, h.workingDir); err != nil {
		return nil, nil, err
	}
	// Working directory -> Agent (already kind) -> Permission profile (↓,
	// task 025); no cycling needed on Agent since ensureCreateModalAgent
	// already put it there. Cycle right on Permission profile until it reads
	// profile -- its options depend on the now-selected agent, so read them
	// from the current frame rather than hard-coding claude/pi's lists here.
	if err := client.Send("\x1b[B\x1b[B"); err != nil {
		return nil, nil, err
	}
	if err := cycleFocusedCreateFieldTo(ctx, client, "Permission profile", profile); err != nil {
		return nil, nil, err
	}
	if err := client.WaitForFrame(ctx, false, profile+" (left/right cycles"); err != nil {
		return nil, nil, fmt.Errorf("cycle Permission profile field to %q: %w", profile, err)
	}
	if kind == "claude" && strings.Contains(os.Getenv("DECK_GODOG_TAGS"), "@real-agents") {
		if err := trustRealClaudeScenarioWorkingDirectory(h.workingDir); err != nil {
			return nil, nil, err
		}
	}
	return h, client, nil
}

// trustRealClaudeScenarioWorkingDirectory records the freshly generated scenario
// cwd as trusted in Claude's own user state before the TUI submits the create
// form. Otherwise a real interactive Claude correctly stops at its trust prompt
// and cannot emit SessionStart. The opt-in suite runs with an isolated HOME, so
// this never alters an operator's real configuration.
func trustRealClaudeScenarioWorkingDirectory(cwd string) error {
	home := envAbsPath("HOME")
	if home == "" {
		return fmt.Errorf("isolated real Claude HOME=%q is not an absolute path", os.Getenv("HOME"))
	}
	path := filepath.Join(home, ".claude.json")
	state := map[string]any{}
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &state); err != nil {
			return fmt.Errorf("decode isolated real Claude state: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("read isolated real Claude state: %w", err)
	}
	// The opt-in harness starts Claude in a fresh isolated HOME. Mark the
	// non-authentication onboarding as complete so the real CLI can initialize
	// its hooks immediately instead of waiting at the first-run theme screen.
	state["hasCompletedOnboarding"] = true
	projects, ok := state["projects"].(map[string]any)
	if !ok {
		projects = map[string]any{}
		state["projects"] = projects
	}
	project, ok := projects[cwd].(map[string]any)
	if !ok {
		project = map[string]any{}
		projects[cwd] = project
	}
	project["hasTrustDialogAccepted"] = true
	data, err := json.Marshal(state)
	if err != nil {
		return fmt.Errorf("encode isolated real Claude state: %w", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("trust real Claude scenario cwd: %w", err)
	}
	return nil
}

// cycleCreateFieldToValue moves onto the field the caller is currently
// positioned before (↓, task 025 -- the Agent field, in every current
// caller) and cycles right until want is on screen, matching one entry of
// order.
func cycleCreateFieldToValue(ctx context.Context, client *ScreenDriver, want string, order []string) error {
	if err := client.Send("\x1b[B"); err != nil {
		return err
	}
	if !slices.Contains(order, want) {
		return fmt.Errorf("%q is not one of the field's options %v", want, order)
	}
	if err := cycleFocusedCreateFieldTo(ctx, client, "Agent", want); err != nil {
		return err
	}
	return client.WaitForFrame(ctx, false, want+" (left/right cycles")
}

// clientOpensCreateModalForAgent opens the create modal and cycles only the
// Agent field to kind, leaving the modal open without filling name/cwd or
// submitting. internal/tui.createFieldRows renders every field's help text
// unconditionally, so this is enough for a caller to assert the Permission
// profile field's yolo-availability explanation (task 025) without needing
// a fully valid, submittable form.
func clientOpensCreateModalForAgent(ctx context.Context, clientName, kind string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	client, err := h.Client(clientName)
	if err != nil {
		return err
	}
	if err := client.Send("n"); err != nil {
		return err
	}
	// Title-independent (F19): the modal title is "Create shell session"
	// only while shell is the pre-selected agent (internal/tui.createBody)
	// and a plain "Create session" otherwise, so a literal wait for the
	// shell title hangs the whole scenario timeout once a non-shell kind
	// (this caller's own kind parameter may itself be non-shell) was
	// pre-selected from an earlier create in the same scenario. The Agent
	// row itself, by contrast, is rendered unconditionally by createFieldRows.
	if err := client.WaitForFrame(ctx, false, "Agent: "); err != nil {
		return err
	}
	// One down-arrow (task 025 moved field navigation off tab): Name ->
	// Working directory. cycleCreateFieldToValue's own leading down-arrow
	// then moves Working directory -> Agent.
	if err := client.Send("\x1b[B"); err != nil {
		return err
	}
	time.Sleep(50 * time.Millisecond)
	return cycleCreateFieldToValue(ctx, client, kind, createAgentOptionsOrder)
}

// createAgentOptionsOrder mirrors internal/tui.createAgentOptions. It is
// duplicated here, not imported, because this file is deliberately a
// black-box observer of the released binary (see registerBlackBoxAssertionSteps).
var createAgentOptionsOrder = []string{"shell", "claude", "pi"}

// ensureCreateModalAgent leaves a just-opened create modal's Agent field
// reading want with focus back on Name, whatever agent task 024's
// "(last used)" pre-selection put there.
//
// It exists because the modal title every create step used to wait for is
// "Create shell session" only while the pre-selected agent is shell and a
// plain "Create session" otherwise (internal/tui.createBody), so a step
// that hard-codes the shell title hangs for the whole scenario timeout as
// soon as a non-shell session was created earlier in the same scenario
// (event_log.feature does exactly that). Waiting on the Agent row, which
// createFieldRows renders unconditionally, is title-independent; cycling to
// want by reading the frame rather than counting presses from a presumed
// starting option is pre-selection-independent.
func ensureCreateModalAgent(ctx context.Context, client *ScreenDriver, want string) error {
	if err := client.WaitForFrame(ctx, false, "Agent: "); err != nil {
		return fmt.Errorf("wait for the create modal to open: %w", err)
	}
	marker := "Agent: " + want + " (left/right cycles"
	matchesMarker := func(frame string) bool {
		return strings.Contains(dewrapCreateModalAgentRow(frame), marker)
	}
	if matchesMarker(client.Frame(false)) {
		return nil
	}
	// Name -> Working directory -> Agent (↑/↓ move between fields, task 025).
	if err := client.Send("\x1b[B\x1b[B"); err != nil {
		return err
	}
	if err := cycleFocusedCreateFieldTo(ctx, client, "Agent", want); err != nil {
		return err
	}
	if _, err := client.WaitForFrameFunc(ctx, false, matchesMarker); err != nil {
		return fmt.Errorf("cycle the create modal's Agent field to %q: %w", want, err)
	}
	// Back up to Name, which is where every caller starts typing.
	if err := client.Send("\x1b[A\x1b[A"); err != nil {
		return err
	}
	return client.WaitForFrame(ctx, false, "> Name:")
}

// cycleFocusedCreateFieldTo cycles the create modal's cycling field label
// (one the caller has just sent the ↓ arrows to focus) right until its
// value reads want, one right arrow at a time: it first waits for the field
// to render focused ("> <label>: "), then after every arrow waits for a
// frame showing that field's value changed before deciding whether another
// is needed.
//
// Task 026 (permission_modes.feature:29, 1/20 -race): the loops this
// replaces sent an arrow, slept 25 ms and re-read the frame; whenever the
// render lagged those sleeps (routinely, under -race) they read a stale
// value and sent arrows past want, which then never appeared. Reading the
// frame only after it reflects the previous arrow cannot overshoot.
func cycleFocusedCreateFieldTo(ctx context.Context, client *ScreenDriver, label, want string) error {
	ctx, cancel := withDefaultWaitDeadline(ctx)
	defer cancel()
	focused := func(frame string) bool {
		_, ok := focusedCreateFieldValue(frame, label)
		return ok
	}
	frame, err := client.WaitForFrameFunc(ctx, false, focused)
	if err != nil {
		return fmt.Errorf("create modal field %q never rendered focused: %w\nframe:\n%s", label, err, frame)
	}
	current, _ := focusedCreateFieldValue(frame, label)
	seen := map[string]bool{}
	for current != want {
		if seen[current] {
			return fmt.Errorf("create modal field %q cycled back to %q without ever reading %q (values seen: %v)", label, current, want, seen)
		}
		seen[current] = true
		if err := client.Send("\x1b[C"); err != nil { // right arrow
			return err
		}
		prev := current
		changed := func(frame string) bool {
			v, ok := focusedCreateFieldValue(frame, label)
			return ok && v != prev
		}
		if frame, err = client.WaitForFrameFunc(ctx, false, changed); err != nil {
			return fmt.Errorf("create modal field %q still read %q after a right arrow (want %q): %w\nframe:\n%s\ninput:\n%s", label, prev, want, err, frame, client.sentLog())
		}
		current, _ = focusedCreateFieldValue(frame, label)
	}
	return nil
}

// focusedCreateFieldValue returns the value the create modal renders for
// label while that field holds the "> " focus marker: the first word after
// "> <label>: " on its row, or, when the dialog's word-wrap pushed the value
// onto the next grid row (the [26,80] width clamp, see
// dewrapCreateModalAgentRow), the first word of that row. Every cycling
// field's values (agent kinds, permission profiles) are single words.
func focusedCreateFieldValue(frame, label string) (string, bool) {
	key := "> " + label + ": "
	lines := strings.Split(frame, "\n")
	for i, line := range lines {
		idx := strings.Index(line, key)
		if idx < 0 {
			continue
		}
		rest := line[idx+len(key):]
		if end := strings.IndexAny(rest, "|\u2502"); end >= 0 {
			rest = rest[:end]
		}
		if fields := strings.Fields(rest); len(fields) > 0 {
			return fields[0], true
		}
		if i+1 < len(lines) {
			if fields := strings.Fields(stripDialogBoxBorder(lines[i+1])); len(fields) > 0 {
				return fields[0], true
			}
		}
		return "", false
	}
	return "", false
}

// dewrapCreateModalAgentRow undoes the dialog box's own word-wrap on the
// Agent field's row before ensureCreateModalAgent matches against it.
// createFieldRows wraps every field's "value (left/right cycles: ...)"
// hint onto the dialog's fixed content width, and that width is itself
// clamped as low as 26 columns by the [26,80] viewport clamp
// (kill_delete_undo.feature's "width is 80% of the viewport clamped to
// [26,80]" scenario forces exactly this) -- narrow enough that "Agent: "
// and its value land on one grid row while "(left/right cycles" lands on
// the next. A plain substring wait across the joined frame can never match
// there because NormalizeFrame's row join is a literal "\n", which sits
// right in the middle of the literal. This finds the row containing
// "Agent: ", strips that row's and the following row's dialog-box
// border/padding, and joins what is left with a single space --
// reconstructing the same logical line createFieldRows produced before the
// box wrapped it, so the Agent value itself still has to appear right
// after "Agent: " and right before "(left/right cycles" to match.
func dewrapCreateModalAgentRow(frame string) string {
	lines := strings.Split(frame, "\n")
	for i, line := range lines {
		if !strings.Contains(line, "Agent: ") {
			continue
		}
		joined := stripDialogBoxBorder(line)
		if i+1 < len(lines) {
			joined += " " + stripDialogBoxBorder(lines[i+1])
		}
		return joined
	}
	return frame
}

// stripDialogBoxBorder removes one grid row's dialog-box border characters
// ("| ... |") and the padding immediately inside them, leaving just the
// field text createFieldRows produced. Used only by
// dewrapCreateModalAgentRow.
func stripDialogBoxBorder(line string) string {
	s := strings.TrimSpace(line)
	s = strings.TrimPrefix(s, "|")
	s = strings.TrimSuffix(s, "|")
	return strings.TrimSpace(s)
}

// startNamedClientWithSlowReconcile gives stale-frame race scenarios a
// deterministic window in which a durable external write cannot be picked up
// by the periodic list refresh before the scenario sends its next key.
func startNamedClientWithSlowReconcile(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	client, err := h.StartNamedClient(ctx, name, "DECK_RECONCILE_MS=5000")
	if err != nil {
		return err
	}
	return client.WaitForFrame(ctx, false, "deck - sessions")
}

// clientPressesResumeOnNamedSession moves the list selection to the row
// whose name is want (by repeated down-arrows from the top of the list,
// matching the selection marker rendered by internal/tui.listView) and then
// sends the `r` resume key.
func clientPressesResumeOnNamedSession(ctx context.Context, clientName, want string) (err error) {
	defer withholdPromptsFrom(ctx, &err)
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	client, err := h.Client(clientName)
	if err != nil {
		return err
	}
	return selectSessionByNameThenSend(ctx, client, want, "r")
}

// clientPressesRestartOnNamedSession is clientPressesResumeOnNamedSession's
// `R` (task 022) counterpart: selects the named row the same way, then
// sends "R" instead of "r" -- restart is only meaningful (and only
// accepted) on a session that is NOT already stopped, unlike resume.
func clientPressesRestartOnNamedSession(ctx context.Context, clientName, want string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	client, err := h.Client(clientName)
	if err != nil {
		return err
	}
	return selectSessionByNameThenSend(ctx, client, want, "R")
}

func sessionIDByName(h *ScenarioHarness, name string) (string, error) {
	db, err := openObservedDatabase(h)
	if err != nil {
		return "", err
	}
	defer db.Close()
	var id string
	where, args := h.sessionRowFilter(name)
	if err := db.QueryRow(`SELECT id FROM sessions WHERE `+where, args...).Scan(&id); err != nil {
		return "", fmt.Errorf("observe session %q id: %w", name, err)
	}
	return id, nil
}

func sessionConversationID(h *ScenarioHarness, name string) (string, error) {
	db, err := openObservedDatabase(h)
	if err != nil {
		return "", err
	}
	defer db.Close()
	var conversationID sql.NullString
	where, args := h.sessionRowFilter(name)
	if err := db.QueryRow(`SELECT conversation_id FROM sessions WHERE `+where, args...).Scan(&conversationID); err != nil {
		return "", fmt.Errorf("observe session %q conversation id: %w", name, err)
	}
	return conversationID.String, nil
}

func sessionHasNonEmptyConversationID(ctx context.Context, name string) (err error) {
	defer withholdPromptsFrom(ctx, &err)
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	id, err := sessionConversationID(h, name)
	if err != nil {
		return err
	}
	if id == "" {
		return fmt.Errorf("session %q has no conversation id", name)
	}
	return nil
}

// sessionHasLoginShellEnabled asserts SPEC §6.3's login_shell column is set
// on the named row, reading it back from the database rather than the TUI.
func sessionHasLoginShellEnabled(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := openObservedDatabase(h)
	if err != nil {
		return err
	}
	defer db.Close()
	var loginShell int
	if err := db.QueryRow(`SELECT login_shell FROM sessions WHERE name = ?`, name).Scan(&loginShell); err != nil {
		return fmt.Errorf("observe session %q login_shell: %w", name, err)
	}
	if loginShell != 1 {
		return fmt.Errorf("session %q login_shell = %d, want 1", name, loginShell)
	}
	return nil
}

// sessionHasNonEmptyCapturedPath proves a login_shell=1 row still stores its
// create-time captured_path (task 017: it is never cleared, only marked
// advisory), by reading the column back from the database directly.
func sessionHasNonEmptyCapturedPath(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := openObservedDatabase(h)
	if err != nil {
		return err
	}
	defer db.Close()
	var capturedPath string
	if err := db.QueryRow(`SELECT captured_path FROM sessions WHERE name = ?`, name).Scan(&capturedPath); err != nil {
		return fmt.Errorf("observe session %q captured_path: %w", name, err)
	}
	if capturedPath == "" {
		return fmt.Errorf("session %q captured_path is empty, want non-empty", name)
	}
	return nil
}

// sessionHasCapturedPathMarkedAdvisory asserts the persisted, queryable
// marking task 017 requires (store.Session.CapturedPathAdvisory, backed by
// the login_shell column, per SPEC §6.3: "enabling login_shell marks
// captured_path advisory") by re-deriving the same boolean the store
// package computes, straight off the database, independent of any Go
// internals under test.
func sessionHasCapturedPathMarkedAdvisory(ctx context.Context, name string) error {
	return sessionHasLoginShellEnabled(ctx, name)
}

func sessionsHaveDifferentConversationIDs(ctx context.Context, first, second string) (err error) {
	defer withholdPromptsFrom(ctx, &err)
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	firstID, err := sessionConversationID(h, first)
	if err != nil {
		return err
	}
	secondID, err := sessionConversationID(h, second)
	if err != nil {
		return err
	}
	if firstID == "" || secondID == "" {
		return fmt.Errorf("session %q or %q has no conversation id (%q, %q)", first, second, firstID, secondID)
	}
	if firstID == secondID {
		return fmt.Errorf("sessions %q and %q share conversation id %q", first, second, firstID)
	}
	return nil
}

// launchArgvRecordsForSession returns every launch record's argv for the
// named session, oldest first, by joining the audit log's session_id
// against the store's own id for name. It never imports internal/audit or
// internal/store: everything is observed through the released JSONL file
// and SQLite database, matching this package's black-box discipline.
func launchArgvRecordsForSession(h *ScenarioHarness, name string) ([][]string, error) {
	sessionID, err := sessionIDByName(h, name)
	if err != nil {
		return nil, err
	}
	records, err := readAudit(h)
	if err != nil {
		return nil, err
	}
	var argvRecords [][]string
	for _, record := range records {
		var event, recordSessionID string
		_ = json.Unmarshal(record["event"], &event)
		_ = json.Unmarshal(record["session_id"], &recordSessionID)
		if event != "launch" || recordSessionID != sessionID {
			continue
		}
		var argv []string
		if raw, ok := record["argv"]; ok {
			if err := json.Unmarshal(raw, &argv); err != nil {
				return nil, fmt.Errorf("parse launch argv for session %q: %w", name, err)
			}
		}
		argvRecords = append(argvRecords, argv)
	}
	return argvRecords, nil
}

func mostRecentLaunchArgvForSession(h *ScenarioHarness, name string) ([]string, error) {
	records, err := launchArgvRecordsForSession(h, name)
	if err != nil {
		return nil, err
	}
	if len(records) == 0 {
		return nil, fmt.Errorf("audit log has no launch record for session %q", name)
	}
	return records[len(records)-1], nil
}

// launchArgvForSessionContains is the one entry point that must poll rather
// than read once: it is always the FIRST audit-log assertion right after a
// screen-based wait for "starting" following a `r` keypress. "screen
// contains starting" only proves the deck client's OWN terminal grid shows
// that string; it gives no cross-process ordering guarantee with the audit
// JSONL file being written by that same deck subprocess's Resume() call.
// Program order inside deck does guarantee the audit.Launch write completes
// before the store row (and therefore the rendered status) ever reaches
// "starting", but nothing here synchronizes THIS test process's read of the
// file with that write actually having been scheduled and become visible;
// the two are only loosely ordered by wall-clock proximity. Polling for up
// to 2s (the same pattern databaseSessionStatus above already uses for the
// analogous DB-vs-screen gap) closes that gap without weakening what is
// asserted: this still fails hard if --resume never appears. Every OTHER
// launch-argv assertion in this file runs strictly after this one has
// already observed the record, so they stay single-shot reads.
func launchArgvForSessionContains(ctx context.Context, name, want string) (err error) {
	defer withholdPromptsFrom(ctx, &err)
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(2 * time.Second)
	var lastArgv []string
	var lastErr error
	for {
		argv, argvErr := mostRecentLaunchArgvForSession(h, name)
		if argvErr == nil && argvContains(argv, want) {
			return nil
		}
		lastArgv, lastErr = argv, argvErr
		if time.Now().After(deadline) {
			if lastErr != nil {
				return lastErr
			}
			return fmt.Errorf("most recent launch argv for session %q = %q, does not contain %q", name, lastArgv, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// launchArgvForSessionContainsOwnConversationID asserts the named session's
// most recent launch argv contains that session's own persisted conversation
// id, resolved from the state database rather than hard-coded, so a resume
// argv's `--resume <id>` is proven to carry the session's own id and not
// merely the literal `--resume` flag (PRD requirement 22 / operator
// steering 003).
func launchArgvForSessionContainsOwnConversationID(ctx context.Context, name, self string) (err error) {
	defer withholdPromptsFrom(ctx, &err)
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	if name != self {
		return fmt.Errorf("expected session name %q to match itself %q", name, self)
	}
	selfID, err := sessionConversationID(h, self)
	if err != nil {
		return err
	}
	if selfID == "" {
		return fmt.Errorf("session %q has no conversation id", self)
	}
	argv, err := mostRecentLaunchArgvForSession(h, name)
	if err != nil {
		return err
	}
	if !argvContains(argv, selfID) {
		return fmt.Errorf("most recent launch argv for session %q = %q, does not contain session %q's own conversation id %q", name, argv, self, selfID)
	}
	return nil
}

// rememberSessionConversationID captures the named session's current,
// non-empty conversation id so later steps can prove a restart kept that
// exact id (R207, #70).
func rememberSessionConversationID(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	id, err := sessionConversationID(h, name)
	if err != nil {
		return err
	}
	if id == "" {
		return fmt.Errorf("session %q has no conversation id to remember", name)
	}
	if h.rememberedConversationIDs == nil {
		h.rememberedConversationIDs = make(map[string]string)
	}
	h.rememberedConversationIDs[name] = id
	return nil
}

func rememberedConversationID(h *ScenarioHarness, name string) (string, error) {
	id, ok := h.rememberedConversationIDs[name]
	if !ok {
		return "", fmt.Errorf("session %q's conversation id was never remembered", name)
	}
	return id, nil
}

// sessionStillHasRememberedConversationID asserts the state row's
// conversation id equals the one rememberSessionConversationID captured.
func sessionStillHasRememberedConversationID(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	want, err := rememberedConversationID(h, name)
	if err != nil {
		return err
	}
	got, err := sessionConversationID(h, name)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("session %q conversation id = %q, want the remembered %q", name, got, want)
	}
	return nil
}

// launchArgvContainsRememberedConversationID asserts the most recent launch
// argv carries the remembered conversation id, not merely the row's current
// one.
func launchArgvContainsRememberedConversationID(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	want, err := rememberedConversationID(h, name)
	if err != nil {
		return err
	}
	argv, err := mostRecentLaunchArgvForSession(h, name)
	if err != nil {
		return err
	}
	if !argvContains(argv, want) {
		return fmt.Errorf("most recent launch argv for session %q = %q, does not contain the remembered conversation id %q", name, argv, want)
	}
	return nil
}

// launchArgvForSessionDoesNotContainOthersConversationID asserts the named
// session's most recent launch argv never contains other's conversation id,
// proving two sessions sharing one cwd cannot leak each other's id into a
// resume argv (task 024).
func launchArgvForSessionDoesNotContainOthersConversationID(ctx context.Context, name, other string) (err error) {
	defer withholdPromptsFrom(ctx, &err)
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	otherID, err := sessionConversationID(h, other)
	if err != nil {
		return err
	}
	if otherID == "" {
		return fmt.Errorf("session %q has no conversation id", other)
	}
	argv, err := mostRecentLaunchArgvForSession(h, name)
	if err != nil {
		return err
	}
	if argvContains(argv, otherID) {
		return fmt.Errorf("most recent launch argv for session %q = %q, unexpectedly contains session %q's conversation id %q", name, argv, other, otherID)
	}
	return nil
}

func launchArgvForSessionDoesNotContain(ctx context.Context, name, unwanted string) (err error) {
	defer withholdPromptsFrom(ctx, &err)
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	argv, err := mostRecentLaunchArgvForSession(h, name)
	if err != nil {
		return err
	}
	if argvContains(argv, unwanted) {
		return fmt.Errorf("most recent launch argv for session %q = %q, unexpectedly contains %q", name, argv, unwanted)
	}
	return nil
}

// argvContains reports whether any argv token itself contains want, so a
// step can assert against a substring of one token (e.g. a UUID embedded
// after a flag) as well as an exact token.
func argvContains(argv []string, want string) bool {
	for _, token := range argv {
		if strings.Contains(token, want) {
			return true
		}
	}
	return false
}

func auditHasLaunchRecordCountForSession(ctx context.Context, want int, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	records, err := launchArgvRecordsForSession(h, name)
	if err != nil {
		return err
	}
	if len(records) != want {
		return fmt.Errorf("audit log has %d launch records for session %q, want %d", len(records), name, want)
	}
	return nil
}

// auditHasLaunchRecordCountForSessionWithinReconcileInterval polls the audit
// log rather than reading it once (task 210, steer 019 §2's dominant
// restart-scenario failure, root-caused this iteration): the raw pane
// content a preceding "screen contains 'fake-claude resume:'" step observes
// comes from deck's passive preview attaching to the freshly recreated tmux
// pane -- a channel entirely independent of, and never ordered against, the
// Restart/Resume call's own subsequent in-process audit.Launch append. The
// fake agent can print its resume banner to the pty microseconds after
// tmux creates the pane, before deck's own goroutine even reaches the audit
// write, especially under host CPU contention; nothing in SPEC promises the
// audit record lands before the pane's own output becomes observable. This
// mirrors the same reasoning and idiom as
// deckSelectionBufferEventuallyContains (features/interactive_selection_test.go):
// bounded polling for a fact that is only eventually, not lockstep,
// consistent with an already-observed asynchronous side effect -- not a
// sleep or widened checkpoint papering over a one-off miss. It still fails
// outright, with no retry, if the count is never reached inside the bound.
func auditHasLaunchRecordCountForSessionWithinReconcileInterval(ctx context.Context, want int, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(reconcileIntervalPollDeadline(racebuild.Enabled))
	var lastLen int
	var lastErr error
	for {
		records, err := launchArgvRecordsForSession(h, name)
		lastLen, lastErr = len(records), err
		if err == nil && lastLen == want {
			return nil
		}
		if !time.Now().Before(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if lastErr != nil {
		return fmt.Errorf("audit log never reached %d launch records for session %q within one reconcile interval: %w", want, name, lastErr)
	}
	return fmt.Errorf("audit log has %d launch records for session %q, want %d, even after waiting one reconcile interval", lastLen, name, want)
}

// launchRecordEnvKeysForSession returns the MOST RECENT launch record's
// env_keys for the named session (task 019 / PRD requirement 10: the audit
// log records the names of every applied environment variable, never a
// value, for create and resume). It is deliberately built the same way
// launchArgvRecordsForSession/mostRecentLaunchArgvForSession are: reading
// only the released JSONL file and the store's own session id, never
// internal/audit's Go types.
func launchRecordEnvKeysForSession(h *ScenarioHarness, name string) ([]string, error) {
	sessionID, err := sessionIDByName(h, name)
	if err != nil {
		return nil, err
	}
	records, err := readAudit(h)
	if err != nil {
		return nil, err
	}
	var keys []string
	found := false
	for _, record := range records {
		var event, recordSessionID string
		_ = json.Unmarshal(record["event"], &event)
		_ = json.Unmarshal(record["session_id"], &recordSessionID)
		if event != "launch" || recordSessionID != sessionID {
			continue
		}
		var envKeys []string
		if raw, ok := record["env_keys"]; ok {
			if err := json.Unmarshal(raw, &envKeys); err != nil {
				return nil, fmt.Errorf("parse launch env_keys for session %q: %w", name, err)
			}
		}
		keys, found = envKeys, true
	}
	if !found {
		return nil, fmt.Errorf("audit log has no launch record for session %q", name)
	}
	return keys, nil
}

// mostRecentLaunchRecordHasEnvKey polls up to 2s for the same reason
// launchArgvForSessionContains does (its own comment explains the
// cross-process ordering gap between this test process's file read and the
// deck subprocess's audit.Launch write): it is used right after a
// screen-based wait for "starting", which only proves the client's own
// terminal grid updated, not that the audit JSONL write is yet visible to
// this process.
func mostRecentLaunchRecordHasEnvKey(ctx context.Context, name, key string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(2 * time.Second)
	var lastKeys []string
	var lastErr error
	for {
		keys, keysErr := launchRecordEnvKeysForSession(h, name)
		if keysErr == nil {
			for _, candidate := range keys {
				if candidate == key {
					return nil
				}
			}
		}
		lastKeys, lastErr = keys, keysErr
		if time.Now().After(deadline) {
			if lastErr != nil {
				return lastErr
			}
			return fmt.Errorf("most recent launch record's env_keys for session %q = %q, does not name %q", name, lastKeys, key)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// auditLogFileNeverContains reads $DECK_HOME/log/deck.jsonl's raw bytes
// (never a parsed record, never internal/audit's Go types -- task 019's
// literal "assertions read the file, not Go internals") and fails if
// forbidden appears anywhere in it at all. Callers pass an environment
// VALUE here, never a key name: this is the file-wide proof that no
// environment value the audit log ever applies leaks into the one place
// that is supposed to record only argv and key names (PRD requirement 10,
// SPEC §6.4).
func auditLogFileNeverContains(ctx context.Context, forbidden string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(h.Home, "log", "deck.jsonl"))
	if err != nil {
		return fmt.Errorf("read audit log: %w", err)
	}
	if strings.Contains(string(data), forbidden) {
		return fmt.Errorf("audit log unexpectedly contains %q", forbidden)
	}
	return nil
}

func exactlyNPrivateSessionsMatchSlug(ctx context.Context, want int, slug string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	names, err := listPrivateSessionNames(ctx, h.Socket, privateListSettle)
	if err != nil {
		return err
	}
	got := 0
	for _, name := range names {
		if name == slug {
			got++
		}
	}
	if got != want {
		return fmt.Errorf("private tmux sessions matching slug %q = %d, want %d", slug, got, want)
	}
	return nil
}

// noPrivateTMuxSessionExists asserts the scenario's private tmux server has
// no live session at all, the black-box fact SPEC §13.4's T1 scenario names
// ("no tmux session exists"): after a reboot stand-in (kill-server) and a
// deck restart, nothing is auto-started.
func noPrivateTMuxSessionExists(ctx context.Context) (err error) {
	defer withholdPromptsFrom(ctx, &err)
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	names, err := listPrivateSessionNames(ctx, h.Socket, privateListSettle)
	if err != nil {
		return err
	}
	if len(names) != 0 {
		return fmt.Errorf("private tmux server has %d live session(s), want none: %v", len(names), names)
	}
	return nil
}

// sessionSlugByName reads the store's own slug column for name (see
// internal/store.Slug), rather than reimplementing that conversion here, so
// this file stays a pure observer of what deck itself decided.
func sessionSlugByName(h *ScenarioHarness, name string) (string, error) {
	db, err := openObservedDatabase(h)
	if err != nil {
		return "", err
	}
	defer db.Close()
	var slug string
	where, args := h.sessionRowFilter(name)
	if err := db.QueryRow(`SELECT slug FROM sessions WHERE `+where, args...).Scan(&slug); err != nil {
		return "", fmt.Errorf("observe session %q slug: %w", name, err)
	}
	return slug, nil
}

// sessionReplaysOwnMessageNotAnothers waits for the fixture's own durable
// replay receipt (DECK_HOME/log/fake-claude-replay-receipts.log, one
// "<conversation id> <launch generation> <sha256 of the rendered replay line>"
// line per --resume that rendered its replay, see cmd/fake-claude's
// replayReceiptName) for THIS session's most recent resume, and asserts its
// digest is that of the line carrying the last turn this session's
// conversation had saved before that resume, never other's. Both expected
// turns are the ones noteLastSavedTurnsBeforeResume read before the resume
// started, never the transcript as the resume left it: a resume that records
// a turn of its own and replays it instead of the history it resumed is the
// wrong replay this step exists to refuse. The resume is identified by the
// launch generation deck minted for it and left on the row (SPEC §9.3:
// launch_lease_owner keeps "#<generation>" after the lease is released), which
// deck also exported into the resumed pane as DECK_LAUNCH_GENERATION; an
// earlier resume of the same conversation carries a different generation, so
// its receipt never answers for this one. It reads the receipt, not the
// resumed pane: the fixture wrapper's pane lives only ~0.5s after the
// fixture's own exit (see installFakeClaudeOnPATH), and a loaded host can
// spend that window before the first capture. Once the receipt is accepted,
// no file under DECK_HOME/log (deck's audit log, the fixture's receipts) may
// hold the replayed turn. The receipt and every diagnostic here carry
// digests, ids and sizes only, never the replayed text or a transcript entry.
func sessionReplaysOwnMessageNotAnothers(ctx context.Context, name, other string) (err error) {
	defer withholdPromptsFrom(ctx, &err)
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	conversationID, err := sessionConversationID(h, name)
	if err != nil {
		return err
	}
	generation, err := sessionLaunchGeneration(h, name)
	if err != nil {
		return err
	}
	ownMessage, ok := h.notedTurns[name]
	if !ok {
		return fmt.Errorf("session %q's last saved turn was never noted before its resume, so no replay of it can be judged", name)
	}
	othersMessage, ok := h.notedTurns[other]
	if !ok {
		return fmt.Errorf("session %q's last saved turn was never noted before %q's resume", other, name)
	}
	resume := replayResume{session: name, other: other, conversationID: conversationID, launchGeneration: generation}
	logDir := filepath.Join(h.Home, "log")
	if err := awaitReplayReceipt(filepath.Join(logDir, "fake-claude-replay-receipts.log"), resume, ownMessage, othersMessage, 3*time.Second); err != nil {
		return err
	}
	return logDirectoryLacks(logDir, map[string]string{name: ownMessage, other: othersMessage})
}

// logDirectoryLacks fails when any file under dir holds one of the turns,
// raw or as a JSON string body. It names the file, the session whose turn it
// holds and the byte offset, never the turn or the bytes around it.
func logDirectoryLacks(dir string, turns map[string]string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("read log directory %q: %w", dir, err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return fmt.Errorf("read log file %q: %w", entry.Name(), err)
		}
		for session, turn := range turns {
			if turn == "" {
				continue
			}
			if form, at := textFormIndex(data, []byte(turn)); at >= 0 {
				return fmt.Errorf("log file %q holds session %q's saved turn (%d bytes) %s at byte offset %d", entry.Name(), session, len(turn), form, at)
			}
		}
	}
	return nil
}

// textFormIndex finds text in data raw or as a JSON string body, and names
// the form it found.
func textFormIndex(data, text []byte) (form string, at int) {
	if at := bytes.Index(data, text); at >= 0 {
		return "verbatim", at
	}
	if at := bytes.Index(data, jsonEscaped(text)); at >= 0 {
		return "JSON-escaped", at
	}
	return "", -1
}

// replayResume names the one resume whose rendered replay a receipt must
// attest: the session, its conversation, and the launch generation of that
// resume.
type replayResume struct {
	session, other   string
	conversationID   string
	launchGeneration string
}

// awaitReplayReceipt polls path until it holds a receipt for resume's
// conversation AND launch generation, then checks its digest. A missing
// receipt for that resume fails after wait, however many receipts earlier
// resumes of the conversation left.
func awaitReplayReceipt(path string, resume replayResume, ownMessage, othersMessage string, wait time.Duration) error {
	if resume.conversationID == "" {
		return fmt.Errorf("session %q has no conversation id to find a replay receipt for", resume.session)
	}
	if resume.launchGeneration == "" {
		return fmt.Errorf("session %q's row names no launch generation, so no resume of it can be told apart from another", resume.session)
	}
	if ownMessage == "" {
		return fmt.Errorf("session %q has no recorded message to replay", resume.session)
	}
	deadline := time.Now().Add(wait)
	for {
		data, readErr := os.ReadFile(path)
		if readErr != nil && !os.IsNotExist(readErr) {
			return fmt.Errorf("read replay receipts %q: %w", path, readErr)
		}
		digest, found, earlier := replayReceiptFor(string(data), resume.conversationID, resume.launchGeneration)
		if found {
			return checkReplayReceipt(resume.session, resume.other, digest, ownMessage, othersMessage)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("replay receipts %q never recorded a rendered replay for session %q's resume (launch generation %.8s); %d receipt(s) name other launches of its conversation (%d bytes)",
				path, resume.session, resume.launchGeneration, earlier, len(data))
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// sessionLaunchGeneration reads the generation half of the row's
// launch_lease_owner ("pid@boot_id#<generation>", internal/store's
// splitOwnerGeneration): the launch deck most recently started for it, or ""
// if it never took a launch lease (a created row's first launch takes none).
func sessionLaunchGeneration(h *ScenarioHarness, name string) (string, error) {
	db, err := openObservedDatabase(h)
	if err != nil {
		return "", err
	}
	defer db.Close()
	var owner sql.NullString
	where, args := h.sessionRowFilter(name)
	if err := db.QueryRow(`SELECT launch_lease_owner FROM sessions WHERE `+where, args...).Scan(&owner); err != nil {
		return "", fmt.Errorf("observe session %q launch lease owner: %w", name, err)
	}
	_, generation, _ := strings.Cut(owner.String, "#")
	return generation, nil
}

// replayLineDigest is the digest the fixture receipts for a replay of message.
func replayLineDigest(message string) string {
	sum := sha256.Sum256([]byte("fake-claude replay: " + message + "\n"))
	return hex.EncodeToString(sum[:])
}

// checkReplayReceipt accepts digest only when it is the digest of the
// session's own last message's replay line.
func checkReplayReceipt(name, other, digest, ownMessage, othersMessage string) error {
	if digest == replayLineDigest(ownMessage) {
		return nil
	}
	if othersMessage != "" && digest == replayLineDigest(othersMessage) {
		return fmt.Errorf("session %q's resume unexpectedly replayed session %q's message", name, other)
	}
	return fmt.Errorf("session %q's resume receipted a replay (digest %.12s) that is not its own last message", name, digest)
}

// replayReceiptFor returns the digest the fixture's receipt log records for
// the resume of conversationID launched as generation, the last one if the
// log somehow names that launch twice, whether it names that launch at all,
// and how many receipts name the conversation under any other generation.
// Lines not of the three-field receipt shape are ignored.
func replayReceiptFor(log, conversationID, generation string) (digest string, found bool, others int) {
	for _, line := range strings.Split(log, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 || fields[0] != conversationID {
			continue
		}
		if fields[1] != generation {
			others++
			continue
		}
		digest, found = fields[2], true
	}
	return digest, found, others
}

// sessionLastMessage reads the fake-claude transcript fixture path/format
// directly (cmd/fake-claude's transcriptPath/appendMessage), keyed by the
// session's own conversation id and the scenario's fixture HOME/cwd, and
// returns the last recorded message line, or "" if the transcript does not
// exist yet.
func sessionLastMessage(h *ScenarioHarness, name string) (string, error) {
	if h.agentHOMEDir == "" {
		return "", fmt.Errorf("fixture HOME directory was not configured (call the fake claude PATH step first)")
	}
	conversationID, err := sessionConversationID(h, name)
	if err != nil {
		return "", err
	}
	if conversationID == "" {
		return "", fmt.Errorf("session %q has no conversation id", name)
	}
	project := agent.ClaudeProjectDir(h.workingDir)
	return transcriptLastMessage(filepath.Join(h.agentHOMEDir, ".claude", "projects", project, conversationID+".jsonl"), name)
}

// transcriptLastMessage returns the last prompt recorded in the transcript at
// path, or "" if it does not exist. A transcript entry is pane-bound text, so
// a diagnostic names the entry by number, size and decode-error shape only.
func transcriptLastMessage(path, name string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", fmt.Errorf("read transcript %q for session %q: %w", path, name, err)
	}
	var last string
	for number, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		if line == "" {
			continue
		}
		var entry struct {
			Message json.RawMessage `json:"message"`
		}
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			return "", fmt.Errorf("decode transcript entry %d (%d bytes) for session %q: %s", number+1, len(line), name, jsonErrorShape(err))
		}
		var prompt string
		if json.Unmarshal(entry.Message, &prompt) == nil && prompt != "" {
			last = prompt // name records carry no message, an assistant reply's message is an object
		}
	}
	return last, nil
}

// jsonErrorShape describes a json decode error without any of the input it
// was decoding (a SyntaxError's text can quote a character of it).
func jsonErrorShape(err error) string {
	var syntax *json.SyntaxError
	if errors.As(err, &syntax) {
		return fmt.Sprintf("invalid JSON at byte offset %d", syntax.Offset)
	}
	var typed *json.UnmarshalTypeError
	if errors.As(err, &typed) {
		return fmt.Sprintf("a JSON %s where %s was expected at byte offset %d", typed.Value, typed.Type, typed.Offset)
	}
	return fmt.Sprintf("undecodable entry (%T)", err)
}

// deckConfigAllowsYolo writes a config.toml with allow_yolo = true into the
// scenario's DECK_HOME. It must run before the client(s) it is meant to
// affect are started: config.toml is read once at process start
// (internal/config.Load).
func deckConfigAllowsYolo(ctx context.Context) error {
	h, err := scenarioHarness(ctx)
	if err != nil {
		return err
	}
	path := filepath.Join(h.Home, "config.toml")
	if err := os.WriteFile(path, []byte("allow_yolo = true\n"), 0o600); err != nil {
		return fmt.Errorf("write scenario config.toml: %w", err)
	}
	return nil
}

// deckConfigAllowsYoloWithDefault is deckConfigAllowsYolo plus
// yolo_default = true (steer 017 item 2), proving the create modal's
// Permission profile field opens already on "yolo" once BOTH flat keys
// are set, rather than the schema's own default (false) leaving it on
// "safe".
func deckConfigAllowsYoloWithDefault(ctx context.Context) error {
	h, err := scenarioHarness(ctx)
	if err != nil {
		return err
	}
	path := filepath.Join(h.Home, "config.toml")
	if err := os.WriteFile(path, []byte("allow_yolo = true\nyolo_default = true\n"), 0o600); err != nil {
		return fmt.Errorf("write scenario config.toml: %w", err)
	}
	return nil
}

// deckConfigDefaultsYoloWithoutAllowing writes yolo_default = true alone
// (no allow_yolo key at all, so it stays the schema's own default false) --
// steer 020 item 2's stated, visible inconsistency: yolo_default is On but
// inert because allow_yolo is off, and the settings row itself must say so
// (internal/tui/settings.go's settingsFieldValueDisplay), not silently
// override either key in either direction.
func deckConfigDefaultsYoloWithoutAllowing(ctx context.Context) error {
	h, err := scenarioHarness(ctx)
	if err != nil {
		return err
	}
	path := filepath.Join(h.Home, "config.toml")
	if err := os.WriteFile(path, []byte("yolo_default = true\n"), 0o600); err != nil {
		return fmt.Errorf("write scenario config.toml: %w", err)
	}
	return nil
}

// deckConfigRunsGlobalPreLaunch writes a config.toml with a top-level
// pre_launch key (task 004, the ONE global hook config.Schema exposes) into
// the scenario's DECK_HOME, exactly like deckConfigAllowsYolo but for the
// hook a client reads once at process start (internal/config.Load) and
// carries for its own lifetime as service.Service.GlobalPreLaunch
// (cmd/deck/main.go). Must run before the client(s) it is meant to affect
// are started. command is written through %q (Go's escaping matches TOML's
// basic-string escaping closely enough for the shell commands this file
// uses), so callers avoid embedding a literal double quote in command --
// this step's own capture group excludes it anyway, the same constraint
// every other quoted Gherkin step argument in this file lives under.
func deckConfigRunsGlobalPreLaunch(ctx context.Context, command string) error {
	h, err := scenarioHarness(ctx)
	if err != nil {
		return err
	}
	path := filepath.Join(h.Home, "config.toml")
	content := fmt.Sprintf("pre_launch = %q\n", command)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return fmt.Errorf("write scenario config.toml: %w", err)
	}
	return nil
}

// clientScreenDoesNotContain is the negative counterpart to "deck client
// screen contains": it takes the current frame as-is, without polling,
// since every caller in this package first waits for the frame that
// establishes the state being asserted about (e.g. having just cycled the
// Agent field to a specific value) before checking an absence within it.
func clientScreenDoesNotContain(ctx context.Context, name, unwanted string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	client, err := h.Client(name)
	if err != nil {
		return err
	}
	if frame := client.Frame(false); strings.Contains(frame, unwanted) {
		return fmt.Errorf("deck client %q screen unexpectedly contains %q:\n%s", name, unwanted, frame)
	}
	return nil
}

// clientScreenStopsShowing is clientScreenDoesNotContain's waiting form, for
// a frame that only loses the text once an asynchronous reload lands: the
// settings group delete's "m" branch drops the group row synchronously and
// returns Model.loadSessions, whose result (sessions and groups together) is
// what removes the group's sidebar header. A client that has already drawn
// "deck - sessions" can therefore still be one reload short of the final
// frame, so the one-shot check races that reload under load. This waits on the
// rendered frame itself, bounded by the ordinary frame-wait deadline, and still
// fails when the text never goes away.
func clientScreenStopsShowing(ctx context.Context, name, unwanted string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	client, err := h.Client(name)
	if err != nil {
		return err
	}
	return client.WaitForFrameGone(ctx, false, unwanted)
}

// clientRowDoesNotContain scopes a negative status assertion to one rendered
// session row. This keeps anti-fabrication coverage meaningful when another
// row (for example, a live shell) truthfully has the unwanted status.
func clientRowDoesNotContain(ctx context.Context, clientName, sessionName, unwanted string) error {
	runs, err := clientRowBadgeRuns(ctx, clientName, sessionName)
	if err != nil {
		return err
	}
	for _, run := range runs {
		if slices.Contains(run, unwanted) {
			return fmt.Errorf("deck client %q row %q unexpectedly contains %q: %s", clientName, sessionName, unwanted, strings.Join(run, " "))
		}
	}
	return nil
}

// sessionMarkedDegraded writes the exact permission_profile_reason string
// internal/service.CreateAgent would have stored had this session's agent
// been asked to honour requested at create time (internal/agent.Caps's
// ResolveProfile phrasing), directly into the store's own column. This
// package never imports internal/agent (see registerBlackBoxAssertionSteps'
// black-box discipline), so the wording is reproduced here deliberately, as
// a fixture standing in for an adapter capability drift after create time —
// the only way a stored profile can go stale, since the create modal only
// ever offers profiles the currently selected adapter declares (task 017),
// and therefore never lets a caller request an unsupported one to begin
// with.
func sessionMarkedDegraded(ctx context.Context, name, requested, agentKind string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := openObservedDatabase(h)
	if err != nil {
		return err
	}
	defer db.Close()
	reason := fmt.Sprintf("%s does not support permission profile %q; falling back to safe", agentKind, requested)
	result, err := db.ExecContext(ctx, `UPDATE sessions SET permission_profile_reason = ? WHERE name = ?`, reason, name)
	if err != nil {
		return fmt.Errorf("mark session %q degraded: %w", name, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("mark session %q degraded: %w", name, err)
	}
	if affected != 1 {
		return fmt.Errorf("mark session %q degraded: %d rows affected, want 1", name, affected)
	}
	return nil
}

// sessionHasPermissionProfile asserts the store's own persisted
// permission_profile column for the named session equals want, e.g. proving
// yolo survived being persisted at create time (SPEC \u00a75: "Persisted, so a
// yolo session comes back yolo on resume").
func sessionHasPermissionProfile(ctx context.Context, name, want string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := openObservedDatabase(h)
	if err != nil {
		return err
	}
	defer db.Close()
	var got string
	if err := db.QueryRowContext(ctx, `SELECT permission_profile FROM sessions WHERE name = ?`, name).Scan(&got); err != nil {
		return fmt.Errorf("observe session %q permission profile: %w", name, err)
	}
	if got != want {
		return fmt.Errorf("session %q permission profile = %q, want %q", name, got, want)
	}
	return nil
}

// stateDatabaseDoesNotContainSession asserts the yolo double-gate's refusal
// (task 017/036) never left a row behind: an enter without the "y" confirm
// closes nothing and creates nothing.
func stateDatabaseDoesNotContainSession(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := openObservedDatabase(h)
	if err != nil {
		return err
	}
	defer db.Close()
	var count int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sessions WHERE name = ?`, name).Scan(&count); err != nil {
		return fmt.Errorf("observe session %q count: %w", name, err)
	}
	if count != 0 {
		return fmt.Errorf("state database unexpectedly contains session %q", name)
	}
	return nil
}

// sessionStatusReasonContains asserts the store's own persisted
// status_reason column for the named session contains want, e.g. proving a
// failed resume's row names its specific cause (unknown conversation id,
// missing cwd, agent binary not on PATH — task 026) rather than a generic
// message. It polls briefly since the row is updated asynchronously from
// the resuming client's own request/response cycle.
func sessionStatusReasonContains(ctx context.Context, name, want string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := openObservedDatabase(h)
	if err != nil {
		return err
	}
	defer db.Close()
	deadline := time.Now().Add(defaultWaitDeadline)
	var got string
	for {
		if err := db.QueryRowContext(ctx, `SELECT COALESCE(status_reason, '') FROM sessions WHERE name = ?`, name).Scan(&got); err != nil {
			return fmt.Errorf("observe session %q status reason: %w", name, err)
		}
		if strings.Contains(got, want) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("session %q status reason = %q, want it to contain %q", name, got, want)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// sessionHasEventOfKindWithReasonContaining asserts the events table (not
// just the sessions row's own status_reason column) has at least one row
// for the named session whose kind matches exactly and whose reason
// contains want, e.g. proving a failing pre_launch's evidence lands in the
// durable event log an operator can page through, not only the sessions
// row's current snapshot (task 018). It polls briefly since reconciliation
// observes and records the dead pane asynchronously.
func sessionHasEventOfKindWithReasonContaining(ctx context.Context, name, kind, want string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := openObservedDatabase(h)
	if err != nil {
		return err
	}
	defer db.Close()
	deadline := time.Now().Add(defaultWaitDeadline)
	for {
		rows, err := db.QueryContext(ctx, `SELECT COALESCE(reason, '') FROM events WHERE session_id = (SELECT id FROM sessions WHERE name = ?) AND kind = ?`, name, kind)
		if err != nil {
			return fmt.Errorf("query events for session %q kind %q: %w", name, kind, err)
		}
		var reasons []string
		for rows.Next() {
			var reason string
			if err := rows.Scan(&reason); err != nil {
				_ = rows.Close()
				return fmt.Errorf("scan event reason for session %q kind %q: %w", name, kind, err)
			}
			if strings.Contains(reason, want) {
				_ = rows.Close()
				return nil
			}
			reasons = append(reasons, reason)
		}
		_ = rows.Close()
		if time.Now().After(deadline) {
			return fmt.Errorf("session %q has no event of kind %q with reason containing %q; observed reasons: %#v", name, kind, want, reasons)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// workingDirectoryRemoved deletes the entire directory every session
// created so far in this scenario shares as its cwd (positionCreateModalOnProfileField
// creates it lazily on first use and stores it on the harness), proving the
// resume-failure cause "missing or non-directory cwd" (SPEC §9.3 / task
// 012) black-box: a session that was perfectly launchable at create time can
// still fail resume later if its cwd has since vanished.
func workingDirectoryRemoved(ctx context.Context) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	if h.workingDir == "" {
		return errors.New("no working directory has been created yet for this scenario")
	}
	if err := os.RemoveAll(h.workingDir); err != nil {
		return fmt.Errorf("remove scenario working directory %q: %w", h.workingDir, err)
	}
	return nil
}

// sessionCapturedPathStrippedOfAgent overwrites the named session's own
// persisted captured_path (SPEC §6.3's PATH-resolution layer recorded at
// create time) with a freshly created, genuinely empty directory that
// cannot contain the fake claude binary fakeClaudeOnPATHForFutureClients put
// on the real PATH, proving the resume-failure cause "agent binary not on
// PATH" (task 012) black-box: the session was launchable when created, and
// only its own recorded PATH layer has since gone stale (its session-level
// env and any config [env] carry no PATH override in these scenarios, so
// this is the layer that decides resume's PATH).
func sessionCapturedPathStrippedOfAgent(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	empty := filepath.Join(h.Home, "empty-path-"+name)
	if err := os.MkdirAll(empty, 0o700); err != nil {
		return fmt.Errorf("create empty PATH directory: %w", err)
	}
	db, err := openObservedDatabase(h)
	if err != nil {
		return err
	}
	defer db.Close()
	result, err := db.ExecContext(ctx, `UPDATE sessions SET captured_path = ? WHERE name = ?`, empty, name)
	if err != nil {
		return fmt.Errorf("strip captured_path for session %q: %w", name, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("strip captured_path for session %q: %w", name, err)
	}
	if affected != 1 {
		return fmt.Errorf("strip captured_path for session %q: %d rows affected, want 1", name, affected)
	}
	return nil
}

// sessionConversationIDCleared blanks the named session's own persisted
// conversation_id, proving the resume-failure cause "unknown/rejected
// conversation id" (task 012) black-box: a session that was assigned one
// perfectly well at create time can still have nothing valid to resume if
// its own recorded id has since gone missing (e.g. rejected upstream).
// internal/service.Resume treats an empty conversation id exactly the same
// as one the adapter never accepted, since deck itself never validates the
// id's acceptance with the agent ahead of the resume attempt.
func sessionConversationIDCleared(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := openObservedDatabase(h)
	if err != nil {
		return err
	}
	defer db.Close()
	result, err := db.ExecContext(ctx, `UPDATE sessions SET conversation_id = '' WHERE name = ?`, name)
	if err != nil {
		return fmt.Errorf("clear conversation id for session %q: %w", name, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("clear conversation id for session %q: %w", name, err)
	}
	if affected != 1 {
		return fmt.Errorf("clear conversation id for session %q: %d rows affected, want 1", name, affected)
	}
	return nil
}

// clientsRacePressingResumeOnNamedSession positions all three named clients
// on the same stopped row and then fires `r` on all three concurrently, from
// separate goroutines, so their real process-level keystrokes land within a
// tight (well under 100ms) window rather than godog's normal one-step-at-a-
// time sequencing (task 027, SPEC §9.3's launch-lease race). Positioning
// happens first, one client at a time, since only the final `r` needs to
// race; a shared row selection is required for the race to mean anything.
func clientsRacePressingResumeOnNamedSession(ctx context.Context, first, second, third, sessionName string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	names := []string{first, second, third}
	clients := make([]*ScreenDriver, len(names))
	for i, name := range names {
		client, err := h.Client(name)
		if err != nil {
			return err
		}
		if err := selectRowByName(ctx, client, sessionName); err != nil {
			return fmt.Errorf("deck client %q: %w", name, err)
		}
		clients[i] = client
	}
	var wg sync.WaitGroup
	errs := make([]error, len(clients))
	for i, client := range clients {
		wg.Add(1)
		go func(i int, client *ScreenDriver) {
			defer wg.Done()
			errs[i] = client.Send("r")
		}(i, client)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			return fmt.Errorf("deck client %q send r: %w", names[i], err)
		}
	}
	return nil
}

// atLeastOneOfClientsShowsStartingElsewhere polls the three named clients'
// screens for the losing side of the launch-lease race (internal/tui's
// resumeNote == "starting elsewhere", SPEC §9.3), asserting at least one of
// them ends up showing it — the other two are the winner (whose own row
// reloads to "starting · awaiting signal") and any client whose own `r`
// simply never won a lease slot before the winner's launch already
// completed the acquisition. This is deliberately >= 1, not == 1: in a real
// 3-way race both losers can each independently observe and report
// "starting elsewhere" before the winner's reconcile lands, so asserting
// exactly one would flake.
func atLeastOneOfClientsShowsStartingElsewhere(ctx context.Context, first, second, third string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	names := []string{first, second, third}
	deadline := time.Now().Add(5 * time.Second)
	for {
		count := 0
		var frames []string
		for _, name := range names {
			client, err := h.Client(name)
			if err != nil {
				return err
			}
			frame := client.Frame(false)
			frames = append(frames, frame)
			if strings.Contains(frame, "starting elsewhere") {
				count++
			}
		}
		if count >= 1 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("no losing client among %v showed 'starting elsewhere':\n%s", names, strings.Join(frames, "\n---\n"))
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// currentBootID replicates internal/store.bootID's read of the kernel boot
// id (empty when unreadable) so this deliberately black-box package can
// construct a launch-lease owner string ("pid@boot_id", SPEC §9.3) that the
// released binary's own liveness check (internal/store.leaseOwnerAlive)
// recognizes as belonging to the current boot, without importing
// internal/store itself.
func currentBootID() string {
	data, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// setRawLaunchLease writes launch_lease_owner/launch_lease_until directly,
// bypassing internal/store.AcquireLaunchLease entirely, so a scenario can
// plant a lease in a state the released binary's own CAS acquisition path
// can never itself produce from the outside (task 028, mirroring the
// sessionConversationIDCleared/sessionMarkedDegraded fixture-only pattern).
func setRawLaunchLease(ctx context.Context, name, owner string, untilMillis int64) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := openObservedDatabase(h)
	if err != nil {
		return err
	}
	defer db.Close()
	result, err := db.ExecContext(ctx,
		`UPDATE sessions SET launch_lease_owner = ?, launch_lease_until = ? WHERE name = ?`,
		owner, untilMillis, name)
	if err != nil {
		return fmt.Errorf("set launch lease for session %q: %w", name, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("set launch lease for session %q: %w", name, err)
	}
	if affected != 1 {
		return fmt.Errorf("set launch lease for session %q: %d rows affected, want 1", name, affected)
	}
	return nil
}

// sessionHasLiveLaunchLease plants a lease owned by this very test process
// (guaranteed alive, and on the current boot by construction) with a
// far-future TTL: SPEC §9.3's "live owner within TTL" case, which
// AcquireLaunchLease must refuse to break.
func sessionHasLiveLaunchLease(ctx context.Context, name string) error {
	owner := fmt.Sprintf("%d@%s", os.Getpid(), currentBootID())
	return setRawLaunchLease(ctx, name, owner, time.Now().Add(time.Hour).UnixMilli())
}

// sessionChangesToNonLeasableError simulates a terminal pane verdict landing
// after the selected client rendered its stopped row but before that client
// dispatches r. The non-nil pane exit status makes this a durable terminal
// error that reconciliation must preserve, giving the released binary a
// stable black-box race to report rather than allowing the missing-pane pass
// to turn the fixture back into a stopped row.
func sessionChangesToNonLeasableError(ctx context.Context, name, reason string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := openObservedDatabase(h)
	if err != nil {
		return err
	}
	defer db.Close()
	result, err := db.ExecContext(ctx, `
		UPDATE sessions
		SET status = 'error', status_reason = ?, status_source = 'tmux',
			status_at = ?, killed_by_user = 0, pane_exit_status = 17,
			crash_tail = 'injected terminal pane verdict'
		WHERE name = ? AND status = 'stopped'`, reason, time.Now().UnixMilli(), name)
	if err != nil {
		return fmt.Errorf("change session %q to non-leasable error: %w", name, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check non-leasable change for session %q: %w", name, err)
	}
	if affected != 1 {
		return fmt.Errorf("change session %q to non-leasable error: %d stopped rows affected, want 1", name, affected)
	}
	return nil
}

// sessionHasDeadLaunchLease plants a lease naming a pid that (barring an
// implausible collision) does not exist, still on the current boot and
// still well within its TTL, so only the dead-pid liveness check — not the
// TTL — is what makes it breakable (SPEC §9.3's "dead-owner-pid" case).
func sessionHasDeadLaunchLease(ctx context.Context, name string) error {
	owner := fmt.Sprintf("999999999@%s", currentBootID())
	return setRawLaunchLease(ctx, name, owner, time.Now().Add(time.Hour).UnixMilli())
}

// sessionHasExpiredLaunchLease plants a lease owned by this live, in-boot
// test process but whose TTL already elapsed, so only the TTL check — not
// liveness — is what makes it breakable (SPEC §9.3's "expired-TTL" case).
func sessionHasExpiredLaunchLease(ctx context.Context, name string) error {
	owner := fmt.Sprintf("%d@%s", os.Getpid(), currentBootID())
	return setRawLaunchLease(ctx, name, owner, time.Now().Add(-time.Minute).UnixMilli())
}

// sessionLaunchLeaseIsCleared removes a planted lease so a following `r`
// exercises a plain fresh acquisition, proving the row was never left
// wedged by whichever case the scenario just proved breakable/unbreakable.
func sessionLaunchLeaseIsCleared(ctx context.Context, name string) error {
	return setRawLaunchLease(ctx, name, "", 0)
}
