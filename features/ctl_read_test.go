package features

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/n-orlov/deck/internal/agent"
)

func registerCtlReadSteps(sc *godog.ScenarioContext) {
	sc.Step(`^deck stdout has at most (\d+) lines$`, ctlStdoutAtMostLines)
	sc.Step(`^deck stdout line (\d+) is "([^"]*)"$`, ctlStdoutLineIs)
	sc.Step(`^deck stdout does not contain the line "([^"]+)"$`, ctlStdoutLacksLine)
	sc.Step(`^the fake claude transcript of session "([^"]+)" holds only the prompt "([^"]+)"$`, ctlTranscriptHoldsOnlyPrompt)
	sc.Step(`^the fake "claude" agent has replied to "((?:[^"\\]|\\.)+)" in session "([^"]+)"$`, ctlFakeClaudeReplied)
	sc.Step(`^the fake "codex" agent has replied to "((?:[^"\\]|\\.)+)" in session "([^"]+)"$`, ctlFakeCodexReplied)
	sc.Step(`^the fake "copilot" agent has replied to "((?:[^"\\]|\\.)+)" in session "([^"]+)"$`, ctlFakeCopilotReplied)
	sc.Step(`^the fake "pi" agent has replied to "((?:[^"\\]|\\.)+)" in session "([^"]+)"$`, ctlFakePiReplied)
	sc.Step(`^the fake pi transcript of session "([^"]+)" is cut back to its prompt$`, ctlPiTranscriptCutBack)
	sc.Step(`^the fake codex rollout of session "([^"]+)" is cut back to its prompt$`, ctlCodexRolloutCutBack)
}

