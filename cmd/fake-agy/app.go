package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// app is one running fake agy: its conversation, its hooks and the pane.
type app struct {
	opts   options
	conv   *conversation
	cwd    string
	out    io.Writer
	errOut io.Writer
	hooks  hookRunner
	// screen is the rendered TUI, nil unless FAKE_AGY_SCREEN=1.
	screen *screen
	// recordSize logs the pane's size.
	recordSize func()
	// trusting is set while the folder-trust dialog waits for its answer.
	trusting   bool
	lastPrompt string
	// turns counts the turns that ended.
	turns int
	// turnOpen is a turn the agent has not finished.
	turnOpen bool
	// call is the tool call a dialog waits on, nil otherwise.
	call  *toolCall
	calls int
	ended bool
}

// toolCall is one tool use, as the tool hooks describe it.
type toolCall struct {
	name string
	args map[string]any
	id   int
	step int
}

var (
	errNoTurn   = errors.New("no turn is in progress")
	errNoDialog = errors.New("no dialog is open")
)

const modelName = "gemini-4-hydrogen-high"

// payload is the part every hook payload shares.
func (a *app) payload(event string) map[string]any {
	return map[string]any{
		"artifactDirectoryPath": a.conv.artifactDir(), "conversationId": a.conv.id, "cwd": a.cwd,
		"hookEventName": event, "lastUserInput": a.lastPrompt, "modelName": modelName,
		"rootConversationId": a.conv.id, "transcriptPath": a.conv.transcriptPath(),
		"workspacePaths": append([]string{a.cwd}, a.opts.addDirs...),
	}
}

// fire runs the hooks of one event with the captured payload shape, one after
// another, and reports each outcome in the pane. A failing or rejected hook
// never stops the fixture.
func (a *app) fire(event, tool string, fields map[string]any) {
	entries := a.hooks.entries(event, tool)
	if len(entries) == 0 {
		return
	}
	payload := a.payload(event)
	for key, value := range fields {
		payload[key] = value
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		sayf(a.errOut, "fake-agy: encode %s payload: %v\n", event, err)
		return
	}
	for _, entry := range entries {
		a.report(event, a.hooks.run(entry, encoded))
	}
}

// report prints what a hook did: agy takes only a JSON object from it.
func (a *app) report(event string, result hookResult) {
	switch {
	case result.failed:
		sayf(a.out, "fake-agy hook failed: %s\n", event)
	case !result.accepted():
		sayf(a.out, "fake-agy hook output rejected, not a JSON object: %s: %q\n", event, result.output)
	default:
		sayf(a.out, "fake-agy hook fired: %s\n", event)
	}
}

// showTrust draws the folder-trust dialog, which comes before anything runs.
func (a *app) showTrust() {
	if a.screen != nil {
		a.screen.set(stateTrust, "", "")
		return
	}
	sayf(a.out, "Accessing workspace:\n\n%s\n\n%s\n", a.cwd, trustQuestion)
}

// trust answers the trust dialog with yes; the -i prompt then runs.
func (a *app) trust() error {
	if !a.trusting {
		return errNoDialog
	}
	a.trusting = false
	a.show(func(s *screen) { s.set(stateIdle, "", "") })
	sayln(a.out, "fake-agy folder trusted")
	return a.initialPrompt()
}

// initialPrompt plays the -i value, if any.
func (a *app) initialPrompt() error {
	if a.opts.prompt == "" {
		return nil
	}
	return a.prompt(a.opts.prompt, false)
}

// prompt opens a turn. The first prompt of a conversation mints its id and
// fires SessionStart; a resumed one sends no SessionStart. A held prompt leaves
// the turn open until a "stop".
func (a *app) prompt(text string, hold bool) error {
	first := a.conv.begin()
	a.lastPrompt, a.turnOpen, a.call = text, true, nil
	a.show(func(s *screen) {
		s.add(userLines(text)...)
		s.set(stateRunning, "", "")
	})
	if err := a.conv.recordPrompt(text); err != nil {
		return err
	}
	if first {
		sayf(a.out, "fake-agy conversation-id: %s\n", a.conv.id)
		a.fire("SessionStart", "", nil)
	}
	a.fire("PreInvocation", "", a.invocation())
	if hold {
		return nil
	}
	return a.stop()
}

func (a *app) invocation() map[string]any {
	return map[string]any{"initialNumSteps": a.conv.steps, "invocationNum": 0}
}

// replyPrefix starts every reply; the rest is the prompt it answers.
const replyPrefix = "fake-agy reply to: "

// stop ends the turn: the reply is recorded, then PostInvocation and Stop fire.
func (a *app) stop() error {
	if !a.turnOpen {
		return errNoTurn
	}
	a.turnOpen, a.call = false, nil
	a.show(func(s *screen) {
		s.add("", "  fake reply")
		s.set(stateIdle, "", "")
	})
	if err := a.conv.record("MODEL", "PLANNER_RESPONSE", map[string]any{"content": replyPrefix + a.lastPrompt}); err != nil {
		return err
	}
	a.fire("PostInvocation", "", a.invocation())
	a.fire("Stop", "", map[string]any{
		"continuationActive": false, "error": "", "executionNum": a.turns,
		"fullyIdle": true, "terminationReason": "NO_TOOL_CALL",
	})
	a.turns++
	return nil
}

