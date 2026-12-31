package features

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"
	"github.com/n-orlov/deck/internal/agent"
)

// paneSecretPrefix starts every secret turn the injection steps below save.
// It is not the first-prompt marker, so nothing that withholds first prompts
// alone withholds it: only withholding pane text itself does.
const paneSecretPrefix = "turn-secret-"

var (
	paneSecretsMu sync.Mutex
	// paneSecrets maps a scenario's DECK_HOME and session name to the secret
	// turn saved for it.
	paneSecrets = map[string]string{}
	// paneSecretFrames maps the same key to the deck frame that showed the
	// secret turn, a screen read a later step quotes.
	paneSecretFrames = map[string]string{}
	// paneSecretMinted, when set by the leak test, is told every secret
	// turn an injection step saves.
	paneSecretMinted func(value string)
)

func paneSecretKey(h *ScenarioHarness, name string) string { return h.Home + "\x00" + name }

// registerPaneSecretSteps adds, for the leak test's runs only, steps that
// save a secret as a session's latest turn before its resume (so the resume
// replays it into the pane, and deck's preview renders it), check that it
// really reached a deck client's screen, and fail in the ways a scenario's
// diagnostics quote a screen.
func registerPaneSecretSteps(sc *godog.ScenarioContext) {
	sc.Step(`^session "([^"]+)" saves a secret turn as its latest$`, func(ctx context.Context, name string) error {
		h, err := assertionHarness(ctx)
		if err != nil {
			return err
		}
		conversationID, err := sessionConversationID(h, name)
		if err != nil {
			return err
		}
		if conversationID == "" {
			return fmt.Errorf("session %q has no conversation id", name)
		}
		sum := sha256.Sum256([]byte(h.Home + "\x00secret\x00" + name))
		value := paneSecretPrefix + hex.EncodeToString(sum[:6])
		paneSecretsMu.Lock()
		paneSecrets[paneSecretKey(h, name)] = value
		minted := paneSecretMinted
		paneSecretsMu.Unlock()
		if minted != nil {
			minted(value)
		}
		project := agent.ClaudeProjectDir(h.workingDir)
		path := filepath.Join(h.agentHOMEDir, ".claude", "projects", project, conversationID+".jsonl")
		line, err := json.Marshal(map[string]string{"message": value})
		if err != nil {
			return err
		}
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			return fmt.Errorf("open session %q's transcript: %w", name, err)
		}
		defer f.Close()
		_, err = f.Write(append(line, '\n'))
		return err
	})
	sc.Step(`^deck client "([^"]+)" has rendered session "([^"]+)"'s secret turn$`, func(ctx context.Context, clientName, name string) error {
		h, err := assertionHarness(ctx)
		if err != nil {
			return err
		}
		client, err := h.Client(clientName)
		if err != nil {
			return err
		}
		paneSecretsMu.Lock()
		value := paneSecrets[paneSecretKey(h, name)]
		paneSecretsMu.Unlock()
		if value == "" {
			return fmt.Errorf("session %q saved no secret turn", name)
		}
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if frame := client.Frame(false); strings.Contains(frame, value) {
				paneSecretsMu.Lock()
				paneSecretFrames[paneSecretKey(h, name)] = frame
				paneSecretsMu.Unlock()
				return nil
			}
			time.Sleep(20 * time.Millisecond)
		}
		return fmt.Errorf("deck client %q's preview never rendered session %q's secret turn", clientName, name)
	})
	sc.Step(`^the scenario fails here on purpose$`, func() error {
		return errors.New("deliberate neutral failure")
	})
	// The frame quoted is the one that showed the secret, read steps earlier:
	// a helper that keeps a frame and quotes it later.
	sc.Step(`^a step fails quoting the deck frame that showed session "([^"]+)"'s secret turn$`, func(ctx context.Context, name string) (err error) {
		defer withholdPromptsFrom(ctx, &err)
		h, err := assertionHarness(ctx)
		if err != nil {
			return err
		}
		paneSecretsMu.Lock()
		frame := paneSecretFrames[paneSecretKey(h, name)]
		paneSecretsMu.Unlock()
		if frame == "" {
			return fmt.Errorf("no deck frame showed session %q's secret turn", name)
		}
		return fmt.Errorf("deliberate failure quoting the frame:\n%s", frame)
	})
	sc.Step(`^a step fails quoting deck client "([^"]+)"'s raw stream$`, func(ctx context.Context, name string) (err error) {
		defer withholdPromptsFrom(ctx, &err)
		h, err := assertionHarness(ctx)
		if err != nil {
			return err
		}
		client, err := h.Client(name)
		if err != nil {
			return err
		}
		raw := client.Raw()
		paneSecretsMu.Lock()
		var held bool
		for key, value := range paneSecrets {
			held = held || (strings.HasPrefix(key, h.Home+"\x00") && strings.Contains(raw, value))
		}
		paneSecretsMu.Unlock()
		if !held {
			return fmt.Errorf("deck client %q's raw stream holds no secret turn", name)
		}
		return fmt.Errorf("deliberate failure quoting the raw stream: %q", raw)
	})
}
