// Command fake-codex is a deterministic, black-box test fixture for the Codex CLI.
//
// It intentionally implements only the codex-cli 0.154.0 flags deck needs to
// exercise (SPEC §5, §8.2), in cmd/fake-claude's own idiom: no deck-specific IPC
// or status channel, only terminal output and eventual process exit. Codex's own
// argv shape differs from Claude's in exactly the ways SPEC §5/§8.2 document: no
// id at launch (codex mints its own), `resume <id>` as a positional subcommand
// rather than a `--resume` flag, `-a`/`-s` rather than `--permission-mode`, and
// hooks arriving as repeated `-c hooks.<Event>=…` inline TOML overrides rather
// than a `--settings` JSON blob.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	// exitCodeEnvironment lets a scenario control this fixture's exit status,
	// exactly like fake-claude's own FAKE_CLAUDE_EXIT_CODE.
	exitCodeEnvironment = "FAKE_CODEX_EXIT_CODE"
	// commandsEnvironment enables the pane-side control surface (runCommands
	// below), read from stdin one JSON line at a time, exactly like
	// fake-claude's own FAKE_CLAUDE_COMMANDS.
	commandsEnvironment = "FAKE_CODEX_COMMANDS"
)

// askForApprovalValues is codex-cli 0.154.0's own accepted set for
// `-a`/`--ask-for-approval` (SPEC §5, verified against that release): only
// on-request and never. The older untrusted/on-failure values are gone
// upstream and are not accepted here either.
var askForApprovalValues = map[string]bool{
	"on-request": true,
	"never":      true,
}

// sandboxValues is codex-cli 0.154.0's own accepted set for `-s`/`--sandbox`
// (SPEC §5).
var sandboxValues = map[string]bool{
	"read-only":          true,
	"workspace-write":    true,
	"danger-full-access": true,
}

// dangerouslyBypassHookTrustFlag is the one flag that buys hook trust for the
// whole invocation (SPEC §8.2): without it every inline hook override this
// fixture parses is honoured exactly the way real codex-cli treats an
// untrusted hook -- skipped silently, no warning, no error, no exit code.
const dangerouslyBypassHookTrustFlag = "--dangerously-bypass-hook-trust"

type options struct {
	// resume is set only by the positional `resume <id>` subcommand form
	// (never a --resume flag: codex has none).
	resume string
	// askForApproval and sandbox hold -a/-s's own validated values.
	askForApproval string
	sandbox        string
	// configOverrides is every -c value, in the order given, repeats
	// included -- this fixture never collapses or rejects a repeated key.
	configOverrides []string
	// trustHooks is true only when dangerouslyBypassHookTrustFlag was
	// present in argv.
	trustHooks bool
	message    string
}

func main() {
	code, err := runWithIO(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fake-codex:", err)
		code = 2
	}
	os.Exit(code)
}

// run is the no-stdin, no-stderr convenience form used by tests that don't
// drive the pane-command loop.
func run(args []string, stdout io.Writer, getenv func(string) string) (int, error) {
	return runWithIO(args, strings.NewReader(""), stdout, io.Discard, getenv)
}

// isHelpRequest reports whether args is exactly one --help or -h.
func isHelpRequest(args []string) bool {
	return len(args) == 1 && (args[0] == "--help" || args[0] == "-h")
}

func runWithIO(args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) (int, error) {
	if isHelpRequest(args) {
		say(stdout, helpText)
		return 0, nil
	}

	parsed, err := parse(args)
	if err != nil {
		return 0, err
	}

	encoded, err := json.Marshal(args)
	if err != nil {
		return 0, fmt.Errorf("encode argv: %w", err)
	}

	announceLaunch(stdout, parsed, encoded)

	hooks := hookCommandsFromOverrides(parsed.configOverrides)

	if getenv(commandsEnvironment) == "1" {
		if err := runCommands(stdin, stdout, stderr, hooks, parsed.trustHooks, parsed.resume, resolveCodexHome(getenv), parsed.message); err != nil {
			return 0, err
		}
	} else if err := newCommandRunner(stdout, stderr, hooks, parsed.trustHooks, parsed.resume, resolveCodexHome(getenv)).initialPrompt(parsed.message); err != nil {
		return 0, err
	}

	return configuredExitCode(getenv(exitCodeEnvironment))
}

