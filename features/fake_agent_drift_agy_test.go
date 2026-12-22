package features

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cucumber/godog"
)

// agyCaptureDir holds the real captures the fake agy is held to.
const agyCaptureDir = "docs/spikes/captures/agy"

// The pane strings that tell the states apart.
const (
	agyShortcuts = "? for shortcuts"
	agyCancel    = "esc to cancel"
	agyNeedsYou  = "⚑ 1 needs you · alt+[ agents"
	agyComposer  = "─\n>\n─"
)

// agyDriftPane is how the fake reaches the state of one capture, and the
// strings its pane must and must not carry, as the capture does.
type agyDriftPane struct {
	trust    bool
	commands []string
	carries  []string
	lacks    []string
}

const agyHeldPrompt = `{"command":"prompt","text":"Write a 600 word essay about rivers. No tools.","hold":true}`

var agyDriftPanes = map[string]agyDriftPane{
	"idle": {carries: []string{"Antigravity CLI 1.6.1", agyComposer, agyShortcuts, "Gemini Hydrogen · high"}, lacks: []string{agyCancel}},
	"running": {commands: []string{agyHeldPrompt},
		carries: []string{"⣾  ", agyComposer, agyCancel}, lacks: []string{agyShortcuts, agyNeedsYou}},
	"waiting-permission": {commands: []string{agyHeldPrompt, `{"command":"dialog","kind":"permission"}`},
		carries: []string{"Requesting permission for:", "touch zz.txt", "Run this command?", "> 1. Yes, run command",
			"always allow in this conversation for commands that start with 'touch'", "4. No, cancel",
			"↑/↓ Navigate · tab Amend", agyCancel, agyNeedsYou},
		lacks: []string{agyShortcuts}},
	"waiting-question": {commands: []string{agyHeldPrompt, `{"command":"dialog","kind":"question"}`},
		carries: []string{"Question 1/1: Red or blue?", "> 1. Red", "3. Write-in...", "↑/↓ Navigate · enter Select · esc Skip", agyCancel, agyNeedsYou},
		lacks:   []string{agyShortcuts}},
	"waiting-trust": {trust: true,
		carries: []string{"Accessing workspace:", "Do you trust the contents of this project?",
			"Antigravity CLI requires permission to read, edit, and execute files here.",
			"> Yes, I trust this folder", "  No, exit", "↑/↓ Navigate · enter Confirm"},
		lacks: []string{agyCancel, agyShortcuts, "Antigravity CLI 1.6.1"}},
	"cancelled": {commands: []string{agyHeldPrompt, `{"command":"esc"}`},
		carries: []string{"⎿  Interrupted · What should Antigravity CLI do instead?", agyComposer, agyShortcuts},
		lacks:   []string{agyCancel}},
}

// agyHookEvents are the events the fake's hooks file registers, and whether
// each takes matcher groups.
var agyHookEvents = map[string]bool{
	"SessionStart": false, "PreInvocation": false, "PostInvocation": false, "Stop": false,
	"PreToolUse": true, "PostToolUse": true,
}

// agySentKinds are the kinds the fake must send; a tool event's kind names its
// tool.
var agySentKinds = []string{
	"SessionStart", "PreInvocation", "PostInvocation", "Stop",
	"PreToolUse.run_command", "PostToolUse.run_command", "PreToolUse.ask_question", "PostToolUse.ask_question",
}

type fakeAgyDriftScenario struct {
	root, dir, binary string
	payloads          []map[string]any
}

func registerFakeAgyDriftSteps(sc *godog.ScenarioContext) {
	scenario := &fakeAgyDriftScenario{}
	sc.After(func(ctx context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if scenario.dir != "" {
			_ = os.RemoveAll(scenario.dir)
		}
		return ctx, nil
	})
	sc.Step(`^the fake agy fixture is built$`, scenario.fixtureIsBuilt)
	sc.Step(`^the fake agy pane matches the "([^"]*)" capture$`, scenario.paneMatchesCapture)
	sc.Step(`^the fake agy plays every hook event it sends$`, scenario.playsEveryHookEvent)
	sc.Step(`^every fake agy payload carries exactly the captured keys of its event$`, scenario.payloadsCarryCapturedKeys)
}

func (s *fakeAgyDriftScenario) fixtureIsBuilt(ctx context.Context) error {
	var err error
	if s.root, err = repositoryRoot(); err != nil {
		return err
	}
	if s.dir, err = os.MkdirTemp("", "deck-agy-drift-"); err != nil {
		return fmt.Errorf("create drift scratch dir: %w", err)
	}
	s.binary = filepath.Join(s.dir, "fake-agy")
	if output, err := memoGoBuild(ctx, s.root, s.binary, "./cmd/fake-agy"); err != nil {
		return fmt.Errorf("build fake agy fixture: %w\n%s", err, output)
	}
	return nil
}

func (s *fakeAgyDriftScenario) capture(name string) (string, error) {
	data, err := os.ReadFile(filepath.Join(s.root, agyCaptureDir, name))
	if err != nil {
		return "", fmt.Errorf("read the %q capture: %w", name, err)
	}
	return string(data), nil
}

