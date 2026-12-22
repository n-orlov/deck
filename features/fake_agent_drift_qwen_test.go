package features

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cucumber/godog"
)

// qwenCaptureDir holds the real captures the fake Qwen is held to.
const qwenCaptureDir = "docs/spikes/captures/qwen"

// The pane strings that tell the states apart.
const (
	qwenComposer = "Type your message or @path/to/file"
	qwenRunning  = "esc to cancel)"
	qwenWaiting  = "Waiting for user confirmation..."
	qwenAsk      = "⏸ Ask permissions (shift + tab to cycle)"
)

// qwenDriftPane is how the fake reaches the state of one capture, and the
// strings its pane must and must not carry, as the capture does.
type qwenDriftPane struct {
	approvalMode string
	commands     []string
	carries      []string
	lacks        []string
}

const qwenHeldPrompt = `{"command":"prompt","text":"Write a 600 word essay about rivers. No tools.","hold":true}`

var qwenDriftPanes = map[string]qwenDriftPane{
	"idle":       {approvalMode: "default", carries: []string{">_ Qwen Code", "  >   " + qwenComposer, qwenAsk}, lacks: []string{qwenRunning, qwenWaiting}},
	"idle-plan":  {approvalMode: "plan", carries: []string{"  >   " + qwenComposer, "plan mode (shift + tab to cycle)"}, lacks: []string{qwenRunning, qwenWaiting}},
	"idle-edits": {approvalMode: "auto-edit", carries: []string{"  >   " + qwenComposer, "auto-accept edits (shift + tab to cycle)"}, lacks: []string{qwenRunning, qwenWaiting}},
	"idle-yolo":  {approvalMode: "yolo", carries: []string{"  *   " + qwenComposer, "YOLO mode (shift + tab to cycle)"}, lacks: []string{qwenRunning, qwenWaiting}},
	"running": {approvalMode: "default", commands: []string{qwenHeldPrompt},
		carries: []string{"Thinking…", qwenRunning, "  >   " + qwenComposer, qwenAsk, "Enter to steer · Ctrl+Q to queue"}, lacks: []string{qwenWaiting}},
	"waiting-permission": {approvalMode: "default", commands: []string{qwenHeldPrompt, `{"command":"dialog","kind":"permission"}`},
		carries: []string{"Allow execution of: 'sleep'?", "› 1. Yes, allow once", "Always allow run 'sleep *' commands in this project", "No, suggest changes (esc)", qwenWaiting},
		lacks:   []string{qwenComposer, qwenRunning}},
	"waiting-question": {approvalMode: "default", commands: []string{qwenHeldPrompt, `{"command":"dialog","kind":"question"}`},
		carries: []string{"? AskUserQuestion Ask user 1 question", "Which color do you prefer: red or blue?", "❯ 1. Red", "↑/↓: Navigate | Enter: Select | Esc: Cancel", qwenWaiting},
		lacks:   []string{qwenComposer}},
	"error": {approvalMode: "default", commands: []string{qwenHeldPrompt, `{"command":"error"}`},
		carries: []string{"✕ [API Error: Connection error. (cause: fetch failed)] (Press Ctrl+Y to retry)", "  >   " + qwenComposer, qwenAsk},
		lacks:   []string{qwenRunning, qwenWaiting}},
	"cancelled": {approvalMode: "default", commands: []string{qwenHeldPrompt, `{"command":"esc"}`},
		carries: []string{"> Write a 600 word essay about rivers. No tools. \u200b", qwenAsk},
		lacks:   []string{qwenRunning, qwenWaiting, qwenComposer}},
}

// qwenHookEvents are the events the fake's hooks file registers.
var qwenHookEvents = []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PermissionRequest", "Notification", "PostToolUse", "Stop", "StopFailure", "SessionEnd"}

// qwenKindFields names the payload field that splits an event into the kinds
// hook-payloads.json records.
var qwenKindFields = map[string]string{
	"SessionStart": "source", "Notification": "notification_type",
	"PreToolUse": "tool_name", "PermissionRequest": "tool_name", "PostToolUse": "tool_name",
}

// qwenSentKinds are the kinds the fake must send; it also sends the
// PostToolUse of an answered question, which the captures do not hold.
var qwenSentKinds = []string{
	"SessionStart.startup", "SessionStart.resume", "SessionStart.clear", "UserPromptSubmit", "Stop", "StopFailure", "SessionEnd",
	"Notification.idle_prompt", "Notification.permission_prompt",
	"PreToolUse.run_shell_command", "PermissionRequest.run_shell_command", "PostToolUse.run_shell_command",
	"PreToolUse.ask_user_question", "PermissionRequest.ask_user_question",
}

var errNotTheCapturedRefusal = errors.New("not the captured refusal")

type fakeQwenDriftScenario struct {
	root, dir, binary string
	payloads          []map[string]any
}