// announceLaunch prints the startup banner, deliberately small and deterministic
// exactly like fake-claude's own banner/argv record: proof that the fixture
// started and which argv reached it.
func announceLaunch(stdout io.Writer, parsed options, encoded []byte) {
	sayln(stdout, "Fake Codex")
	sayf(stdout, "fake-codex argv: %s\n", encoded)
	if parsed.resume != "" {
		sayf(stdout, "fake-codex resume: %s\n", parsed.resume)
	}
	if parsed.askForApproval != "" {
		sayf(stdout, "fake-codex ask-for-approval: %s\n", parsed.askForApproval)
	}
	if parsed.sandbox != "" {
		sayf(stdout, "fake-codex sandbox: %s\n", parsed.sandbox)
	}
}

// parse implements codex-cli 0.154.0's own argv contract, narrowed to
// exactly what deck launches with (SPEC §5, §8.2):
//
//   - `resume <id>` as a positional subcommand, and only as the very first
//     argument -- codex has no --resume flag at all.
//   - `-a`/`--ask-for-approval <value>`, value restricted to
//     askForApprovalValues.
//   - `-s`/`--sandbox <value>`, value restricted to sandboxValues.
//   - `-c`/`--config <key>=<value>`, repeatable, never deduplicated.
//   - dangerouslyBypassHookTrustFlag, a bare boolean.
//   - `--session-id` and `--full-auto` are explicitly rejected: both are
//     Claude-shaped flags codex-cli 0.154.0 does not have (the older
//     --full-auto is gone upstream, and codex never took a caller-assigned
//     session id to begin with -- SPEC §5).
//
// Anything else starting with '-' is an unknown option and is rejected the
// same way. Remaining positional tokens are joined as the trailing prompt.
func parse(args []string) (options, error) {
	var result options
	var message []string
	for index := 0; index < len(args); index++ {
		argument := args[index]

		if argument == "--" {
			message = append(message, args[index+1:]...) // Everything after `--` is the prompt, even a leading '-'.
			break
		}
		next, handled, err := result.takeKnown(args, index)
		if err != nil {
			return result, err
		}
		if handled {
			index = next
			continue
		}

		if len(argument) > 1 && argument[0] == '-' {
			if err := takeValuedOption(&result, args, index); err != nil {
				return result, err
			}
			index++
			continue
		}

		message = append(message, argument)
	}
	result.message = strings.Join(message, " ")
	return result, nil
}

// takeKnown takes the argument at args[index] when it is the leading `resume`
// subcommand (and the conversation id after it) or the one boolean flag codex
// has, and rejects a Claude-shaped flag codex does not have. handled reports
// that it was taken, and next is the index of the last argument it consumed.
func (o *options) takeKnown(args []string, index int) (next int, handled bool, err error) {
	argument := args[index]
	if index == 0 && argument == "resume" {
		if len(args) == 1 {
			return index, false, errors.New(`"resume" requires a conversation id`)
		}
		o.resume = args[1]
		return 1, true, nil
	}
	if err := rejectedFlag(argument); err != nil {
		return index, false, err
	}
	if argument == dangerouslyBypassHookTrustFlag {
		o.trustHooks = true
		return index, true, nil
	}
	return index, false, nil
}

// takeValuedOption applies the option at args[index] to its value, the
// argument right after it; the caller then skips that value.
func takeValuedOption(result *options, args []string, index int) error {
	following := args[index+1:]
	if len(following) == 0 {
		return fmt.Errorf("option %q requires a value", args[index])
	}
	return applyValuedOption(result, args[index], following[0])
}

// rejectedFlag reports the two Claude-shaped flags codex-cli 0.154.0 does
// not have; nil for any other argument.
func rejectedFlag(argument string) error {
	switch argument {
	case "--session-id":
		return errors.New("--session-id is not a codex-cli flag: codex mints its own conversation id")
	case "--full-auto":
		return errors.New("--full-auto was removed from codex-cli 0.154.0")
	}
	return nil
}

