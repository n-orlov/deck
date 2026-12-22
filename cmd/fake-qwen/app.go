package main

import (
	"errors"
	"fmt"
	"io"
	"strings"
)

// app is one running fake Qwen: its conversation, its hooks and the pane.
type app struct {
	opts   options
	sess   *session
	out    io.Writer
	errOut io.Writer
	hooks  hookRunner
	// screen is the rendered TUI, nil unless FAKE_QWEN_SCREEN=1.
	screen *screen
	// recordSize logs the pane's size.
	recordSize func()
	// prompts counts the prompts taken; promptID names the latest one.
	prompts    int
	promptID   string
	lastPrompt string
	// turnOpen is a turn the agent has not finished.
	turnOpen bool
	// call is the tool call of the current turn, nil before the first.
	call *toolCall
	// asking is set while a dialog that fired hooks waits for its answer.
	asking bool
	calls  int
	ended  bool
}

// toolCall is one tool use, as the tool hooks describe it.
type toolCall struct {
	name  string
	input map[string]any
	id    int
}

var (
	errNoTurn   = errors.New("no turn is in progress")
	errNoDialog = errors.New("no dialog is open")
)

func (a *app) model() string {
	if a.opts.model != "" {
		return a.opts.model
	}
	return "fake-model"
}

// fire runs the hooks of one event with the captured payload shape and reports
// the outcome in the pane.
func (a *app) fire(event string, fields map[string]any) {
	payload := a.sess.payload(event, a.opts.approvalMode)
	for key, value := range fields {
		payload[key] = value
	}
	ran, failed, stdout := a.hooks.fire(event, payload)
	if failed > 0 {
		sayf(a.out, "fake-qwen hook failed: %s\n", event)
		return
	}
	if ran > 0 {
		sayf(a.out, "fake-qwen hook fired: %s\n", event)
	}
	if stdout != "" {
		sayf(a.out, "fake-qwen hook stdout: %s\n", stdout)
	}
}

// notify fires Notification. Only a permission prompt belongs to a prompt id.
func (a *app) notify(kind, title, message string) {
	fields := map[string]any{"message": message, "notification_type": kind, "title": title}
	if kind == "permission_prompt" {
		fields["prompt_id"] = a.promptID
	}
	a.fire("Notification", fields)
}

// idlePrompt is Qwen's idle_prompt, which also fires in the middle of a turn.
func (a *app) idlePrompt() {
	a.notify("idle_prompt", "Waiting for input", "Qwen Code is waiting for your input")
}

// prompt opens a turn: the conversation is saved from here on. A held prompt
// leaves the turn open until a "stop".
func (a *app) prompt(text string, hold bool) error {
	a.prompts++
	a.promptID = fmt.Sprintf("%s########%d", a.sess.id, a.prompts-1)
	a.lastPrompt, a.turnOpen, a.call, a.asking = text, true, nil, false
	a.show(func(s *screen) {
		s.add(userLines(text)...)
		s.set(stateRunning, "", "")
	})
	if err := a.sess.recordPrompt(text); err != nil {
		return err
	}
	a.fire("UserPromptSubmit", map[string]any{"prompt_id": a.promptID, "prompt": text, "submitted_prompt": text})
	if hold {
		return nil
	}
	return a.stop()
}

// replyPrefix starts every reply; the rest is the prompt it answers.
const replyPrefix = "fake-qwen reply to: "

// stop ends the turn: the reply is recorded, then Stop and idle_prompt fire.
func (a *app) stop() error {
	if !a.turnOpen {
		return errNoTurn
	}
	a.turnOpen, a.asking = false, false
	reply := replyPrefix + a.lastPrompt
	a.show(func(s *screen) {
		s.add("", "  "+replyMark+" fake reply")
		s.set(stateIdle, "", "")
	})
	if err := a.sess.recordReply(reply); err != nil {
		return err
	}
	a.fire("Stop", map[string]any{
		"prompt_id": a.promptID, "stop_hook_active": false, "last_assistant_message": reply,
		"background_tasks": []any{}, "crons": []any{},
		"context_usage": 0.01, "context_limit": 1000000, "input_tokens": 10000,
	})
	a.idlePrompt()
	return nil
}

// startCall opens a tool call and fires its PreToolUse.
func (a *app) startCall(name string, input map[string]any) {
	a.calls++
	a.call = &toolCall{name: name, input: input, id: a.calls}
	fields := a.call.fields()
	fields["prompt_id"] = a.promptID
	a.fire("PreToolUse", fields)
}

func (c *toolCall) fields() map[string]any {
	return map[string]any{
		"tool_name": c.name, "tool_input": c.input,
		"tool_use_id": fmt.Sprintf("toolu_fake_%d", c.id), "tool_call_id": fmt.Sprintf("call_fake_%d", c.id),
	}
}

const (
	shellTool    = "run_shell_command"
	questionTool = "ask_user_question"
)

func shellInput(command string) map[string]any {
	if command == "" {
		command = "sleep 6"
	}
	return map[string]any{"command": command, "description": "Run " + command}
}

