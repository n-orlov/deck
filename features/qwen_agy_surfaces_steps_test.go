package features

// Steps for offering qwen and agy where the other agents are offered (R499).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/cucumber/godog"

	"github.com/n-orlov/deck/internal/agent"
)

func registerQwenAgySurfaceSteps(sc *godog.ScenarioContext) {
	sc.Step(`^the fake "qwen" agent drawing its screen is on PATH for deck runs$`, func(ctx context.Context) error {
		if err := longRunningFakeQwenScreenOnPATHForFutureClients(ctx); err != nil {
			return err
		}
		return ctlUseFakeAgentPATH(ctx)
	})
	sc.Step(`^the fake "agy" agent drawing its screen is on PATH for deck runs$`, func(ctx context.Context) error {
		if err := fakeAgyOnPATH(ctx, "FAKE_AGY_SCREEN=1"); err != nil {
			return err
		}
		return ctlUseFakeAgentPATH(ctx)
	})
	sc.Step(`^the fake "(qwen|agy)" binary is removed from PATH$`, fakeAgentRemovedFromPATH)
	sc.Step(`^the fake "(qwen|agy)" transcript of session "([^"]+)" is captured as "([^"]+)"$`, fakeTranscriptIsCapturedAs)
	sc.Step(`^the transcript captured as "([^"]+)" is the only file gone from the agent's home$`, onlyCapturedTranscriptIsGone)
}

func fakeAgentRemovedFromPATH(ctx context.Context, kind string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	if h.agentPATHDir == "" {
		return errors.New("no fake agent PATH directory has been installed for this scenario")
	}
	if err := os.Remove(filepath.Join(h.agentPATHDir, kind)); err != nil {
		return fmt.Errorf("remove fake %s binary from PATH: %w", kind, err)
	}
	return nil
}

// fakeTranscriptPattern is the glob of a fake qwen's or agy's transcript of
// one conversation under the fixture HOME.
func fakeTranscriptPattern(h *ScenarioHarness, kind, conversation string) string {
	if kind == "qwen" {
		return filepath.Join(h.agentHOMEDir, ".qwen", "projects", "*", "chats", conversation+".jsonl")
	}
	return filepath.Join(h.agentHOMEDir, ".gemini", "antigravity-cli", "brain", conversation, ".system_generated", "logs", "transcript_full.jsonl")
}

// qwenTranscriptPrompt is the text of a qwen transcript's user line.
func qwenTranscriptPrompt(line []byte) (string, bool) {
	var entry struct {
		Type    string `json:"type"`
		Message struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &entry) != nil || entry.Type != "user" || len(entry.Message.Parts) == 0 {
		return "", false
	}
	return entry.Message.Parts[0].Text, true
}

// agyTranscriptPrompt is what the user typed in an agy transcript's
// USER_INPUT step.
func agyTranscriptPrompt(line []byte) (string, bool) {
	var entry struct {
		Type    string `json:"type"`
		Content string `json:"content"`
	}
	if json.Unmarshal(line, &entry) != nil || entry.Type != "USER_INPUT" {
		return "", false
	}
	return agent.Agy{}.UserText(entry.Content), true
}

// fakeTranscriptIsCapturedAs remembers the session's transcript, and every
// file under the agent's own home, a neighbour seeded beside the transcript
// included.
func fakeTranscriptIsCapturedAs(ctx context.Context, kind, name, label string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	conversation, err := sessionConversationID(h, name)
	if err != nil {
		return err
	}
	found, err := filepath.Glob(fakeTranscriptPattern(h, kind, conversation))
	if err != nil || conversation == "" || len(found) != 1 {
		return fmt.Errorf("want one %s transcript for conversation %q of session %q, found %v (err %w)", kind, conversation, name, found, err)
	}
	content, err := os.ReadFile(found[0])
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(found[0]), "neighbour.jsonl"), []byte("{}\n"), 0o600); err != nil {
		return err
	}
	agentHome := filepath.Join(h.agentHOMEDir, map[string]string{"qwen": ".qwen", "agy": ".gemini"}[kind])
	var files []string
	if err := filepath.WalkDir(agentHome, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			files = append(files, path)
		}
		return err
	}); err != nil {
		return fmt.Errorf("list the files under %s: %w", agentHome, err)
	}
	if h.transcriptSnapshots == nil {
		h.transcriptSnapshots = make(map[string]transcriptSnapshot)
	}
	h.transcriptSnapshots[label] = transcriptSnapshot{path: found[0], content: content, agentFiles: files}
	return nil
}

func onlyCapturedTranscriptIsGone(ctx context.Context, label string) error {
	if err := transcriptCapturedNoLongerExists(ctx, label); err != nil {
		return err
	}
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	snapshot := h.transcriptSnapshots[label]
	if len(snapshot.agentFiles) < 2 {
		return fmt.Errorf("the capture %q holds %v: no file beside the transcript to have survived", label, snapshot.agentFiles)
	}
	for _, path := range snapshot.agentFiles {
		if path == snapshot.path {
			continue
		}
		if _, err := os.Stat(path); err != nil {
			return fmt.Errorf("purge removed more than the transcript: %w", err)
		}
	}
	return nil
}