// applyValuedOption records one `<option> <value>` pair into result, or
// rejects an unknown option or a value outside the option's allowed set.
func applyValuedOption(result *options, argument, value string) error {
	switch argument {
	case "-a", "--ask-for-approval":
		if !askForApprovalValues[value] {
			return fmt.Errorf("invalid value for %s: %q", argument, value)
		}
		result.askForApproval = value
	case "-s", "--sandbox":
		if !sandboxValues[value] {
			return fmt.Errorf("invalid value for %s: %q", argument, value)
		}
		result.sandbox = value
	case "-c", "--config":
		result.configOverrides = append(result.configOverrides, value)
	default:
		return fmt.Errorf("unknown option %q", argument)
	}
	return nil
}

// hookOverrideValuePattern matches exactly the -c VALUE shape
// internal/agent/codex.go's own codexHookOverride produces: a single hook
// group containing exactly one hook of type "command" (SPEC §8.2). This
// fixture parses only that shape -- it is not a general TOML parser, and
// has no need to be one.
var hookOverrideValuePattern = regexp.MustCompile(`^\[\{hooks=\[\{type="command",command="((?:[^"\\]|\\.)*)"\}\]\}\]$`)

// parseHookOverride decodes one -c value of the form
// `hooks.<Event>=[{hooks=[{type="command",command="…"}]}]` into the event
// name and the (TOML-unescaped) command string. ok is false for any -c
// value that isn't a hooks.* override in that exact shape -- a config
// override this fixture doesn't otherwise interpret, never an error.
func parseHookOverride(raw string) (event, command string, ok bool) {
	key, value, found := strings.Cut(raw, "=")
	if !found || !strings.HasPrefix(key, "hooks.") {
		return "", "", false
	}
	match := hookOverrideValuePattern.FindStringSubmatch(value)
	if match == nil {
		return "", "", false
	}
	return strings.TrimPrefix(key, "hooks."), codexTOMLUnescapeString(match[1]), true
}