func questionInput(question string) map[string]any {
	if question == "" {
		question = "Which color do you prefer: red or blue?"
	}
	return map[string]any{"questions": []any{map[string]any{
		"question": question, "header": "Color", "multiSelect": false,
		"options": []any{
			map[string]any{"label": "Red", "description": "You prefer the color red."},
			map[string]any{"label": "Blue", "description": "You prefer the color blue."},
		},
	}}}
}

// tool runs a tool that needs no approval, followed by the mid-turn
// idle_prompt the spike saw right after a PreToolUse. The turn stays open.
func (a *app) tool(command string) error {
	if !a.turnOpen {
		return errNoTurn
	}
	a.startCall(shellTool, shellInput(command))
	a.show(func(s *screen) { s.add("", "  . Shell "+command) })
	a.idlePrompt()
	return nil
}

// dialogKinds are the two dialogs: the tool that opens each, its input and the
// state the pane takes.
var dialogKinds = map[string]struct {
	tool  string
	input func(string) map[string]any
	state screenState
}{
	"permission": {shellTool, shellInput, statePermission},
	"question":   {questionTool, questionInput, stateQuestion},
}

// dialog shows a permission or question dialog and fires its three hooks. A
// quiet dialog only draws, with or without a turn.
func (a *app) dialog(kind, detail string, quiet bool) error {
	found, known := dialogKinds[kind]
	if !known {
		return fmt.Errorf("unknown dialog kind %q", kind)
	}
	if !quiet && !a.turnOpen {
		return errNoTurn
	}
	a.show(func(s *screen) { s.set(found.state, detail, "") })
	if quiet {
		return nil
	}
	a.startCall(found.tool, found.input(detail))
	a.asking = true
	a.fire("PermissionRequest", map[string]any{"prompt_id": a.promptID, "tool_name": found.tool, "tool_input": a.call.input})
	a.notify("permission_prompt", "Permission needed", "Qwen Code needs your permission to use "+found.tool)
	return nil
}

// approve answers the open dialog: PostToolUse fires and the turn goes on.
func (a *app) approve() error {
	if !a.asking {
		return errNoDialog
	}
	a.asking = false
	a.show(func(s *screen) { s.set(stateRunning, "", "") })
	fields := a.call.fields()
	fields["tool_response"] = map[string]any{"llmContent": "Output: (empty)", "returnDisplay": ""}
	fields["duration_ms"] = 1
	a.fire("PostToolUse", fields)
	return nil
}

// cancel is Esc: the turn or dialog closes with no Stop, only idle_prompt. An
// early Esc (no tool yet) puts the prompt back into the composer.
func (a *app) cancel() {
	draft := ""
	if a.turnOpen && a.call == nil {
		draft = a.lastPrompt
	}
	open := a.turnOpen
	a.turnOpen, a.asking = false, false
	a.show(func(s *screen) { s.set(stateIdle, "", draft) })
	if open {
		a.idlePrompt()
	}
}

// fail is an API failure: idle_prompt, then StopFailure.
func (a *app) fail(message string) error {
	if !a.turnOpen {
		return errNoTurn
	}
	if message == "" {
		message = "Connection error. (cause: fetch failed)"
	}
	a.turnOpen, a.asking = false, false
	shown := "[API Error: " + message + "]"
	a.show(func(s *screen) {
		s.add("  ✕ " + shown + " (Press Ctrl+Y to retry)")
		s.set(stateIdle, "", "")
	})
	a.idlePrompt()
	a.fire("StopFailure", map[string]any{
		"prompt_id": a.promptID, "error": "unknown", "error_details": message, "last_assistant_message": shown,
	})
	return nil
}

// clear is /clear: the conversation ends and a new one, with a new id, starts.
func (a *app) clear() error {
	a.fire("SessionEnd", map[string]any{"reason": "clear"})
	if err := a.sess.renew(); err != nil {
		return err
	}
	a.turnOpen, a.asking, a.call = false, false, nil
	a.show(func(s *screen) {
		s.lines = nil
		s.set(stateIdle, "", "")
	})
	sayf(a.out, "fake-qwen session-id: %s\n", a.sess.id)
	a.fire("SessionStart", map[string]any{"source": "clear", "model": a.model(), "prompt_id": a.promptID})
	return nil
}

// shutdown is /quit or a double Ctrl-C: SessionEnd fires, once, and the TUI is
// left.
func (a *app) shutdown() {
	if a.ended {
		return
	}
	a.ended = true
	a.fire("SessionEnd", map[string]any{"reason": "prompt_input_exit"})
	if a.screen != nil {
		a.screen.stop(a.sess.id)
	}
}

// show applies a change to the rendered screen, when there is one.
func (a *app) show(change func(*screen)) {
	if a.screen != nil {
		change(a.screen)
	}
}

// userLines draws a submitted prompt in the transcript.
func userLines(text string) []string {
	lines := strings.Split(text, "\n")
	out := []string{"", "  > " + lines[0]}
	for _, line := range lines[1:] {
		out = append(out, "    "+line)
	}
	return out
}
