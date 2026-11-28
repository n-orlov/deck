package features

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"
)

func registerCtlReadSteps(sc *godog.ScenarioContext) {
	sc.Step(`^the fake claude transcript of session "([^"]+)" holds only the prompt "([^"]+)"$`, ctlTranscriptHoldsOnlyPrompt)
	sc.Step(`^the fake "claude" agent has replied to "((?:[^"\\]|\\.)+)" in session "([^"]+)"$`, ctlFakeClaudeReplied)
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
	project := strings.ReplaceAll(cwd, string(os.PathSeparator), "-")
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
