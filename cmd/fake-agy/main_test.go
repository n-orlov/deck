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

const unknownID = "11111111-2222-4333-8444-555555555555"

type outcome struct {
	code           int
	stdout, stderr string
}

// harness is one temporary HOME, working directory and added directory whose
// hooks append every payload to one file and print {}.
type harness struct {
	t                             *testing.T
	home, cwd, added, payloadFile string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	dir := t.TempDir()
	h := &harness{t: t, home: filepath.Join(dir, "home"), cwd: filepath.Join(dir, "work"),
		added: filepath.Join(dir, "added"), payloadFile: filepath.Join(dir, "payloads.jsonl")}
	for _, made := range []string{h.cwd, filepath.Join(h.added, ".agents")} {
		if err := os.MkdirAll(made, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	record := map[string]any{"type": "command", "command": "{ cat; echo; } >> '" + h.payloadFile + "'; echo '{}'", "timeout": 5}
	events := map[string]any{}
	for _, event := range []string{"SessionStart", "PreInvocation", "PostInvocation", "Stop"} {
		events[event] = []any{record}
	}
	for _, event := range []string{"PreToolUse", "PostToolUse"} {
		events[event] = []any{map[string]any{"matcher": "*", "hooks": []any{record}}}
	}
	h.writeHooks(map[string]any{"deck-status": events})
	return h
}

func (h *harness) writeHooks(named any) {
	h.t.Helper()
	encoded, err := json.Marshal(named)
	if err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.added, ".agents", "hooks.json"), encoded, 0o600); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) getenv(extra map[string]string) func(string) string {
	return func(key string) string {
		if value, ok := extra[key]; ok {
			return value
		}
		if key == "HOME" {
			return h.home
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

// play runs the fixture in commands mode, with the hooks directory added, over
// the given pane lines.
func (h *harness) play(args []string, env map[string]string, lines ...string) outcome {
	h.t.Helper()
	merged := map[string]string{commandsEnvironment: "1"}
	for key, value := range env {
		merged[key] = value
	}
	got := h.run(append([]string{"--add-dir", h.added}, args...), strings.Join(lines, "\n")+"\n", merged)
	if got.code != 0 {
		h.t.Fatalf("exit %d: %s%s", got.code, got.stdout, got.stderr)
	}
	return got
}

// payloads returns the hook payloads recorded so far and forgets them.
func (h *harness) payloads() []map[string]any {
	h.t.Helper()
	data, err := os.ReadFile(h.payloadFile)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		h.t.Fatal(err)
	}
	if err := os.Remove(h.payloadFile); err != nil {
		h.t.Fatal(err)
	}
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var payload map[string]any
		if err := json.Unmarshal([]byte(line), &payload); err != nil {
			h.t.Fatalf("payload %q: %v", line, err)
		}
		out = append(out, payload)
	}
	return out
}

func events(payloads []map[string]any) []string {
	var out []string
	for _, payload := range payloads {
		event, _ := payload["hookEventName"].(string)
		out = append(out, event)
	}
	return out
}

func conversationID(t *testing.T, payload map[string]any) string {
	t.Helper()
	id, _ := payload["conversationId"].(string)
	if !uuidPattern.MatchString(id) || payload["rootConversationId"] != id {
		t.Fatalf("conversationId %q, root %v", id, payload["rootConversationId"])
	}
	return id
}

func (h *harness) transcript(id string) string {
	h.t.Helper()
	path := filepath.Join(h.home, ".gemini", "antigravity-cli", "brain", id, ".system_generated", "logs", "transcript_full.jsonl")
	data, err := os.ReadFile(path)
	if err != nil {
		h.t.Fatal(err)
	}
	return string(data)
}

func (h *harness) brains() []string {
	h.t.Helper()
	entries, err := os.ReadDir(filepath.Join(h.home, ".gemini", "antigravity-cli", "brain"))
	if err != nil && !os.IsNotExist(err) {
		h.t.Fatal(err)
	}
	var out []string
	for _, entry := range entries {
		out = append(out, entry.Name())
	}
	return out
}

var turnEvents = []string{"PreInvocation", "PostInvocation", "Stop"}

var firstTurnEvents = append([]string{"SessionStart"}, turnEvents...)

func TestConversationIDIsMintedAtTheFirstPrompt(t *testing.T) {
	h := newHarness(t)
	quiet := h.play(nil, nil, "/quit")
	if got := h.payloads(); got != nil {
		t.Fatalf("a launch fired %v", events(got))
	}
	if len(h.brains()) != 0 || !strings.Contains(quiet.stdout, "conversation-id: none") || strings.Contains(quiet.stdout, "agy --conversation=") {
		t.Fatalf("a launch without a prompt made a conversation: %v\n%s", h.brains(), quiet.stdout)
	}

	got := h.play(nil, nil, "Reply with exactly: pong", "again", "/quit")
	payloads := h.payloads()
	if want := append(slices.Clone(firstTurnEvents), turnEvents...); !slices.Equal(events(payloads), want) {
		t.Fatalf("events %v, want %v", events(payloads), want)
	}
	id := conversationID(t, payloads[0])
	for _, payload := range payloads {
		if payload["conversationId"] != id || payload["cwd"] != h.cwd {
			t.Fatalf("payload %v, want id %s", payload, id)
		}
	}
	if !slices.Equal(h.brains(), []string{id}) || !strings.Contains(got.stdout, "agy --conversation="+id) {
		t.Fatalf("brains %v\n%s", h.brains(), got.stdout)
	}
	transcript := h.transcript(id)
	var steps []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(transcript), "\n") {
		var step map[string]any
		if err := json.Unmarshal([]byte(line), &step); err != nil {
			t.Fatal(err)
		}
		steps = append(steps, step)
	}
	if len(steps) != 4 || steps[3]["step_index"] != 3.0 || steps[3]["type"] != "PLANNER_RESPONSE" || steps[3]["content"] != "fake-agy reply to: again" {
		t.Fatalf("transcript:\n%s", transcript)
	}
	typed, _ := steps[0]["content"].(string)
	if steps[0]["source"] != "USER_EXPLICIT" || !strings.HasPrefix(typed, "<USER_REQUEST>\nReply with exactly: pong\n</USER_REQUEST>\n<ADDITIONAL_METADATA>") {
		t.Fatalf("user step %v", steps[0])
	}
}