func registerFakeQwenDriftSteps(sc *godog.ScenarioContext) {
	scenario := &fakeQwenDriftScenario{}
	sc.After(func(ctx context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if scenario.dir != "" {
			_ = os.RemoveAll(scenario.dir)
		}
		return ctx, nil
	})
	sc.Step(`^the fake Qwen fixture is built$`, scenario.fixtureIsBuilt)
	sc.Step(`^the fake Qwen pane matches the "([^"]*)" capture$`, scenario.paneMatchesCapture)
	sc.Step(`^the fake Qwen refuses an unsaved conversation in the words of the "([^"]*)" capture$`, scenario.refusesAsCaptured)
	sc.Step(`^the fake Qwen plays every hook event it sends$`, scenario.playsEveryHookEvent)
	sc.Step(`^every fake Qwen payload carries exactly the captured keys of its event$`, scenario.payloadsCarryCapturedKeys)
}

func (s *fakeQwenDriftScenario) fixtureIsBuilt(ctx context.Context) error {
	var err error
	if s.root, err = repositoryRoot(); err != nil {
		return err
	}
	if s.dir, err = os.MkdirTemp("", "deck-qwen-drift-"); err != nil {
		return fmt.Errorf("create drift scratch dir: %w", err)
	}
	s.binary = filepath.Join(s.dir, "fake-qwen")
	if output, err := memoGoBuild(ctx, s.root, s.binary, "./cmd/fake-qwen"); err != nil {
		return fmt.Errorf("build fake qwen fixture: %w\n%s", err, output)
	}
	return nil
}

func (s *fakeQwenDriftScenario) capture(name string) (string, error) {
	data, err := os.ReadFile(filepath.Join(s.root, qwenCaptureDir, name))
	if err != nil {
		return "", fmt.Errorf("read the %q capture: %w", name, err)
	}
	return string(data), nil
}

// paneMatchesCapture first holds the table to the capture, then launches the
// fake in a 120x40 pane of a private tmux server, drives it into the state and
// requires the same of its pane.
func (s *fakeQwenDriftScenario) paneMatchesCapture(ctx context.Context, name string) error {
	want, ok := qwenDriftPanes[name]
	if !ok {
		return fmt.Errorf("no pane strings are defined for the %q capture", name)
	}
	recorded, err := s.capture(name + ".txt")
	if err != nil {
		return err
	}
	if err := qwenPaneMismatch(recorded, want); err != nil {
		return fmt.Errorf("the drift table disagrees with the %q capture: %w", name, err)
	}
	dir := filepath.Join(s.dir, "pane-"+name)
	work := filepath.Join(dir, "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		return err
	}
	pane := &driftPane{socket: fmt.Sprintf("drift-qwen-%d-%d", os.Getpid(), driftSocketCounter.Add(1)), dir: dir}
	if _, err := pane.tmux("new-session", "-d", "-x", "120", "-y", "40", "-c", work,
		"env", "FAKE_QWEN_COMMANDS=1", "FAKE_QWEN_SCREEN=1", "QWEN_HOME="+filepath.Join(dir, "home"),
		s.binary, "--session-id", driftSessionID, "--approval-mode", want.approvalMode); err != nil {
		return err
	}
	defer pane.close()
	return driveQwenPane(ctx, pane, want)
}

