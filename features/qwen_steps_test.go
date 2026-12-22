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
)

// registerQwenSessionSteps binds the steps of the qwen lifecycle scenarios.
func registerQwenSessionSteps(sc *godog.ScenarioContext) {
	sc.Step(`^a long-running fake "qwen" binary is on PATH for future deck clients$`, longRunningFakeQwenOnPATHForFutureClients)
	sc.Step(`^the private tmux pane for session "([^"]+)" shows "([^"]+)"$`, privateTMuxPaneForSessionShows)
	sc.Step(`^the first prompt "([^"]+)" is typed into the qwen pane of session "([^"]+)"$`, typePromptIntoQwenPane)
	sc.Step(`^the fake qwen transcript of session "([^"]+)" holds the prompt "([^"]+)"$`, fakeQwenTranscriptHoldsPrompt)
}

// longRunningFakeQwenOnPATHForFutureClients builds cmd/fake-qwen into the
// scenario's shared fake agent PATH directory as a binary named exactly
// "qwen", in its commands mode so the pane stays up like a real Qwen waiting
// for input. Its transcripts go under the fixture HOME's .qwen, never the
// operator's.
func longRunningFakeQwenOnPATHForFutureClients(ctx context.Context) error {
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
	script := "#!/bin/sh\nFAKE_QWEN_COMMANDS=1 exec \"" + realBinary + "\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "qwen"), []byte(script), 0o700); err != nil {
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
