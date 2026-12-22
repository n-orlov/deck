package features

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/cucumber/godog"

	"github.com/n-orlov/deck/internal/testexec"
)

// registerQwenSessionSteps binds the steps of the qwen lifecycle scenarios.
func registerQwenSessionSteps(sc *godog.ScenarioContext) {
	sc.Step(`^a long-running fake "qwen" binary is on PATH for future deck clients$`, longRunningFakeQwenOnPATHForFutureClients)
	sc.Step(`^a long-running fake "qwen" binary rendering its screen is on PATH for future deck clients$`, longRunningFakeQwenScreenOnPATHForFutureClients)
	sc.Step(`^the private tmux pane for session "([^"]+)" shows "([^"]+)"$`, privateTMuxPaneForSessionShows)
	sc.Step(`^the first prompt "([^"]+)" is typed into the qwen pane of session "([^"]+)"$`, typePromptIntoQwenPane)
	sc.Step(`^the fake qwen transcript of session "([^"]+)" holds the prompt "([^"]+)"$`, fakeQwenTranscriptHoldsPrompt)
	sc.Step(`^the fake qwen of session "([^"]+)" is told (\{.*\})$`, func(ctx context.Context, name, command string) error {
		return typePromptIntoQwenPane(ctx, command, name)
	})
	sc.Step(`^session "([^"]+)" has moved on to another conversation id$`, sessionHasLeftRememberedConversationID)
	sc.Step(`^no stored event and no deck log holds the prompt "([^"]+)"$`, noEventOrDeckLogHolds)
}

// sessionHasLeftRememberedConversationID waits for the row to hold a
// conversation id other than the one remembered for it.
func sessionHasLeftRememberedConversationID(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	old, err := rememberedConversationID(h, name)
	if err != nil {
		return err
	}
	return pollUntil(ctlNewObserveDeadline, func() error {
		id, err := sessionConversationID(h, name)
		if err != nil {
			return err
		}
		if id == "" || id == old {
			return fmt.Errorf("session %q still holds conversation id %q", name, id)
		}
		return nil
	})
}

// noEventOrDeckLogHolds fails when text is in a stored event's reason or
// payload, or in a file of deck's log directory. The payload is searched
// without last_assistant_message: that is the agent's reply, which the fake
// words after the prompt it answers.
func noEventOrDeckLogHolds(ctx context.Context, text string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := openObservedDatabase(h)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	var events int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE instr(COALESCE(reason, ''), ?) > 0 OR instr(CASE WHEN json_valid(payload) THEN json_remove(payload, '$.last_assistant_message') ELSE COALESCE(payload, '') END, ?) > 0`, text, text).Scan(&events); err != nil {
		return fmt.Errorf("search the stored events: %w", err)
	}
	if events != 0 {
		return fmt.Errorf("%d stored events hold the message", events)
	}
	logs, err := filepath.Glob(filepath.Join(h.Home, "log", "*"))
	if err != nil {
		return fmt.Errorf("list the deck logs: %w", err)
	}
	if len(logs) == 0 {
		return fmt.Errorf("no deck log to search under %s", h.Home)
	}
	for _, path := range logs {
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(content), text) {
			return fmt.Errorf("%s holds the message", path)
		}
	}
	return nil
}

// longRunningFakeQwenOnPATHForFutureClients builds cmd/fake-qwen into the
// scenario's shared fake agent PATH directory as a binary named exactly
// "qwen", in its commands mode so the pane stays up like a real Qwen waiting
// for input. Its transcripts go under the fixture HOME's .qwen, never the
// operator's.
func longRunningFakeQwenOnPATHForFutureClients(ctx context.Context) error {
	return fakeQwenOnPATH(ctx, "FAKE_QWEN_COMMANDS=1")
}

// longRunningFakeQwenScreenOnPATHForFutureClients is the same fixture drawing
// Qwen's TUI (composer, working line, dialogs), for scenarios that read the pane.
func longRunningFakeQwenScreenOnPATHForFutureClients(ctx context.Context) error {
	return fakeQwenOnPATH(ctx, "FAKE_QWEN_COMMANDS=1 FAKE_QWEN_SCREEN=1")
}

// fakeQwenOnPATH installs the wrapper that runs cmd/fake-qwen with environment.
func fakeQwenOnPATH(ctx context.Context, environment string) error {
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
			return fmt.Errorf("create fake qwen fixture directory: %w", err)
		}
	}
	realBinary := filepath.Join(dir, "fake-qwen-real")
	if output, err := memoGoBuild(ctx, root, realBinary, "./cmd/fake-qwen"); err != nil {
		return fmt.Errorf("build fake qwen fixture: %w\n%s", err, output)
	}
	script := "#!/bin/sh\n" + environment + " exec \"" + realBinary + "\" \"$@\"\n"
	if err := testexec.WriteFile(filepath.Join(dir, "qwen"), []byte(script), 0o700); err != nil {
		return fmt.Errorf("write qwen fixture wrapper: %w", err)
	}
	h.agentPATHDir, h.agentHOMEDir = dir, homeDir
	return nil
}

// qwenPaneTarget is the harness and tmux target of a session's pane.
func qwenPaneTarget(ctx context.Context, name string) (*ScenarioHarness, string, error) {
	h, err := assertionHarness(ctx)
	if err != nil {
		return nil, "", err
	}
	slug, err := sessionSlugByName(h, name)
	if err != nil {
		return nil, "", err
	}
	return h, "deck_" + slug, nil
}

func privateTMuxPaneForSessionShows(ctx context.Context, name, want string) error {
	h, target, err := qwenPaneTarget(ctx, name)
	if err != nil {
		return err
	}
	return waitForPaneText(ctx, h, target, want)
}

func typePromptIntoQwenPane(ctx context.Context, prompt, name string) error {
	h, target, err := qwenPaneTarget(ctx, name)
	if err != nil {
		return err
	}
	for _, keys := range [][]string{{"-l", prompt}, {"Enter"}} {
		if _, err := tmuxOutput(ctx, h, append([]string{"send-keys", "-t", target}, keys...)...); err != nil {
			return fmt.Errorf("type the prompt into %q: %w", target, err)
		}
	}
	return nil
}

// fakeQwenTranscriptHoldsPrompt waits for the conversation to be saved: the
// transcript at <HOME>/.qwen/projects/<slug>/chats/<id>.jsonl holding prompt.
func fakeQwenTranscriptHoldsPrompt(ctx context.Context, name, prompt string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	cwd, conversation, err := qwenSessionLocation(ctx, h, name)
	if err != nil {
		return err
	}
	slug := regexp.MustCompile(`[^a-zA-Z0-9]`).ReplaceAllString(cwd, "-")
	path := filepath.Join(h.agentHOMEDir, ".qwen", "projects", slug, "chats", conversation+".jsonl")
	return pollUntil(ctlNewObserveDeadline, func() error {
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !strings.Contains(string(content), `"text":"`+prompt+`"`) {
			return fmt.Errorf("transcript %s does not hold the prompt %q:\n%s", path, prompt, content)
		}
		return nil
	})
}

// qwenSessionLocation is the cwd and conversation id of a session row.
func qwenSessionLocation(ctx context.Context, h *ScenarioHarness, name string) (cwd, conversation string, err error) {
	db, err := openObservedDatabase(h)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = db.Close() }()
	where, args := h.sessionRowFilter(name)
	var id sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT cwd, conversation_id FROM sessions WHERE `+where, args...).Scan(&cwd, &id); err != nil {
		return "", "", fmt.Errorf("read the cwd and conversation id of %q: %w", name, err)
	}
	return cwd, id.String, nil
}