func TestConversationFlagResumesASavedConversation(t *testing.T) {
	h := newHarness(t)
	h.play([]string{"-i", "first"}, nil, "/quit")
	id := conversationID(t, h.payloads()[0])

	for _, args := range [][]string{{"--conversation=" + id}, {"--conversation", id}} {
		got := h.play(args, nil, "more", "/quit")
		payloads := h.payloads()
		if !slices.Equal(events(payloads), turnEvents) || payloads[0]["conversationId"] != id {
			t.Fatalf("%v: a resume sent %v %v, want no SessionStart and id %s", args, events(payloads), payloads, id)
		}
		if !strings.Contains(got.stdout, "conversation: resume") {
			t.Fatalf("%v: not resumed:\n%s", args, got.stdout)
		}
	}
	if transcript := h.transcript(id); strings.Count(transcript, "\n") != 6 || !strings.Contains(transcript, `"step_index":5`) {
		t.Fatalf("the resumes did not append:\n%s", transcript)
	}
}

func TestBadConversationIDSilentlyOpensAnEmptyConversation(t *testing.T) {
	for _, bad := range []string{unknownID, "not-an-id"} {
		h := newHarness(t)
		got := h.play([]string{"--conversation=" + bad}, nil, "hello", "/quit")
		if got.stderr != "" || strings.Contains(strings.ToLower(got.stdout), "not found") {
			t.Fatalf("%s: agy says nothing about a bad id: %q %q", bad, got.stdout, got.stderr)
		}
		payloads := h.payloads()
		if !slices.Equal(events(payloads), firstTurnEvents) {
			t.Fatalf("%s: events %v", bad, events(payloads))
		}
		if id := conversationID(t, payloads[0]); id == bad || strings.Count(h.transcript(id), "\n") != 2 {
			t.Fatalf("%s: not an empty new conversation: %s", bad, id)
		}
	}
}