// paneMatchesCapture first holds the table to the capture, then launches the
// fake in a 120x40 pane of a private tmux server, drives it into the state and
// requires the same of its pane.
func (s *fakeAgyDriftScenario) paneMatchesCapture(ctx context.Context, name string) error {
	want, ok := agyDriftPanes[name]
	if !ok {
		return fmt.Errorf("no pane strings are defined for the %q capture", name)
	}
	recorded, err := s.capture(name + ".txt")
	if err != nil {
		return err
	}
	if err := agyPaneMismatch(recorded, want); err != nil {
		return fmt.Errorf("the drift table disagrees with the %q capture: %w", name, err)
	}
	dir := filepath.Join(s.dir, "pane-"+name)
	work := filepath.Join(dir, "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		return err
	}
	environment := []string{"FAKE_AGY_COMMANDS=1", "FAKE_AGY_SCREEN=1", "HOME=" + filepath.Join(dir, "home")}
	if want.trust {
		environment = append(environment, "FAKE_AGY_TRUST=1")
	}
	pane := &driftPane{socket: fmt.Sprintf("drift-agy-%d-%d", os.Getpid(), driftSocketCounter.Add(1)), dir: dir}
	args := append([]string{"new-session", "-d", "-x", "120", "-y", "40", "-c", work, "env"}, environment...)
	if _, err := pane.tmux(append(args, s.binary)...); err != nil {
		return err
	}
	defer pane.close()
	return driveAgyPane(ctx, pane, want)
}

// driveAgyPane types each command and polls until the pane matches.
func driveAgyPane(ctx context.Context, pane *driftPane, want agyDriftPane) error {
	for _, command := range want.commands {
		if _, err := pane.tmux("send-keys", "-l", command); err != nil {
			return err
		}
		if _, err := pane.tmux("send-keys", "Enter"); err != nil {
			return err
		}
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		output, err := pane.tmux("capture-pane", "-p", "-t", "0")
		if err != nil {
			return err
		}
		mismatch := agyPaneMismatch(string(output), want)
		if mismatch == nil {
			return nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return fmt.Errorf("fake agy pane drifted: %w:\n%s", mismatch, output)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// agyPaneMismatch is why pane does not match want, nil when it does.
func agyPaneMismatch(pane string, want agyDriftPane) error {
	for _, key := range want.carries {
		if !strings.Contains(pane, key) {
			return fmt.Errorf("missing %q", key)
		}
	}
	for _, key := range want.lacks {
		if strings.Contains(pane, key) {
			return fmt.Errorf("unexpected %q", key)
		}
	}
	return nil
}

// playsEveryHookEvent runs the fake with an added directory whose hooks append
// each payload to one file.
func (s *fakeAgyDriftScenario) playsEveryHookEvent(ctx context.Context) error {
	recorded := filepath.Join(s.dir, "payloads.jsonl")
	added := filepath.Join(s.dir, "added")
	entry := map[string]any{"type": "command", "command": `{ cat; echo; } >> "$DRIFT_OUT"; echo '{}'`, "timeout": 5}
	events := map[string]any{}
	for event, grouped := range agyHookEvents {
		events[event] = []any{entry}
		if grouped {
			events[event] = []any{map[string]any{"matcher": "*", "hooks": []any{entry}}}
		}
	}
	encoded, err := json.Marshal(map[string]any{"drift": events})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(added, ".agents"), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(added, ".agents", "hooks.json"), encoded, 0o600); err != nil {
		return err
	}
	lines := []string{
		"hello",
		`{"command":"prompt","text":"run it","hold":true}`,
		`{"command":"dialog","kind":"permission"}`, `{"command":"approve"}`,
		`{"command":"dialog","kind":"question"}`, `{"command":"approve"}`,
		`{"command":"stop"}`,
		"/quit",
	}
	runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	command := exec.CommandContext(runCtx, s.binary, "--add-dir", added)
	command.Dir = s.dir
	command.Env = append(os.Environ(), "FAKE_AGY_COMMANDS=1", "HOME="+filepath.Join(s.dir, "hook-home"), "DRIFT_OUT="+recorded)
	command.Stdin = strings.NewReader(strings.Join(lines, "\n") + "\n")
	if output, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("run the fake agy: %w\n%s", err, output)
	}
	data, err := os.ReadFile(recorded)
	if err != nil {
		return fmt.Errorf("the fake agy fired no hook: %w", err)
	}
	s.payloads = nil
	for line := range bytes.Lines(data) {
		var payload map[string]any
		if err := json.Unmarshal(line, &payload); err != nil {
			return fmt.Errorf("a payload is not a JSON object: %w: %s", err, line)
		}
		s.payloads = append(s.payloads, payload)
	}
	return nil
}

// payloadsCarryCapturedKeys requires every sent payload's keys, nested ones
// too, to be exactly those of the captured payload of its kind.
func (s *fakeAgyDriftScenario) payloadsCarryCapturedKeys() error {
	data, err := s.capture("hook-payloads.json")
	if err != nil {
		return err
	}
	var captured map[string]map[string]any
	if err := json.Unmarshal([]byte(data), &captured); err != nil {
		return fmt.Errorf("parse hook-payloads.json: %w", err)
	}
	var sent []string
	for _, payload := range s.payloads {
		kind := agyPayloadKind(payload)
		sent = append(sent, kind)
		recorded, ok := captured[kind]
		if !ok {
			return fmt.Errorf("the fake agy sends %s, which the captures do not hold", kind)
		}
		if got, want := keyPaths("", payload), keyPaths("", recorded); !slices.Equal(got, want) {
			return fmt.Errorf("%s payload keys drifted:\n got %q\nwant %q", kind, got, want)
		}
	}
	for _, kind := range agySentKinds {
		if !slices.Contains(sent, kind) {
			return fmt.Errorf("the fake agy never sent %s", kind)
		}
	}
	return nil
}

func agyPayloadKind(payload map[string]any) string {
	event, _ := payload["hookEventName"].(string)
	if !agyHookEvents[event] {
		return event
	}
	call, _ := payload["toolCall"].(map[string]any)
	name, _ := call["name"].(string)
	return event + "." + name
}