// codexTOMLUnescapeString reverses internal/agent/codex.go's own
// codexTOMLEscapeString: a backslash always escapes exactly the byte that
// follows it (only backslash and double-quote are ever produced by the
// encoder, but this reversal is correct for any escaped byte).
func codexTOMLUnescapeString(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\\' && i+1 < len(s) {
			i++
			b.WriteByte(s[i])
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

// hookCommandsFromOverrides extracts every hooks.<Event> command this
// invocation's -c overrides carried, keyed by event name. Non-hook -c
// overrides are parsed and silently ignored -- this fixture has no other
// config surface to apply them to.
func hookCommandsFromOverrides(overrides []string) map[string]string {
	hooks := make(map[string]string)
	for _, raw := range overrides {
		if event, command, ok := parseHookOverride(raw); ok {
			hooks[event] = command
		}
	}
	return hooks
}

// fireHook is the silent trust gate itself (SPEC §8.2): when trusted is
// false -- dangerouslyBypassHookTrustFlag was absent from argv -- this is a
// complete no-op, whether or not event was ever injected via -c: no error,
// no output, no exit code, exactly as real codex-cli skips an untrusted
// hook. Only when trusted is true does it actually run the injected
// command, on "sh -c", with payload on its stdin and this process's own
// (deck-injected) environment inherited -- never invoking "deck _hook"
// itself, exactly as fake-claude's own fireHook never does.
func fireHook(stdout, stderr io.Writer, hooks map[string]string, trusted bool, event string, payload map[string]any) error {
	if !trusted {
		return nil
	}
	command, ok := hooks[event]
	if !ok || command == "" {
		return fmt.Errorf("hook event %q was not injected via -c", event)
	}
	if payload == nil {
		payload = make(map[string]any)
	}
	if _, exists := payload["hook_event_name"]; !exists {
		payload["hook_event_name"] = event
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode %s payload: %w", event, err)
	}
	process := exec.Command("sh", "-c", command) //nolint:gosec // G204: a hook command is the shell line deck itself wrote into the agent's hooks file, run as the real agent would
	process.Stdin = bytes.NewReader(append(encoded, '\n'))
	process.Stdout = stdout
	process.Stderr = stderr
	if err := process.Run(); err != nil {
		// Real codex-cli treats a hook that exits non-zero as a failed
		// hook, reported in its transcript, and carries on: the agent
		// never dies because a hook did. Exiting here took the whole pane
		// (and its tmux session) down with a slow or failing hook, which
		// a scenario saw only as "no current target"; the pane stays up
		// and says which hook failed and why instead.
		sayf(stdout, "fake-codex hook failed: %s: %v\n", event, err)
		return nil
	}
	sayf(stdout, "fake-codex hook fired: %s\n", event)
	return nil
}

// runCommands is the pane-side control surface used by black-box scenarios,
// in fake-claude's own idiom: each input line asks this fixture to do one
// thing. "hook" and "exit" are the argv-contract commands task 020 already
// shipped; "prompt", "permission", "stop" and "state" are this task's own
// session-lifecycle additions (see submitPrompt/requestPermission/stopTurn/
// renderPaneState below). Because scanner.Scan blocks on the next input
// line, an invocation that is never sent a command (and never closes its
// input) simply hangs here -- cmd/fake-claude's own "long-running" mode,
// reused unchanged rather than reinvented.
func runCommands(input io.Reader, stdout, stderr io.Writer, hooks map[string]string, trusted bool, resumeID, codexHome, message string) error {
	// Real codex-cli renders its composer prompt ("Ask Codex to do
	// anything", testdata/probes/codex/starting.txt) the instant its TUI
	// comes up, before any prompt is ever submitted -- this is what a
	// pane probe classifies as "starting" (internal/agent/probe.go's own
	// codex rule, task 019). Printing nothing here (as before this fix)
	// left a freshly launched long-running fixture with no probe-visible
	// text at all until its first prompt, which a scenario cannot
	// distinguish from a hung pane. codexPaneStates["starting"] is the
	// same literal the "state" pane command renders, so this is one
	// template, not a duplicated rule.
	say(stdout, codexPaneStates["starting"])
	runner := newCommandRunner(stdout, stderr, hooks, trusted, resumeID, codexHome)
	if err := runner.initialPrompt(message); err != nil {
		return err
	}
	scanner := bufio.NewScanner(input)
	composer := newComposer(input, stdout)
	composer.draw("")
	for scanner.Scan() {
		done, err := runner.runLine(scanner.Text())
		if err != nil {
			return err
		}
		if done {
			return nil
		}
		composer.draw(scanner.Text())
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("read command: %w", err)
	}
	return nil
}

// runLine plays one input line: a typed "/rename" draft, then the JSON pane
// command glued behind it, if any.
func (r *commandRunner) runLine(line string) (done bool, err error) {
	draft, command := splitRenameDraft(line)
	if draft != "" {
		if err := r.names.rename(draft); err != nil {
			return false, err
		}
	}
	// A real composer ignores a submit with nothing typed. Deck submits
	// its "/rename" draft with a separate, later Enter, so that Enter can
	// arrive after the rename was already consumed with a scenario
	// command glued behind it; it is an empty line, not a bad command.
	if strings.TrimSpace(command) == "" {
		return false, nil
	}
	var request paneRequest
	if err := json.Unmarshal([]byte(command), &request); err != nil {
		return false, fmt.Errorf("decode command: %w", err)
	}
	return r.run(request)
}

// paneRequest is one decoded input line of the pane-side control surface.
type paneRequest struct {
	Command  string         `json:"command"`
	Event    string         `json:"event"`
	Payload  map[string]any `json:"payload"`
	Text     string         `json:"text"`
	ToolName string         `json:"tool_name"`
	Message  string         `json:"message"`
	Name     string         `json:"name"`
}

// commandRunner carries the invocation-wide state every pane command needs,
// including the session that the first "prompt" command mints.
type commandRunner struct {
	stdout, stderr io.Writer
	hooks          map[string]string
	trusted        bool
	resumeID       string
	codexHome      string
	session        *codexSession
	names          *threadNames
}

func newCommandRunner(stdout, stderr io.Writer, hooks map[string]string, trusted bool, resumeID, codexHome string) *commandRunner {
	return &commandRunner{
		stdout:    stdout,
		stderr:    stderr,
		hooks:     hooks,
		trusted:   trusted,
		resumeID:  resumeID,
		codexHome: codexHome,
		names:     newThreadNames(codexHome, stdout),
	}
}

// initialPrompt submits the prompt the launch carried on its argv (`codex
// [PROMPT]`, R433) as the first prompt: exactly what a "prompt" pane command
// does, so SessionStart and UserPromptSubmit fire the same way. An empty
// message is no prompt.
func (r *commandRunner) initialPrompt(message string) (err error) {
	if message == "" {
		return nil
	}
	r.session, err = submitPrompt(r.stdout, r.stderr, r.hooks, r.trusted, r.session, r.resumeID, r.codexHome, message, r.names)
	return err
}

// run executes one pane command; done is true once a clean "exit" ended the
// command loop.
func (r *commandRunner) run(request paneRequest) (done bool, err error) {
	if handled, err := r.names.nameCommand(request); handled {
		return false, err
	}
	switch request.Command {
	case "hook":
		return false, fireHook(r.stdout, r.stderr, r.hooks, r.trusted, request.Event, request.Payload)
	case "prompt":
		r.session, err = submitPrompt(r.stdout, r.stderr, r.hooks, r.trusted, r.session, r.resumeID, r.codexHome, request.Text, r.names)
		return false, err
	case "permission":
		return false, requestPermission(r.stdout, r.stderr, r.hooks, r.trusted, r.session, request.ToolName)
	case "stop":
		return false, stopTurn(r.stdout, r.stderr, r.hooks, r.trusted, r.session, request.Message)
	case "state":
		return false, renderPaneState(r.stdout, request.Name)
	case "exit":
		return true, r.fireSessionEnd()
	default:
		return false, fmt.Errorf("unknown command %q", request.Command)
	}
}

// fireSessionEnd: a clean exit fires SessionEnd first, exactly like a real
// `/quit` -- but only when a session actually started (task 020's own
// "hook"-only tests never call "prompt", so session is nil there and this is
// skipped, preserving their behaviour unchanged) and only when SessionEnd was
// actually injected via -c, exactly like every other event fired here.
func (r *commandRunner) fireSessionEnd() error {
	if r.session == nil {
		return nil
	}
	if _, injected := r.hooks["SessionEnd"]; !injected {
		return nil
	}
	return fireHook(r.stdout, r.stderr, r.hooks, r.trusted, "SessionEnd", r.session.payload(map[string]any{"reason": "other"}))
}

// codexSession is the one CLI-minted (or, on `resume <id>`, reused)
// conversation this invocation's pane commands are scoped to. It is nil
// until the first "prompt" command -- codex-cli 0.154.0's own SessionStart
// hook does not fire at launch, only on first prompt submission (Q3d,
// docs/reports/codex-cli-0.154.0-spike.md), and this fixture's whole point
// is to reproduce that timing rather than assume the more convenient
// mint-at-launch shape.
type codexSession struct {
	id          string
	cwd         string
	rolloutPath string // "" when codexHome could not be resolved -- degrades, never crashes.
}

// payload builds one hook's payload with the real field names codex-cli
// 0.154.0 actually sends (docs/reports/codex-cli-0.154.0-spike.md Q3c):
// session_id, cwd and, when a rollout file exists, transcript_path, merged
// with the event-specific fields the caller supplies.
func (s *codexSession) payload(extra map[string]any) map[string]any {
	payload := map[string]any{
		"session_id": s.id,
		"cwd":        s.cwd,
	}
	if s.rolloutPath != "" {
		payload["transcript_path"] = s.rolloutPath
	}
	for key, value := range extra {
		payload[key] = value
	}
	return payload
}

// resolveCodexHome mirrors internal/agent/codex.go's own TranscriptPaths
// default: $CODEX_HOME when set, else $HOME/.codex. Unlike that adapter,
// this fixture DOES read its own ambient environment for this -- it is the
// process actually writing the rollout file, not a caller resolving a
// session's layered env on someone else's behalf. "" (both unset) means
// "nowhere writable", handled as a degrade, not a crash, by
// writeRolloutSessionMeta below.
func resolveCodexHome(getenv func(string) string) string {
	if home := getenv("CODEX_HOME"); home != "" {
		return home
	}
	if home := getenv("HOME"); home != "" {
		return filepath.Join(home, ".codex")
	}
	return ""
}

// rolloutTimestampLayout matches the ISO-shaped, filesystem-safe timestamp
// codex-cli 0.154.0's own rollout filenames carry -- colons cannot appear
// in a filename on every OS codex supports, so they are replaced with "-",
// exactly as the real capture in docs/reports/codex-cli-0.154.0-spike.md
// shows: rollout-2026-09-12T15-47-04-<uuid>.jsonl.
const rolloutTimestampLayout = "2006-01-02T15-04-05"

// writeRolloutSessionMeta creates internal/agent/codex.go's own
// TranscriptPaths convention -- <codex home>/sessions/<yyyy>/<mm>/<dd>/
// rollout-<ISO>-<id>.jsonl -- with a first line carrying the conversation's
// session_id and cwd, exactly the two fields task 021 requires a caller be
// able to read back before any turn has produced real transcript content.
// codexHome == "" (no CODEX_HOME, no HOME) degrades to "no transcript",
// the same best-effort convention cmd/fake-claude's own replayAndRecord
// uses for an unwritable HOME -- never a fixture crash.
func writeRolloutSessionMeta(codexHome, id, cwd string) (string, error) {
	if codexHome == "" {
		return "", nil
	}
	now := time.Now().UTC()
	dir := filepath.Join(codexHome, "sessions", now.Format("2006"), now.Format("01"), now.Format("02"))
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", fmt.Errorf("create rollout directory: %w", err)
	}
	path := filepath.Join(dir, fmt.Sprintf("rollout-%s-%s.jsonl", now.Format(rolloutTimestampLayout), id))
	meta := map[string]any{
		"type":       "session_meta",
		"session_id": id,
		"cwd":        cwd,
	}
	encoded, err := json.Marshal(meta)
	if err != nil {
		return "", fmt.Errorf("encode session_meta: %w", err)
	}
	if err := os.WriteFile(path, append(encoded, '\n'), 0o600); err != nil {
		return "", fmt.Errorf("write rollout transcript: %w", err)
	}
	return path, nil
}