// driveQwenPane types each command and polls until the pane matches.
func driveQwenPane(ctx context.Context, pane *driftPane, want qwenDriftPane) error {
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
		mismatch := qwenPaneMismatch(string(output), want)
		if mismatch == nil {
			return nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return fmt.Errorf("fake Qwen pane drifted: %w:\n%s", mismatch, output)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// qwenPaneMismatch is why pane does not match want, nil when it does.
func qwenPaneMismatch(pane string, want qwenDriftPane) error {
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

// refusesAsCaptured resumes the captured id, which was never saved: the fake
// must print the capture's message (wrapped there at 80 columns) and exit 1.
func (s *fakeQwenDriftScenario) refusesAsCaptured(ctx context.Context, name string) error {
	recorded, err := s.capture(name + ".txt")
	if err != nil {
		return err
	}
	message, _, found := strings.Cut(recorded, "\nEXIT 1")
	if !found {
		return fmt.Errorf("the %q capture records no exit status 1", name)
	}
	message = strings.ReplaceAll(message, "\n", "")
	_, rest, found := strings.Cut(message, "with ID ")
	if !found {
		return fmt.Errorf("the %q capture names no id: %q", name, message)
	}
	id, _, _ := strings.Cut(rest, ". ")
	runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	command := exec.CommandContext(runCtx, s.binary, "--resume", id)
	command.Env = append(os.Environ(), "QWEN_HOME="+filepath.Join(s.dir, "resume-home"))
	output, err := command.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || strings.TrimSpace(string(output)) != message {
		return fmt.Errorf("resume of an unsaved id: output %q, want exit 1 with %q: %w", output, message, errors.Join(err, errNotTheCapturedRefusal))
	}
	return nil
}

// playsEveryHookEvent runs the fake twice, a launch and a resume, with a
// settings file whose hooks append each payload to one file.
func (s *fakeQwenDriftScenario) playsEveryHookEvent(ctx context.Context) error {
	recorded := filepath.Join(s.dir, "payloads.jsonl")
	settings := filepath.Join(s.dir, "system-defaults.json")
	hooks := map[string]any{}
	for _, event := range qwenHookEvents {
		hooks[event] = []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": `{ cat; echo; } >> "$DRIFT_OUT"`, "timeout": 5000}}}}
	}
	encoded, err := json.Marshal(map[string]any{"hooks": hooks})
	if err != nil {
		return err
	}
	if err := os.WriteFile(settings, encoded, 0o600); err != nil {
		return err
	}
	environment := append(os.Environ(), "FAKE_QWEN_COMMANDS=1", "QWEN_HOME="+filepath.Join(s.dir, "hook-home"),
		"QWEN_CODE_SYSTEM_DEFAULTS_PATH="+settings, "DRIFT_OUT="+recorded)
	launch := []string{
		"hello",
		`{"command":"prompt","text":"run it","hold":true}`,
		`{"command":"dialog","kind":"permission"}`, `{"command":"approve"}`,
		`{"command":"dialog","kind":"question"}`, `{"command":"approve"}`,
		`{"command":"error"}`,
		"/clear",
		"again",
		"/quit",
	}
	if err := s.runFake(ctx, environment, launch, "--session-id", driftSessionID); err != nil {
		return err
	}
	if err := s.runFake(ctx, environment, []string{"once more", "/clear", "/quit"}, "--session-id", "22222222-3333-4444-8555-666666666666"); err != nil {
		return err
	}
	// The first launch's prompts saved driftSessionID, so it resumes.
	if err := s.runFake(ctx, environment, []string{"/quit"}, "--resume", driftSessionID); err != nil {
		return err
	}
	data, err := os.ReadFile(recorded)
	if err != nil {
		return fmt.Errorf("the fake Qwen fired no hook: %w", err)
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

func (s *fakeQwenDriftScenario) runFake(ctx context.Context, environment, lines []string, args ...string) error {
	runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	command := exec.CommandContext(runCtx, s.binary, args...)
	command.Dir = s.dir
	command.Env = environment
	command.Stdin = strings.NewReader(strings.Join(lines, "\n") + "\n")
	if output, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("run the fake Qwen: %w\n%s", err, output)
	}
	return nil
}

// payloadsCarryCapturedKeys requires every sent payload's keys, nested ones
// too, to be exactly those of the captured payload of its kind.
func (s *fakeQwenDriftScenario) payloadsCarryCapturedKeys() error {
	data, err := s.capture("hook-payloads.json")
	if err != nil {
		return err
	}
	var captured map[string]map[string]any
	if err := json.Unmarshal([]byte(data), &captured); err != nil {
		return fmt.Errorf("parse hook-payloads.json: %w", err)
	}
	sent := map[string]bool{}
	for _, payload := range s.payloads {
		kind := qwenPayloadKind(payload)
		sent[kind] = true
		recorded, ok := capturedQwenPayload(captured, kind)
		if !ok {
			return fmt.Errorf("the fake Qwen sends %s, which the captures do not hold", kind)
		}
		if got, want := keyPaths("", payload), keyPaths("", recorded); !slices.Equal(got, want) {
			return fmt.Errorf("%s payload keys drifted:\n got %q\nwant %q", kind, got, want)
		}
	}
	for _, kind := range qwenSentKinds {
		if !sent[kind] {
			return fmt.Errorf("the fake Qwen never sent %s", kind)
		}
	}
	return nil
}

// capturedQwenPayload is the captured payload a sent kind is held to. The
// answered question's PostToolUse was not captured: it takes the keys of the
// shell's PostToolUse, with the tool_input of the question's PreToolUse.
func capturedQwenPayload(captured map[string]map[string]any, kind string) (map[string]any, bool) {
	if kind != "PostToolUse.ask_user_question" {
		recorded, ok := captured[kind]
		return recorded, ok
	}
	recorded := maps.Clone(captured["PostToolUse.run_shell_command"])
	recorded["tool_input"] = captured["PreToolUse.ask_user_question"]["tool_input"]
	return recorded, true
}

func qwenPayloadKind(payload map[string]any) string {
	event, _ := payload["hook_event_name"].(string)
	field, split := qwenKindFields[event]
	if !split {
		return event
	}
	value, _ := payload[field].(string)
	return event + "." + value
}

// keyPaths lists the sorted, distinct key paths of a JSON value.
func keyPaths(prefix string, value any) []string {
	var out []string
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			out = append(out, prefix+key)
			out = append(out, keyPaths(prefix+key+".", child)...)
		}
	case []any:
		for _, child := range typed {
			out = append(out, keyPaths(prefix+"[].", child)...)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
