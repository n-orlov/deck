package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

const testSessionID = "11111111-2222-4333-8444-555555555555"

type outcome struct {
	code           int
	stdout, stderr string
}

// harness is one temporary QWEN_HOME, working directory and settings file whose
// hooks append every payload to one file.
type harness struct {
	t                                *testing.T
	home, cwd, settings, payloadFile string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	dir := t.TempDir()
	h := &harness{t: t, home: filepath.Join(dir, "qwen-home"), cwd: filepath.Join(dir, "work.tree"),
		settings: filepath.Join(dir, "system-defaults.json"), payloadFile: filepath.Join(dir, "payloads.jsonl")}
	if err := os.MkdirAll(h.cwd, 0o700); err != nil {
		t.Fatal(err)
	}
	hooks := map[string]any{}
	for _, event := range []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PermissionRequest", "Notification", "PostToolUse", "Stop", "StopFailure", "SessionEnd"} {
		hooks[event] = []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "{ cat; echo; } >> '" + h.payloadFile + "'", "timeout": 5000}}}}
	}
	h.writeSettings(map[string]any{"hooks": hooks})
	return h
}

func (h *harness) writeSettings(settings any) {
	h.t.Helper()
	encoded, err := json.Marshal(settings)
	if err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(h.settings, encoded, 0o600); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) getenv(extra map[string]string) func(string) string {
	return func(key string) string {
		if value, ok := extra[key]; ok {
			return value
		}
		switch key {
		case "QWEN_HOME":
			return h.home
		case defaultsEnvironment:
			return h.settings
		}
		return ""
	}
}