// appendRolloutUserMessage records one submitted prompt in the rollout, in the
// shape codex writes it (an event_msg line of type user_message), so a
// scenario can read what the agent received as a prompt. No rollout path (no
// CODEX_HOME, no HOME) records nothing.
func appendRolloutUserMessage(path, text string) error {
	if path == "" {
		return nil
	}
	encoded, err := json.Marshal(map[string]any{
		"type":    "event_msg",
		"payload": map[string]any{"type": "user_message", "message": text},
	})
	if err != nil {
		return fmt.Errorf("encode user_message: %w", err)
	}
	return appendRolloutLines(path, append(encoded, '\n'))
}

// appendRolloutLines appends already encoded lines to the rollout this fake
// created for its own session.
func appendRolloutLines(path string, lines []byte) error {
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600) //nolint:gosec // G304: the rollout path is the one this fake created for its own session
	if err != nil {
		return fmt.Errorf("append to rollout transcript: %w", err)
	}
	defer func() { _ = file.Close() }()
	if _, err := file.Write(lines); err != nil {
		return fmt.Errorf("append to rollout transcript: %w", err)
	}
	return nil
}

// replyPrefix starts every reply the fake gives; the rest is the prompt it
// answers, so a scenario can tell which prompt a reply belongs to.
const replyPrefix = "fake-codex reply to: "