func TestClearGivesANewIDAtTheNextPrompt(t *testing.T) {
	h := newHarness(t)
	h.play([]string{"-i", "first"}, nil, "/clear", "/quit")
	payloads := h.payloads()
	if !slices.Equal(events(payloads), firstTurnEvents) || len(h.brains()) != 1 {
		t.Fatalf("/clear fired a hook or minted an id: %v %v", events(payloads), h.brains())
	}
	first := conversationID(t, payloads[0])

	h.play([]string{"--conversation=" + first}, nil, "/clear", "second", "/quit")
	payloads = h.payloads()
	if !slices.Equal(events(payloads), firstTurnEvents) {
		t.Fatalf("events after /clear %v", events(payloads))
	}
	if id := conversationID(t, payloads[0]); id == first {
		t.Fatalf("/clear kept the id %s", id)
	}
}

func TestEscSendsNoStop(t *testing.T) {
	held := `{"command":"prompt","text":"long","hold":true}`
	cases := map[string]struct {
		lines []string
		want  []string
	}{
		"turn":   {[]string{held}, []string{"SessionStart", "PreInvocation"}},
		"dialog": {[]string{held, `{"command":"dialog","kind":"permission"}`}, []string{"SessionStart", "PreInvocation", "PreToolUse"}},
	}
	for name, tc := range cases {
		h := newHarness(t)
		h.play(nil, nil, append(tc.lines, `{"command":"esc"}`, "/quit")...)
		if got := events(h.payloads()); !slices.Equal(got, tc.want) {
			t.Errorf("%s: events %v, want %v", name, got, tc.want)
		}
		for _, command := range []string{`{"command":"stop"}`, `{"command":"approve"}`} {
			if got := h.run(nil, strings.Join(append(tc.lines, `{"command":"esc"}`, command), "\n"), map[string]string{commandsEnvironment: "1"}); got.code != 2 {
				t.Errorf("%s: %s after esc exited %d", name, command, got.code)
			}
		}
	}
}

func TestTrustDialogComesBeforeAnyHook(t *testing.T) {
	trusting := map[string]string{trustEnvironment: "1"}

	h := newHarness(t)
	got := h.play([]string{"-i", "go"}, trusting, "typed on the dialog", "/clear")
	if payloads := h.payloads(); payloads != nil || len(h.brains()) != 0 {
		t.Fatalf("an unanswered trust dialog fired %v", events(payloads))
	}
	if !strings.Contains(got.stdout, trustQuestion) || strings.Contains(got.stdout, "hook fired") {
		t.Fatalf("trust dialog:\n%s", got.stdout)
	}

	for _, answer := range []string{"", `{"command":"trust"}`} {
		got = h.play([]string{"-i", "go"}, trusting, answer, "/quit")
		if events := events(h.payloads()); !slices.Equal(events, firstTurnEvents) {
			t.Fatalf("answer %q: events %v", answer, events)
		}
		if strings.Index(got.stdout, trustQuestion) > strings.Index(got.stdout, "hook fired") {
			t.Fatalf("answer %q: a hook fired before the trust dialog:\n%s", answer, got.stdout)
		}
	}

	h.play([]string{"-i", "go"}, trusting, "/exit", "")
	if payloads := h.payloads(); payloads != nil {
		t.Fatalf("leaving the trust dialog fired %v", events(payloads))
	}
	if got := h.run([]string{"-i", "go"}, "", trusting); got.code != 0 || !strings.Contains(got.stdout, trustQuestion) || h.payloads() != nil {
		t.Fatalf("without commands: %d %q", got.code, got.stdout)
	}
}