func (h *harness) run(args []string, stdin string, env map[string]string) outcome {
	h.t.Helper()
	var stdout, stderr bytes.Buffer
	code := runWithIO(args, strings.NewReader(stdin), &stdout, &stderr, h.getenv(env), func() (string, error) { return h.cwd, nil }, nil)
	return outcome{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// play runs a new session in commands mode over the given pane lines.
func (h *harness) play(lines ...string) outcome {
	h.t.Helper()
	got := h.run([]string{"--session-id", testSessionID}, strings.Join(lines, "\n")+"\n", map[string]string{commandsEnvironment: "1"})
	if got.code != 0 {
		h.t.Fatalf("run = %d, stderr %q", got.code, got.stderr)
	}
	return got
}

func (h *harness) transcript(id string) string {
	return filepath.Join(h.home, "projects", slugPattern.ReplaceAllString(h.cwd, "-"), "chats", id+".jsonl")
}

// payloads returns every hook payload fired so far, in order.
func (h *harness) payloads() []map[string]any {
	h.t.Helper()
	data, err := os.ReadFile(h.payloadFile)
	if err != nil {
		h.t.Fatal(err)
	}
	var out []map[string]any
	decoder := json.NewDecoder(bytes.NewReader(data))
	for {
		var payload map[string]any
		if err := decoder.Decode(&payload); err == io.EOF {
			return out
		} else if err != nil {
			h.t.Fatal(err)
		}
		out = append(out, payload)
	}
}

// events names each fired payload, with what distinguishes it.
func (h *harness) events() []string {
	h.t.Helper()
	var out []string
	for _, p := range h.payloads() {
		name := p["hook_event_name"].(string)
		for _, key := range []string{"source", "notification_type", "tool_name", "reason"} {
			if value, ok := p[key].(string); ok {
				name += ":" + value
			}
		}
		out = append(out, name)
	}
	return out
}

func wantEvents(t *testing.T, h *harness, want ...string) {
	t.Helper()
	if got := h.events(); !slices.Equal(got, want) {
		t.Fatalf("hook events:\n got %q\nwant %q", got, want)
	}
}

const (
	started = "SessionStart:startup"
	idle    = "Notification:idle_prompt"
	exited  = "SessionEnd:prompt_input_exit"
)

func TestSessionIDIsRefusedForASavedConversation(t *testing.T) {
	h := newHarness(t)
	h.play("hello")
	got := h.run([]string{"--session-id", testSessionID, "--approval-mode", "default"}, "", nil)
	if got.code != 1 || got.stderr != "Error: Session Id "+testSessionID+" already exists.\n" || got.stdout != "" {
		t.Fatalf("reused id = (%d, stderr %q, stdout %q)", got.code, got.stderr, got.stdout)
	}
}

func TestSessionIDIsAcceptedAgainWithoutAPrompt(t *testing.T) {
	h := newHarness(t)
	for range 2 {
		h.play()
	}
	if _, err := os.Stat(h.transcript(testSessionID)); !os.IsNotExist(err) {
		t.Fatalf("a never-prompted session has a transcript: %v", err)
	}
}

func TestResumeIsRefusedForAnUnsavedConversation(t *testing.T) {
	h := newHarness(t)
	h.play() // launched, never prompted: only <id>.runtime.json
	for _, id := range []string{testSessionID, "../escape"} {
		got := h.run([]string{"--resume", id}, "", nil)
		want := "No saved session found with ID " + id + ". Run `qwen --resume` without an ID to choose from existing sessions.\n"
		if got.code != 1 || got.stderr != want {
			t.Fatalf("resume %s = (%d, %q), want exit 1 %q", id, got.code, got.stderr, want)
		}
	}
}

func TestResumeOfASavedConversation(t *testing.T) {
	h := newHarness(t)
	h.play("hello")
	got := h.run([]string{"--resume=" + testSessionID, "--approval-mode=yolo"}, "", nil)
	if got.code != 0 || !strings.Contains(got.stdout, "fake-qwen session: resume\n") {
		t.Fatalf("resume = (%d, %q, %q)", got.code, got.stdout, got.stderr)
	}
	payloads := h.payloads()
	start := payloads[len(payloads)-2]
	if start["source"] != "resume" || start["permission_mode"] != "yolo" || start["session_id"] != testSessionID {
		t.Fatalf("resume SessionStart = %v", start)
	}
}

func TestFirstPromptCreatesTheTranscript(t *testing.T) {
	h := newHarness(t)
	h.play(`{"command":"prompt","text":"first","hold":true}`)
	data, err := os.ReadFile(h.transcript(testSessionID))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"type":"user"`) || !strings.Contains(string(data), `"text":"first"`) {
		t.Fatalf("transcript = %s", data)
	}
	wantEvents(t, h, started, "UserPromptSubmit", exited)
}

func TestAFullTurn(t *testing.T) {
	h := newHarness(t)
	got := h.play("hello")
	wantEvents(t, h, started, "UserPromptSubmit", "Stop", idle, exited)
	payloads := h.payloads()
	if payloads[1]["prompt"] != "hello" || payloads[1]["submitted_prompt"] != "hello" || payloads[1]["transcript_path"] != h.transcript(testSessionID) {
		t.Fatalf("UserPromptSubmit = %v", payloads[1])
	}
	if payloads[2]["last_assistant_message"] != replyPrefix+"hello" {
		t.Fatalf("Stop = %v", payloads[2])
	}
	data, err := os.ReadFile(h.transcript(testSessionID))
	if err != nil {
		t.Fatal(err)
	}
	kinds := []string{}
	for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
		var record struct{ Type string }
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		kinds = append(kinds, record.Type)
	}
	if !slices.Equal(kinds, []string{"user", "assistant", "system"}) || !strings.Contains(string(data), `"thought":true`) {
		t.Fatalf("transcript = %s", data)
	}
	if !strings.Contains(got.stdout, "fake-qwen hook fired: Stop\n") || !strings.HasPrefix(got.stdout, "\x1b[?2004h") {
		t.Fatalf("pane = %q", got.stdout)
	}
}

func TestInitialPromptIsTheFirstTurn(t *testing.T) {
	h := newHarness(t)
	got := h.run([]string{"--session-id", testSessionID, "-i", "do it", "-m", "other"}, "", nil)
	if got.code != 0 {
		t.Fatalf("run = %d %q", got.code, got.stderr)
	}
	wantEvents(t, h, started, "UserPromptSubmit", "Stop", idle, exited)
	if h.payloads()[0]["model"] != "other" {
		t.Fatalf("SessionStart = %v", h.payloads()[0])
	}
}

func TestClearGivesANewSessionID(t *testing.T) {
	h := newHarness(t)
	h.play("one", "/clear", "two", `{"command":"clear"}`)
	wantEvents(t, h, started, "UserPromptSubmit", "Stop", idle,
		"SessionEnd:clear", "SessionStart:clear", "UserPromptSubmit", "Stop", idle,
		"SessionEnd:clear", "SessionStart:clear", exited)
	payloads := h.payloads()
	renewed := payloads[5]["session_id"].(string)
	if renewed == testSessionID || !uuidPattern.MatchString(renewed) || payloads[4]["session_id"] != testSessionID {
		t.Fatalf("/clear kept the id: %v then %v", payloads[4], payloads[5])
	}
	if _, err := os.Stat(h.transcript(renewed)); err != nil {
		t.Fatalf("no transcript under the new id: %v", err)
	}
}

func TestEscSendsNoStop(t *testing.T) {
	h := newHarness(t)
	h.play(`{"command":"prompt","text":"long","hold":true}`, `{"command":"esc"}`, `{"command":"esc"}`)
	wantEvents(t, h, started, "UserPromptSubmit", idle, exited)
}

func TestEscOnADialogSendsNoStop(t *testing.T) {
	h := newHarness(t)
	h.play(`{"command":"prompt","text":"ask","hold":true}`, `{"command":"dialog","kind":"question"}`, `{"command":"esc"}`)
	wantEvents(t, h, started, "UserPromptSubmit",
		"PreToolUse:ask_user_question", "PermissionRequest:ask_user_question", "Notification:permission_prompt",
		idle, exited)
}

func TestAPIFailureSendsStopFailure(t *testing.T) {
	h := newHarness(t)
	h.play(`{"command":"prompt","text":"go","hold":true}`, `{"command":"error"}`)
	wantEvents(t, h, started, "UserPromptSubmit", idle, "StopFailure", exited)
	failure := h.payloads()[3]
	if failure["error"] != "unknown" || failure["error_details"] != "Connection error. (cause: fetch failed)" {
		t.Fatalf("StopFailure = %v", failure)
	}
}

func TestMidTurnIdlePrompt(t *testing.T) {
	h := newHarness(t)
	h.play(`{"command":"prompt","text":"go","hold":true}`, `{"command":"tool","text":"sleep 9"}`)
	wantEvents(t, h, started, "UserPromptSubmit", "PreToolUse:run_shell_command", idle, exited)
}

func TestPermissionApprovedThenStop(t *testing.T) {
	h := newHarness(t)
	h.play(`{"command":"prompt","text":"go","hold":true}`, `{"command":"dialog","kind":"permission","text":"ls -l"}`,
		`{"command":"approve"}`, `{"command":"stop"}`)
	wantEvents(t, h, started, "UserPromptSubmit",
		"PreToolUse:run_shell_command", "PermissionRequest:run_shell_command", "Notification:permission_prompt",
		"PostToolUse:run_shell_command", "Stop", idle, exited)
}

func TestQuietDialogFiresNoHook(t *testing.T) {
	h := newHarness(t)
	h.play(`{"command":"dialog","kind":"permission","quiet":true}`, `{"command":"esc"}`)
	wantEvents(t, h, started, exited)
}

func TestCommandsThatCannotBePlayed(t *testing.T) {
	for line, want := range map[string]string{
		`{"command":"stop"}`:                      "no turn is in progress",
		`{"command":"tool"}`:                      "no turn is in progress",
		`{"command":"error"}`:                     "no turn is in progress",
		`{"command":"dialog","kind":"question"}`:  "no turn is in progress",
		`{"command":"dialog","kind":"elsewhere"}`: `unknown dialog kind "elsewhere"`,
		`{"command":"approve"}`:                   "no dialog is open",
		`{"command":"nonsense"}`:                  `unknown command "nonsense"`,
	} {
		h := newHarness(t)
		got := h.run([]string{"--session-id", testSessionID}, line+"\n", map[string]string{commandsEnvironment: "1"})
		if got.code != 2 || got.stderr != "fake-qwen: "+want+"\n" {
			t.Errorf("%s = (%d, %q), want exit 2 %q", line, got.code, got.stderr, want)
		}
	}
}

func TestExitCommandAndTypedQuit(t *testing.T) {
	for _, line := range []string{`{"command":"exit"}`, "/quit", "/exit"} {
		h := newHarness(t)
		h.play("", line, "never played")
		wantEvents(t, h, started, exited)
	}
}

func TestBracketedPasteIsOneDraft(t *testing.T) {
	h := newHarness(t)
	h.play("\x1b[I\x1b[200~first {line}", "\x1b[Osecond", "third\x1b[201~", "")
	if got := h.payloads()[1]["prompt"]; got != "first {line}\nsecond\nthird" {
		t.Fatalf("prompt = %q", got)
	}
}

func TestFailingAndPrintingHooksDoNotStopTheFixture(t *testing.T) {
	h := newHarness(t)
	entry := func(command string) []any {
		return []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": command}}}}
	}
	h.writeSettings(map[string]any{"hooks": map[string]any{"SessionStart": entry("exit 3"), "SessionEnd": entry("printf said")}})
	got := h.run([]string{"--session-id", testSessionID}, "", nil)
	if got.code != 0 || !strings.Contains(got.stdout, "hook failed: SessionStart\n") || !strings.Contains(got.stdout, "hook stdout: said\n") {
		t.Fatalf("run = (%d, %q)", got.code, got.stdout)
	}
}

func TestNoUsableSettingsFileRunsNoHook(t *testing.T) {
	h := newHarness(t)
	broken := filepath.Join(h.home, "..", "broken.json")
	if err := os.WriteFile(broken, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"", broken, broken + ".missing"} {
		got := h.run([]string{"--session-id", testSessionID}, "", map[string]string{defaultsEnvironment: path})
		if got.code != 0 || strings.Contains(got.stdout, "hook") {
			t.Fatalf("settings %q = (%d, %q)", path, got.code, got.stdout)
		}
	}
}

func TestTranscriptRoot(t *testing.T) {
	for _, tc := range []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{"QWEN_RUNTIME_DIR": "/r", "QWEN_HOME": "/q", "HOME": "/h"}, "/r"},
		{map[string]string{"QWEN_HOME": "/q", "HOME": "/h"}, "/q"},
		{map[string]string{"HOME": "/h"}, "/h/.qwen"},
		{nil, ""},
	} {
		if got := qwenRoot(func(key string) string { return tc.env[key] }); got != tc.want {
			t.Errorf("qwenRoot(%v) = %q, want %q", tc.env, got, tc.want)
		}
	}
}

func TestRefusedArgvAndFaults(t *testing.T) {
	for _, tc := range []struct {
		args []string
		env  map[string]string
		code int
		want string
	}{
		{[]string{"--continue"}, nil, 1, "Unknown argument: --continue\n"},
		{[]string{"--resume"}, nil, 1, "Not enough arguments following: --resume\n"},
		{[]string{"--approval-mode", "never"}, nil, 1, "Invalid values: approval-mode: never\n"},
		{[]string{"--session-id", testSessionID, "--resume", testSessionID}, nil, 1, "Cannot use both --session-id and --resume\n"},
		{[]string{"--session-id", "no"}, nil, 1, "Invalid session ID: no\n"},
		{nil, map[string]string{exitCodeEnvironment: "200"}, 2, "fake-qwen: FAKE_QWEN_EXIT_CODE must be an integer from 0 through 125\n"},
		{nil, map[string]string{"QWEN_HOME": ""}, 2, "fake-qwen: none of QWEN_RUNTIME_DIR, QWEN_HOME and HOME is set\n"},
	} {
		h := newHarness(t)
		got := h.run(tc.args, "", tc.env)
		if got.code != tc.code || got.stderr != tc.want {
			t.Errorf("%v = (%d, %q), want (%d, %q)", tc.args, got.code, got.stderr, tc.code, tc.want)
		}
	}
}

func TestExitCodeAndHelp(t *testing.T) {
	h := newHarness(t)
	if got := h.run(nil, "", map[string]string{exitCodeEnvironment: "7"}); got.code != 7 {
		t.Fatalf("exit code = %d (%q)", got.code, got.stderr)
	}
	if got := h.run([]string{"--help"}, "", nil); got.code != 0 || got.stdout != helpText {
		t.Fatalf("--help = (%d, %q)", got.code, got.stdout)
	}
}

func TestUnwritableHomeIsAFixtureFault(t *testing.T) {
	h := newHarness(t)
	file := filepath.Join(h.cwd, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	got := h.run(nil, "", map[string]string{"QWEN_HOME": file})
	if got.code != 2 || !strings.Contains(got.stderr, "create chats directory") {
		t.Fatalf("run = (%d, %q)", got.code, got.stderr)
	}
}

func TestScreenModeDrawsTheTUIAndLeavesIt(t *testing.T) {
	h := newHarness(t)
	got := h.run([]string{"--session-id", testSessionID, "--approval-mode", "yolo"},
		"a\n"+`{"command":"prompt","text":"one\ntwo","hold":true}`+"\n"+`{"command":"esc"}`+"\n",
		map[string]string{commandsEnvironment: "1", screenEnvironment: "1"})
	if got.code != 0 {
		t.Fatalf("run = %d %q", got.code, got.stderr)
	}
	for _, want := range []string{"\x1b[?1049h", "\x1b[?1002h", "\x1b[?1049l", "esc to cancel)", "YOLO mode (shift + tab to cycle)", "    two" + cursorMark, "qwen --resume " + testSessionID} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("screen output lacks %q", want)
		}
	}
}

func TestSignals(t *testing.T) {
	h := newHarness(t)
	var out bytes.Buffer
	sizes := 0
	running := &app{sess: &session{id: testSessionID}, out: &out, screen: newScreen(&out, h.cwd, "default"), recordSize: func() { sizes++ }}
	out.Reset()
	if running.onSignal(syscall.SIGWINCH) || !strings.Contains(out.String(), placeholder) {
		t.Fatalf("SIGWINCH must redraw and keep serving: %q", out.String())
	}
	if sizes != 1 {
		t.Fatalf("recorded %d sizes on SIGWINCH", sizes)
	}
	if !running.onSignal(syscall.SIGINT) || !running.ended {
		t.Fatal("SIGINT must shut the session down")
	}
	out.Reset()
	running.screen.redraw()
	running.screen.stop(testSessionID)
	running.shutdown()
	if out.Len() != 0 {
		t.Fatalf("drew after leaving the TUI: %q", out.String())
	}
}

func TestServeStopsOnASignal(t *testing.T) {
	signals := make(chan os.Signal, 2)
	signals <- syscall.SIGWINCH
	signals <- syscall.SIGINT
	reader, writer := io.Pipe()
	defer func() { _ = writer.Close() }()
	running := &app{sess: &session{id: testSessionID}, out: io.Discard, recordSize: func() {}}
	if err := running.serve(reader, signals); err != nil || !running.ended {
		t.Fatalf("serve = %v, ended %v", err, running.ended)
	}
}

func TestCollectSignalsForwardsEachKind(t *testing.T) {
	var slots []chan<- os.Signal
	merged := collectSignals(func(slot chan<- os.Signal, _ ...os.Signal) { slots = append(slots, slot) })
	if len(slots) != 2 {
		t.Fatalf("registered %d slots", len(slots))
	}
	slots[0] <- syscall.SIGINT
	if got := <-merged; got != syscall.SIGINT {
		t.Fatalf("forwarded %v", got)
	}
}

func TestSizesAreLoggedUnderDeckHome(t *testing.T) {
	h := newHarness(t)
	deckHome := filepath.Join(h.cwd, "deck")
	h.run([]string{"--session-id", testSessionID}, "", map[string]string{"DECK_HOME": deckHome})
	data, err := os.ReadFile(filepath.Join(deckHome, "log", sizesLogName))
	if err != nil || string(data) != "80x24\n" {
		t.Fatalf("sizes log = %q, %v", data, err)
	}
	// An unwritable DECK_HOME is dropped silently.
	file := filepath.Join(h.cwd, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := h.run(nil, "", map[string]string{"DECK_HOME": file}); got.code != 0 {
		t.Fatalf("run = (%d, %q)", got.code, got.stderr)
	}
}

func TestWrapAndFrame(t *testing.T) {
	if got := wrapText("abcde", 2); !slices.Equal(got, []string{"ab", "cd", "e"}) {
		t.Fatalf("wrap = %q", got)
	}
	s := &screen{out: io.Discard, cwd: "/w", mode: "default", lines: []string{"a", "b", "c"}}
	if frame := s.frame(80, 5); len(frame) != 5 || frame[0] != "c" {
		t.Fatalf("frame = %q", frame)
	}
	if n, err := s.Write([]byte("par")); n != 3 || err != nil || s.partial != "par" {
		t.Fatalf("partial write = %d %v %q", n, err, s.partial)
	}
}