// appendRolloutReply records the fake's reply to a prompt in the rollout the
// way codex writes an assistant message: a response_item line holding an
// assistant message of output_text, then the event_msg line of type
// agent_message that carries the same text. No rollout path records nothing.
func appendRolloutReply(path, prompt string) error {
	if path == "" {
		return nil
	}
	reply := replyPrefix + prompt
	var lines []byte
	for _, entry := range []map[string]any{
		{"type": "response_item", "payload": map[string]any{
			"type": "message", "role": "assistant",
			"content": []map[string]any{{"type": "output_text", "text": reply}},
		}},
		{"type": "event_msg", "payload": map[string]any{"type": "agent_message", "message": reply}},
	} {
		encoded, err := json.Marshal(entry)
		if err != nil {
			return fmt.Errorf("encode reply: %w", err)
		}
		lines = append(append(lines, encoded...), '\n')
	}
	return appendRolloutLines(path, lines)
}

// submitPrompt is this fixture's one entry point for "the user submitted a
// prompt", the sole trigger for both SessionStart (only ever on the FIRST
// prompt this invocation submits -- Q3d) and every subsequent
// UserPromptSubmit. On the first call it also mints (or, for a `resume
// <id>` invocation, reuses) the one conversation id this process is scoped
// to and creates the rollout transcript. session is nil on the very first
// call and is returned (possibly newly allocated) so the caller can thread
// it through the rest of the pane-command loop.
func submitPrompt(stdout, stderr io.Writer, hooks map[string]string, trusted bool, session *codexSession, resumeID, codexHome, text string, names *threadNames) (*codexSession, error) {
	if session == nil {
		var err error
		if session, err = startCodexSession(stdout, stderr, hooks, trusted, resumeID, codexHome, names); err != nil {
			return session, err
		}
	}
	if err := appendRolloutUserMessage(session.rolloutPath, text); err != nil {
		return session, err
	}
	if err := appendRolloutReply(session.rolloutPath, text); err != nil {
		return session, err
	}
	if err := fireHook(stdout, stderr, hooks, trusted, "UserPromptSubmit", session.payload(map[string]any{"prompt": text})); err != nil {
		return session, err
	}
	sayln(stdout, "• Working (5s • esc to interrupt)")
	sayln(stdout, "› Ask Codex to do anything")
	return session, nil
}