func TestToolsAndDialogsFireTheToolHooks(t *testing.T) {
	h := newHarness(t)
	h.play(nil, nil,
		`{"command":"prompt","text":"run","hold":true}`,
		`{"command":"tool","text":"ls"}`,
		`{"command":"dialog","kind":"permission"}`, `{"command":"approve"}`,
		`{"command":"dialog","kind":"question","text":"Red or blue?"}`, `{"command":"approve"}`,
		`{"command":"dialog","kind":"permission","quiet":true}`,
		`{"command":"stop"}`, "/quit")
	payloads := h.payloads()
	want := []string{"SessionStart", "PreInvocation", "PreToolUse", "PostToolUse", "PreToolUse", "PostToolUse", "PreToolUse", "PostToolUse", "PostInvocation", "Stop"}
	if !slices.Equal(events(payloads), want) {
		t.Fatalf("events %v, want %v", events(payloads), want)
	}
	for index, name := range map[int]string{2: shellTool, 4: shellTool, 6: questionTool} {
		pre, post := payloads[index], payloads[index+1]
		call, _ := pre["toolCall"].(map[string]any)
		after, _ := post["toolCall"].(map[string]any)
		if call["name"] != name || call["id"] != after["id"] || pre["stepIdx"] != post["stepIdx"] {
			t.Errorf("call %d: %v then %v, want %s", index, pre, post, name)
		}
	}
	if payloads[7]["result"] != "A1: Red" {
		t.Errorf("answered question result %v", payloads[7]["result"])
	}
}

func TestADialogBeforeAnApproveFiresNothingAfterPreToolUse(t *testing.T) {
	h := newHarness(t)
	h.play(nil, nil, `{"command":"prompt","text":"run","hold":true}`, `{"command":"dialog","kind":"permission"}`, "/quit")
	if got, want := events(h.payloads()), []string{"SessionStart", "PreInvocation", "PreToolUse"}; !slices.Equal(got, want) {
		t.Fatalf("events %v, want %v", got, want)
	}
}

func TestHookOutputMustBeAJSONObject(t *testing.T) {
	cases := map[string]string{
		"printf '{}'":                       "hook fired: Stop",
		"cat >/dev/null":                    `rejected, not a JSON object: Stop: ""`,
		"echo ok":                           `rejected, not a JSON object: Stop: "ok\n"`,
		"echo '[]'":                         "rejected, not a JSON object: Stop",
		"echo null":                         "rejected, not a JSON object: Stop",
		"echo '{} {}'":                      "rejected, not a JSON object: Stop",
		"echo '{}'; exit 3":                 "hook failed: Stop",
		"sleep 5":                           "hook failed: Stop",
		`printf '{"decision":"%s"}' allow`: "hook fired: Stop",
	}
	for script, want := range cases {
		h := newHarness(t)
		h.writeHooks(map[string]any{"x": map[string]any{"Stop": []any{map[string]any{"type": "command", "command": script, "timeout": 1}}}})
		if got := h.play(nil, nil, "hi", "/quit"); !strings.Contains(got.stdout, want) {
			t.Errorf("%s: output lacks %q:\n%s", script, want, got.stdout)
		}
	}
}

// Hooks are synchronous: what one wrote is there before the next runs.
func TestHooksRunSynchronouslyInNameOrder(t *testing.T) {
	h := newHarness(t)
	order := filepath.Join(h.cwd, "order")
	entry := func(word string, delay string) []any {
		return []any{map[string]any{"type": "command", "command": "sleep " + delay + "; echo " + word + " >> '" + order + "'; echo '{}'"}}
	}
	h.writeHooks(map[string]any{
		"b": map[string]any{"PreInvocation": entry("second", "0")},
		"a": map[string]any{"PreInvocation": entry("first", "0.2")},
		"c": map[string]any{"Stop": entry("third", "0")},
	})
	h.play(nil, nil, "hi", "/quit")
	data, err := os.ReadFile(order)
	if err != nil || string(data) != "first\nsecond\nthird\n" {
		t.Fatalf("order %q %v", data, err)
	}
}