const (
	shellTool    = "run_command"
	questionTool = "ask_question"
)

func shellArgs(command string) map[string]any {
	if command == "" {
		command = "touch zz.txt"
	}
	return map[string]any{"BypassSandbox": false, "CommandLine": command, "WaitMsBeforeAsync": 5000, "toolSummary": "Run " + command}
}

const defaultQuestion = "Red or blue?"

func questionArgs(question string) map[string]any {
	if question == "" {
		question = defaultQuestion
	}
	return map[string]any{"questions": []any{map[string]any{
		"is_multi_select": false, "options": []any{"Red", "Blue"}, "question": question,
	}}}
}

// startCall records a tool-call response, which has no content, and fires its
// PreToolUse.
func (a *app) startCall(name string, args map[string]any) (*toolCall, error) {
	a.calls++
	call := &toolCall{name: name, args: args, id: a.calls, step: a.conv.steps}
	err := a.conv.record("MODEL", "PLANNER_RESPONSE", map[string]any{
		"tool_calls": []any{map[string]any{"name": name, "args": args}},
	})
	if err != nil {
		return nil, err
	}
	a.fire("PreToolUse", name, call.fields())
	return call, nil
}

func (c *toolCall) fields() map[string]any {
	return map[string]any{
		"stepIdx":  c.step,
		"toolCall": map[string]any{"args": c.args, "id": fmt.Sprintf("call_fake_%d", c.id), "name": c.name},
	}
}

// finishCall fires PostToolUse for a call that ran or was answered.
func (a *app) finishCall(call *toolCall, result string) {
	fields := call.fields()
	fields["error"], fields["result"] = "", result
	a.fire("PostToolUse", call.name, fields)
}

// tool runs a tool that needs no approval. The turn stays open.
func (a *app) tool(command string) error {
	if !a.turnOpen {
		return errNoTurn
	}
	call, err := a.startCall(shellTool, shellArgs(command))
	if err != nil {
		return err
	}
	a.show(func(s *screen) { s.add("", "● Ran 1 command ("+command+")") })
	a.finishCall(call, "Command exited with code 0.\n\nNo output from the command.")
	return nil
}

// dialogKinds are the two dialogs: the tool that opens each, its arguments and
// the state the pane takes.
var dialogKinds = map[string]struct {
	tool  string
	args  func(string) map[string]any
	state screenState
}{
	"permission": {shellTool, shellArgs, statePermission},
	"question":   {questionTool, questionArgs, stateQuestion},
}

// dialog fires PreToolUse and then shows a permission or question dialog, of
// which no hook says anything until it is answered. A quiet dialog only draws,
// with or without a turn.
func (a *app) dialog(kind, detail string, quiet bool) error {
	found, known := dialogKinds[kind]
	if !known {
		return fmt.Errorf("unknown dialog kind %q", kind)
	}
	if !quiet {
		if !a.turnOpen {
			return errNoTurn
		}
		call, err := a.startCall(found.tool, found.args(detail))
		if err != nil {
			return err
		}
		a.call = call
	}
	a.show(func(s *screen) { s.set(found.state, detail, "") })
	return nil
}

// approve answers the open dialog: PostToolUse fires and the turn goes on.
func (a *app) approve() error {
	if a.call == nil {
		return errNoDialog
	}
	call, result := a.call, "Command exited with code 0.\n\nNo output from the command."
	if call.name == questionTool {
		result = "A1: Red"
	}
	a.call = nil
	a.show(func(s *screen) { s.set(stateRunning, "", "") })
	a.finishCall(call, result)
	return nil
}

// cancel is Esc: the turn or dialog closes and no hook fires, not even Stop.
func (a *app) cancel() {
	open := a.turnOpen
	a.turnOpen, a.call = false, nil
	a.show(func(s *screen) {
		if open {
			s.add("", interruptedLine)
		}
		s.set(stateIdle, "", "")
	})
}

// clear is /clear: no hook fires, and the next prompt starts a new conversation.
func (a *app) clear() {
	a.conv.renew()
	a.turnOpen, a.call, a.lastPrompt = false, nil, ""
	a.show(func(s *screen) {
		s.lines = header(a.cwd)
		s.set(stateIdle, "", "")
	})
	sayln(a.out, "fake-agy conversation cleared")
}

// shutdown is /quit or a Ctrl-C: no hook fires, and a conversation that has an
// id is named in the resume hint, once.
func (a *app) shutdown() {
	if a.ended {
		return
	}
	a.ended = true
	if a.screen != nil {
		a.screen.stop()
	}
	if a.conv.id != "" {
		sayf(a.hintOut(), "Resume with -c (or command below):\r\nagy --conversation=%s\r\n", a.conv.id)
	}
}

// hintOut is the raw terminal: the stopped screen draws nothing more.
func (a *app) hintOut() io.Writer {
	if a.screen != nil {
		return a.screen.out
	}
	return a.out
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
	out := []string{ruleMark, "> " + lines[0]}
	for _, line := range lines[1:] {
		out = append(out, "  "+line)
	}
	return out
}