// startCodexSession is submitPrompt's first-call half: it mints (or, for a
// `resume <id>` invocation, reuses) the conversation id, creates the rollout
// transcript, announces both and fires SessionStart. On a hook failure the
// session built so far is returned with the error.
func startCodexSession(stdout, stderr io.Writer, hooks map[string]string, trusted bool, resumeID, codexHome string, names *threadNames) (*codexSession, error) {
	id := resumeID
	source := "startup"
	if id != "" {
		source = "resume"
	} else {
		id = uuid.NewString()
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("resolve cwd: %w", err)
	}
	rolloutPath, err := writeRolloutSessionMeta(codexHome, id, cwd)
	if err != nil {
		return nil, err
	}
	session := &codexSession{id: id, cwd: cwd, rolloutPath: rolloutPath}
	if err := names.start(id, rolloutPath); err != nil {
		return session, err
	}
	// Announced so a black-box scenario (or this package's own tests)
	// that only invoked the pane, never argv, can still learn the id
	// this fixture minted -- exactly the id a real deck would adopt off
	// the SessionStart hook it fires next (SPEC §8.2, task 018).
	sayf(stdout, "fake-codex session-id: %s\n", id)
	// Announced alongside the id so a black-box scenario can also learn
	// this invocation's own rollout transcript path independently of
	// anything a caller's store might later persist -- the SAME path
	// SessionStart's own payload carries (session.payload above), never
	// a second, differently-derived value. Omitted (not printed) when
	// writeRolloutSessionMeta degraded to "" (no CODEX_HOME, no HOME):
	// there is nothing to announce, matching SessionStart's own payload
	// which likewise omits transcript_path in that case.
	if rolloutPath != "" {
		sayf(stdout, "fake-codex transcript-path: %s\n", rolloutPath)
	}
	if err := fireHook(stdout, stderr, hooks, trusted, "SessionStart", session.payload(map[string]any{"source": source})); err != nil {
		return session, err
	}
	return session, nil
}

// requestPermission fires PermissionRequest with tool_name as its reason
// field (SPEC §8.2/§8.1, task 018) and prints the approval-prompt text
// every codex approval shape shares (testdata/probes/codex/waiting.txt and
// waiting-patch.txt), which internal/agent/probe.go's codex "waiting" rule
// keys on.
func requestPermission(stdout, stderr io.Writer, hooks map[string]string, trusted bool, session *codexSession, toolName string) error {
	if session == nil {
		return errors.New(`"permission" command requires a "prompt" command first`)
	}
	if toolName == "" {
		toolName = "Bash"
	}
	if err := fireHook(stdout, stderr, hooks, trusted, "PermissionRequest", session.payload(map[string]any{"tool_name": toolName})); err != nil {
		return err
	}
	sayln(stdout, "  Press enter to confirm or esc to cancel")
	return nil
}