// ctlFakeClaudeReplied waits for the fake claude agent's transcript of session
// name to hold an assistant entry answering prompt: the fake writes its prompt
// and reply as it starts, which can be just after `-ctl new` has returned.
func ctlFakeClaudeReplied(ctx context.Context, prompt, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	path, err := ctlClaudeTranscriptPath(h, name)
	if err != nil {
		return err
	}
	want := `"text":"fake-claude reply to: ` + ctlMessageText(prompt)
	deadline := time.Now().Add(ctlNewObserveDeadline)
	for {
		data, err := os.ReadFile(path)
		if err == nil && strings.Contains(string(data), `"type":"assistant"`) && strings.Contains(string(data), want) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the fake claude transcript %s never held a reply to %q (read error %w)", path, prompt, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// ctlClaudeTranscriptPath is where the fake claude agent keeps the transcript of
// a session `-ctl new` created: under the fixture HOME, in the project directory
// of the session's working directory.
func ctlClaudeTranscriptPath(h *ScenarioHarness, name string) (string, error) {
	conversation, err := sessionConversationID(h, name)
	if err != nil {
		return "", err
	}
	cwd, err := ctlNewCWD(h)
	if err != nil {
		return "", err
	}
	project := agent.ClaudeProjectDir(cwd)
	return filepath.Join(h.agentHOMEDir, ".claude", "projects", project, conversation+".jsonl"), nil
}

// ctlTranscriptHoldsOnlyPrompt writes the transcript of a conversation that has
// received a prompt and answered nothing yet: one user entry.
func ctlTranscriptHoldsOnlyPrompt(ctx context.Context, name, prompt string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	path, err := ctlClaudeTranscriptPath(h, name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	line := `{"type":"user","message":{"role":"user","content":` + strconv.Quote(prompt) + `}}` + "\n"
	return os.WriteFile(path, []byte(line), 0o600)
}

// ctlCodexRolloutFile is the one rollout the fake codex agent wrote under the
// fixture HOME: a scenario runs one codex session at a time.
func ctlCodexRolloutFile(h *ScenarioHarness) (string, error) {
	pattern := filepath.Join(h.agentHOMEDir, ".codex", "sessions", "*", "*", "*", "rollout-*.jsonl")
	files, err := filepath.Glob(pattern)
	if err != nil || len(files) != 1 {
		return "", fmt.Errorf("want one codex rollout at %s, found %v (err %w)", pattern, files, err)
	}
	return files[0], nil
}

// ctlFakeCodexReplied waits for the fake codex agent's rollout to hold both
// lines of its reply to prompt: it writes them as it starts, which can be just
// after `-ctl new` has returned.
func ctlFakeCodexReplied(ctx context.Context, prompt, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	want := `"text":"fake-codex reply to: ` + ctlMessageText(prompt)
	deadline := time.Now().Add(ctlNewObserveDeadline)
	for {
		path, pathErr := ctlCodexRolloutFile(h)
		var data []byte
		if pathErr == nil {
			data, err = os.ReadFile(path)
		}
		if err == nil && pathErr == nil && strings.Contains(string(data), want) && strings.Contains(string(data), `"type":"agent_message"`) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the fake codex rollout of session %q never held a reply to %q (%w)", name, prompt, errors.Join(pathErr, err))
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// ctlCodexRolloutCutBack leaves the rollout holding what a conversation that has
// received a prompt and answered nothing yet holds: its session_meta line and
// the prompt, no assistant line.
func ctlCodexRolloutCutBack(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	path, err := ctlCodexRolloutFile(h)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var kept []string
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		if !strings.Contains(line, `"role":"assistant"`) && !strings.Contains(line, `"type":"agent_message"`) {
			kept = append(kept, line)
		}
	}
	if len(kept) != 2 {
		return fmt.Errorf("session %q: the rollout holds %d lines without a reply, want its session_meta and its prompt", name, len(kept))
	}
	return os.WriteFile(path, []byte(strings.Join(kept, "\n")+"\n"), 0o600) //nolint:gosec // G703: the path is the rollout the fake agent wrote under the fixture HOME
}

// ctlFakeCopilotReplied waits for the fake copilot agent's events.jsonl of
// session name to hold an assistant.message event carrying its reply to prompt:
// the fake writes it as it plays the first turn, which can be just after
// `-ctl new` has returned.
func ctlFakeCopilotReplied(ctx context.Context, prompt, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	conversation, err := sessionConversationID(h, name)
	if err != nil {
		return err
	}
	path := filepath.Join(h.agentHOMEDir, ".copilot", "session-state", conversation, "events.jsonl")
	want := strconv.Quote("fake-copilot reply to: " + ctlMessageText(prompt))
	want = `"content":` + want
	deadline := time.Now().Add(ctlNewObserveDeadline)
	for {
		data, err := os.ReadFile(path)
		if err == nil && strings.Contains(string(data), `"type":"assistant.message"`) && strings.Contains(string(data), want) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the fake copilot events.jsonl %s never held a reply to %q (read error %w)", path, prompt, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// ctlPiTranscriptFile is the session jsonl the fake pi agent wrote for session
// name under the fixture HOME.
func ctlPiTranscriptFile(h *ScenarioHarness, name string) (string, error) {
	conversation, err := sessionConversationID(h, name)
	if err != nil {
		return "", err
	}
	pattern := filepath.Join(h.agentHOMEDir, ".pi", "agent", "sessions", "*", "*_"+conversation+".jsonl")
	files, err := filepath.Glob(pattern)
	if err != nil || len(files) != 1 {
		return "", fmt.Errorf("want one pi transcript at %s, found %v (err %w)", pattern, files, err)
	}
	return files[0], nil
}

// ctlFakePiReplied waits for the fake pi agent's session jsonl of session name
// to hold an assistant message carrying its reply to prompt: the fake writes it
// as it starts, which can be just after `-ctl new` has returned.
func ctlFakePiReplied(ctx context.Context, prompt, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	want := `"text":` + strconv.Quote("fake-pi reply to: "+ctlMessageText(prompt))
	deadline := time.Now().Add(ctlNewObserveDeadline)
	for {
		path, pathErr := ctlPiTranscriptFile(h, name)
		var data []byte
		if pathErr == nil {
			data, err = os.ReadFile(path)
		}
		if err == nil && pathErr == nil && strings.Contains(string(data), `"role":"assistant"`) && strings.Contains(string(data), want) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the fake pi transcript of session %q never held a reply to %q (%w)", name, prompt, errors.Join(pathErr, err))
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// ctlPiTranscriptCutBack leaves the session jsonl holding what a conversation
// that has received a prompt and answered nothing yet holds: its session header,
// its name entry and the prompt, no assistant message.
func ctlPiTranscriptCutBack(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	path, err := ctlPiTranscriptFile(h, name)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var kept []string
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		if !strings.Contains(line, `"role":"assistant"`) {
			kept = append(kept, line)
		}
	}
	if len(kept) != 3 {
		return fmt.Errorf("session %q: the transcript holds %d lines without a reply, want its header, its name and its prompt", name, len(kept))
	}
	return os.WriteFile(path, []byte(strings.Join(kept, "\n")+"\n"), 0o600) //nolint:gosec // G703: the path is the session jsonl the fake agent wrote under the fixture HOME
}

// ctlStdoutLines is the last run's stdout split into its lines, the final
// newline not starting another.
func ctlStdoutLines(ctx context.Context) ([]string, *ctlRun, error) {
	_, run, err := ctlLastRun(ctx)
	if err != nil {
		return nil, run, err
	}
	return strings.Split(strings.TrimSuffix(run.stdout, "\n"), "\n"), run, nil
}

// ctlStdoutAtMostLines checks that stdout has no more than n lines.
func ctlStdoutAtMostLines(ctx context.Context, n int) error {
	lines, run, err := ctlStdoutLines(ctx)
	if err != nil {
		return err
	}
	if len(lines) > n {
		return fmt.Errorf("deck %v stdout has %d lines, want at most %d:\n%s", run.args, len(lines), n, run.stdout)
	}
	return nil
}

// ctlStdoutLineIs checks one stdout line, counted from 1.
func ctlStdoutLineIs(ctx context.Context, n int, want string) error {
	lines, run, err := ctlStdoutLines(ctx)
	if err != nil {
		return err
	}
	if n < 1 || n > len(lines) || lines[n-1] != want {
		return fmt.Errorf("deck %v stdout line %d is not %q (%d lines):\n%s", run.args, n, want, len(lines), run.stdout)
	}
	return nil
}

// ctlStdoutLacksLine checks that no stdout line is exactly line.
func ctlStdoutLacksLine(ctx context.Context, line string) error {
	lines, run, err := ctlStdoutLines(ctx)
	if err != nil {
		return err
	}
	for _, got := range lines {
		if got == line {
			return fmt.Errorf("deck %v stdout holds the line %q:\n%s", run.args, line, run.stdout)
		}
	}
	return nil
}