func TestOnlyWellFormedMatchingEntriesRun(t *testing.T) {
	entry := map[string]any{"type": "command", "command": "echo '{}'"}
	group := func(matcher string) []any { return []any{map[string]any{"matcher": matcher, "hooks": []any{entry}}} }
	h := newHarness(t)
	runner := hookRunner{dirs: []string{h.added, t.TempDir()}, cwd: h.cwd}
	for name, tc := range map[string]struct {
		event string
		value any
		want  int
	}{
		"star":                {"PostToolUse", group("*"), 1},
		"tool name":           {"PreToolUse", group(shellTool), 1},
		"other tool":          {"PreToolUse", group(questionTool), 0},
		"ungrouped tool hook": {"PostToolUse", []any{entry}, 0},
		"grouped turn hook":   {"Stop", group("*"), 0},
		"not a list":          {"Stop", "x", 0},
		"not a tool list":     {"PreToolUse", "x", 0},
		"not a command":       {"Stop", []any{map[string]any{"type": "http", "command": "x"}}, 0},
	} {
		h.writeHooks(map[string]any{"x": map[string]any{tc.event: tc.value}})
		if got := runner.entries(tc.event, shellTool); len(got) != tc.want {
			t.Errorf("%s: %d entries, want %d", name, len(got), tc.want)
		}
	}
	if err := os.WriteFile(filepath.Join(h.added, ".agents", "hooks.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := runner.entries("Stop", ""); got != nil {
		t.Errorf("a file that is not JSON registered %v", got)
	}
	h.writeHooks(map[string]any{})
	if got := h.play(nil, nil, "hi", "/quit"); strings.Contains(got.stdout, "hook ") {
		t.Errorf("no hooks registered:\n%s", got.stdout)
	}
}

func TestArgvRules(t *testing.T) {
	h := newHarness(t)
	accepted := []string{"--mode", "plan", "--settings", `{"agentMode":"","toolPermission":"request-review"}`, "--dangerously-skip-permissions", "-i", "a=b"}
	got := h.run(accepted, "", nil)
	if got.code != 0 || !strings.Contains(got.stdout, `"a=b"`) || !strings.Contains(got.stdout, "conversation: new") {
		t.Fatalf("accepted argv: %d %q %q", got.code, got.stdout, got.stderr)
	}
	for _, mode := range []string{"--mode=accept-edits", "--mode=auto", "--prompt-interactive=hi"} {
		if got := h.run([]string{mode}, "", nil); got.code != 0 {
			t.Errorf("%s: %d %q", mode, got.code, got.stderr)
		}
	}
	for _, rejected := range [][]string{
		{"--mode=ask"}, {"--nope"}, {"stray"}, {"--conversation"}, {"--settings=nope"}, {`--settings={"hooks":{}}`},
	} {
		if got := h.run(rejected, "", nil); got.code != 1 || got.stderr == "" || got.stdout != "" {
			t.Errorf("%v: %d %q %q", rejected, got.code, got.stdout, got.stderr)
		}
	}
	for _, flag := range []string{"--help", "-h"} {
		if got := h.run([]string{flag}, "", nil); got.code != 0 || got.stdout != helpText {
			t.Errorf("%s: %d %q", flag, got.code, got.stdout)
		}
	}
}

func TestExitCodesAndFixtureFaults(t *testing.T) {
	h := newHarness(t)
	for value, want := range map[string]int{"7": 7, "x": 2, "-1": 2, "126": 2} {
		if got := h.run(nil, "", map[string]string{exitCodeEnvironment: value}); got.code != want {
			t.Errorf("%s=%q exited %d, want %d", exitCodeEnvironment, value, got.code, want)
		}
	}
	if got := h.run(nil, "", map[string]string{"HOME": ""}); got.code != 2 || !strings.Contains(got.stderr, "HOME") {
		t.Errorf("no HOME: %d %q", got.code, got.stderr)
	}
	var stderr bytes.Buffer
	if code := runWithIO(nil, strings.NewReader(""), io.Discard, &stderr, h.getenv(nil), func() (string, error) { return "", os.ErrNotExist }, nil); code != 2 {
		t.Errorf("unresolvable cwd exited %d", code)
	}
	commands := map[string]string{commandsEnvironment: "1"}
	for _, lines := range []string{
		`{"command":"nope"}`, `{"command":"stop"}`, `{"command":"tool"}`, `{"command":"approve"}`, `{"command":"trust"}`,
		`{"command":"dialog","kind":"nope"}`, `{"command":"dialog","kind":"permission"}`,
	} {
		if got := h.run(nil, lines+"\n", commands); got.code != 2 {
			t.Errorf("%s exited %d", lines, got.code)
		}
	}
	// A transcript that cannot be written is a fixture fault.
	if err := os.WriteFile(h.home, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := h.run([]string{"-i", "go"}, "", nil); got.code != 2 {
		t.Errorf("unwritable HOME exited %d: %q", got.code, got.stderr)
	}
}

func TestAMultiLinePasteIsOnePrompt(t *testing.T) {
	h := newHarness(t)
	got := h.play(nil, nil, "\x1b[?997;1n"+pasteStartMarker+"Line one", "line two"+pasteEndMarker, "", "/quit")
	payloads := h.payloads()
	if !slices.Equal(events(payloads), firstTurnEvents) || payloads[0]["lastUserInput"] != "Line one\nline two" {
		t.Fatalf("payloads %v", payloads)
	}
	if !strings.HasPrefix(got.stdout, esc+"[?2004h") {
		t.Errorf("bracketed paste is not asked for:\n%q", got.stdout)
	}
}

func TestScreenDrawsEachState(t *testing.T) {
	held := `{"command":"prompt","text":"one\ntwo","hold":true}`
	cases := map[string]struct {
		args  []string
		env   map[string]string
		lines []string
		last  []string
		lacks []string
	}{
		"idle":       {last: []string{"\n>\n", idleHint, modelLabel}, lacks: []string{cancelHint}},
		"plan":       {args: []string{"--mode=plan"}, last: []string{"> Plan mode: research & plan only", "plan · " + modelLabel}},
		"edits":      {args: []string{"--mode=accept-edits"}, last: []string{"> Accept-edits mode", "accept-edits · " + modelLabel}},
		"running":    {lines: []string{held}, last: []string{"> one\n  two\n", workingLine, cancelHint}, lacks: []string{idleHint}},
		"permission": {lines: []string{held, `{"command":"dialog","kind":"permission"}`}, last: []string{"Requesting permission for:", "Navigate", cancelHint, "1 needs you"}},
		"question":   {lines: []string{held, `{"command":"dialog","kind":"question"}`}, last: []string{"Question 1/1: " + defaultQuestion, "esc Skip", cancelHint, "1 needs you"}},
		"quiet":      {lines: []string{`{"command":"dialog","kind":"question","quiet":true}`}, last: []string{"Question 1/1:"}},
		"cancelled":  {lines: []string{held, `{"command":"esc"}`}, last: []string{interruptedLine, idleHint}, lacks: []string{cancelHint}},
		"cleared":    {lines: []string{held, "/clear"}, last: []string{idleHint, "Antigravity CLI"}, lacks: []string{"> one"}},
		"stopped":    {lines: []string{held, `{"command":"stop"}`}, last: []string{"fake reply", idleHint}, lacks: []string{cancelHint}},
		"trust":      {env: map[string]string{trustEnvironment: "1"}, lines: []string{"ignored"}, last: []string{trustQuestion, "enter Confirm"}, lacks: []string{idleHint, cancelHint, "Antigravity CLI 1.6.1"}},
		"trusted":    {env: map[string]string{trustEnvironment: "1"}, lines: []string{""}, last: []string{idleHint}, lacks: []string{trustQuestion}},
	}
	for name, tc := range cases {
		h := newHarness(t)
		env := map[string]string{screenEnvironment: "1"}
		for key, value := range tc.env {
			env[key] = value
		}
		got := h.play(tc.args, env, tc.lines...)
		frame := lastFrame(got.stdout)
		for _, want := range tc.last {
			if !strings.Contains(frame, want) {
				t.Errorf("%s: last frame lacks %q:\n%s", name, want, frame)
			}
		}
		for _, unwanted := range tc.lacks {
			if strings.Contains(frame, unwanted) {
				t.Errorf("%s: last frame has %q:\n%s", name, unwanted, frame)
			}
		}
		// The alternate screen is left again during startup, with no mouse mode.
		if strings.Index(got.stdout, esc+"[?1049l") < strings.Index(got.stdout, esc+"[?1049h") || strings.Contains(got.stdout, esc+"[?100") {
			t.Errorf("%s: start sequence:\n%q", name, got.stdout[:80])
		}
	}
}

// lastFrame is the visible text of the last redraw, one line per row.
func lastFrame(output string) string {
	frames := strings.Split(output, esc+"[?25l")
	frame := frames[len(frames)-1]
	frame, _, _ = strings.Cut(frame, esc+"[?25h")
	frame = strings.ReplaceAll(frame, esc+"[K", "")
	frame = strings.ReplaceAll(frame, "\r\n"+esc+"[J", "")
	rows := strings.Split(frame, esc+"[")
	for i, row := range rows {
		_, rows[i], _ = strings.Cut(row, "H")
	}
	return strings.Join(rows, "\n") + "\n"
}

func TestScreenKeepsTheTailAtThePaneHeight(t *testing.T) {
	var out bytes.Buffer
	s := newScreen(&out, "/work", "")
	s.add(strings.Repeat("x", 100))
	for range 30 {
		s.add("filler")
	}
	frame := lastFrame(out.String())
	if got := strings.Count(frame, "\n"); got != 25 || strings.Contains(frame, "Antigravity") || !strings.Contains(frame, idleHint) {
		t.Errorf("an 80x24 frame has the tail:\n%d %s", got, frame)
	}
	s.set(stateIdle, "", "a\nb")
	if frame := lastFrame(out.String()); strings.Contains(frame, idleHint) || !strings.Contains(frame, "> a\n  b\n") {
		t.Errorf("draft:\n%s", frame)
	}
	if got := wrapText(strings.Repeat("y", 100), 80); len(got) != 2 {
		t.Errorf("wrap %v", got)
	}
	if _, err := s.Write([]byte("part")); err != nil || s.partial != "part" {
		t.Errorf("partial %q %v", s.partial, err)
	}
	s.stop()
	before := out.Len()
	s.stop()
	s.redraw()
	if out.Len() != before {
		t.Error("a stopped screen drew")
	}
}

func TestSignalsRedrawAndShutDown(t *testing.T) {
	var registered []os.Signal
	slots := map[os.Signal]chan<- os.Signal{}
	merged := collectSignals(func(slot chan<- os.Signal, sigs ...os.Signal) {
		registered = append(registered, sigs...)
		slots[sigs[0]] = slot
	})
	if !slices.Equal(registered, []os.Signal{syscall.SIGINT, syscall.SIGWINCH}) {
		t.Fatalf("registered %v", registered)
	}
	slots[syscall.SIGWINCH] <- syscall.SIGWINCH
	if got := <-merged; got != syscall.SIGWINCH {
		t.Fatalf("merged %v", got)
	}

	h := newHarness(t)
	reader, writer := io.Pipe()
	defer func() { _ = writer.Close() }()
	signals := make(chan os.Signal)
	var stdout bytes.Buffer
	done := make(chan int, 1)
	env := map[string]string{commandsEnvironment: "1", screenEnvironment: "1", "DECK_HOME": h.home}
	go func() {
		done <- runWithIO(nil, reader, &stdout, io.Discard, h.getenv(env), func() (string, error) { return h.cwd, nil }, signals)
	}()
	signals <- syscall.SIGWINCH
	signals <- syscall.SIGINT
	if code := <-done; code != 0 {
		t.Fatalf("exit %d", code)
	}
	sizes, err := os.ReadFile(filepath.Join(h.home, "log", sizesLogName))
	if err != nil || string(sizes) != "80x24\n80x24\n" {
		t.Fatalf("sizes %q %v", sizes, err)
	}
}