// stopTurn fires Stop with last_assistant_message as its own real field
// name (Q3c) and prints the agent-cell + composer text the codex "idle"
// probe rule requires ("Ask Codex to do anything" together with a "•"
// transcript marker -- testdata/probes/codex/idle.txt).
func stopTurn(stdout, stderr io.Writer, hooks map[string]string, trusted bool, session *codexSession, message string) error {
	if session == nil {
		return errors.New(`"stop" command requires a "prompt" command first`)
	}
	if err := fireHook(stdout, stderr, hooks, trusted, "Stop", session.payload(map[string]any{"last_assistant_message": message})); err != nil {
		return err
	}
	// The real TUI repaints its screen when the turn ends, so the working
	// indicator ("esc to interrupt") of the turn that just finished is gone;
	// without the clear it would stay in view and the screen would still
	// classify as running.
	say(stdout, clearScreen)
	sayf(stdout, "• %s\n", message)
	sayln(stdout, "› Ask Codex to do anything")
	return nil
}

// clearScreen erases the visible screen and homes the cursor.
const clearScreen = "\x1b[2J\x1b[H"

// codexPaneStates are self-contained pane snapshots -- each is everything a
// single tmux capture-pane call would see at that one moment, never
// cumulative with any other state or with this fixture's own banner --
// fitted to exactly the markers internal/agent/probe.go's codex probeRules
// key on (verified against the real corpus, testdata/probes/codex/), so
// handing one straight to agent.NewCodex().Probe returns the matching
// name back. This is a deliberately independent rendering path from
// submitPrompt/requestPermission/stopTurn above: those exist to drive real
// hook firing and the rollout transcript, not to hold a pane frozen at one
// exact classification -- resolving that role split via a corpus fixture
// file (as cmd/fake-claude's own "fixture" command does) would mean
// shipping a second copy of testdata/probes/codex's fixtures under this
// package, which is exactly the "fixture edited/duplicated to fit a rule"
// shape the run's own prohibitions rule out; a literal string const has no
// such risk.
var codexPaneStates = map[string]string{
	"starting": "› Ask Codex to do anything\n",
	"running":  "• Working (5s • esc to interrupt)\n\n› Ask Codex to do anything\n",
	"waiting":  "  Press enter to confirm or esc to cancel\n\n› Ask Codex to do anything\n",
	"idle":     "• I listed the directory: hello.txt is the only file.\n\n› Ask Codex to do anything\n",
	"error":    "■ unexpected status 401 Unauthorized: connection refused\n\n› Ask Codex to do anything\n",
}

func renderPaneState(stdout io.Writer, name string) error {
	block, ok := codexPaneStates[name]
	if !ok {
		return fmt.Errorf("unknown pane state %q", name)
	}
	say(stdout, block)
	return nil
}

func configuredExitCode(value string) (int, error) {
	if value == "" {
		return 0, nil
	}
	code, err := strconv.Atoi(value)
	if err != nil || code < 0 || code > 125 {
		return 0, errors.New("FAKE_CODEX_EXIT_CODE must be an integer from 0 through 125")
	}
	return code, nil
}

const helpText = `Fake Codex fixture

Usage: fake-codex [options] [prompt]
       fake-codex resume <id> [options]

Options:
  -a, --ask-for-approval <value>   One of: on-request, never.
  -s, --sandbox <value>            One of: read-only, workspace-write, danger-full-access.
  -c, --config <key>=<value>       Set a config override; repeatable. hooks.<Event>=… overrides
                                    are parsed for this fixture's own hook-firing surface below.
  --dangerously-bypass-hook-trust  Trust every hooks.* override for this invocation.
  --help, -h                       Show this help.

--session-id and --full-auto are not codex-cli 0.154.0 flags and are rejected.

Set FAKE_CODEX_EXIT_CODE to an integer from 0 through 125 to control this fixture's exit status.
Set FAKE_CODEX_COMMANDS=1 to read newline-delimited commands from the pane. A hook command has
the form {"command":"hook","event":"SessionStart","payload":{...}}. Without
--dangerously-bypass-hook-trust this is always a silent no-op -- no output, no error, no exit
code -- exactly as real codex-cli skips an untrusted hook. With it present, the event's own -c
hooks.<Event>=… command runs on "sh -c" with payload on its stdin and this process's inherited
environment, never invoking "deck _hook" directly. An exit command has the form
{"command":"exit"} and ends the loop with a clean status 0 exit.
`
