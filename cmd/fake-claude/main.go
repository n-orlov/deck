// Command fake-claude is a deterministic, black-box test fixture for Claude Code.
//
// It intentionally implements only the Claude flags deck needs to exercise. It has
// no deck-specific IPC or status channel: observable behavior is its terminal output
// and eventual process exit, just as it is for the real CLI.
package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/charmbracelet/x/term"
	"github.com/creack/pty"
	"github.com/google/uuid"
	"golang.org/x/sys/unix"
)

const (
	exitCodeEnvironment         = "FAKE_CLAUDE_EXIT_CODE"
	commandsEnvironment         = "FAKE_CLAUDE_COMMANDS"
	replyOnStopEnvironment      = "FAKE_CLAUDE_REPLY_ON_STOP"
	fixtureDirectoryEnvironment = "FAKE_AGENT_FIXTURE_DIR"
	// silentFixtureEnvironment names a fixture (relative to
	// FAKE_AGENT_FIXTURE_DIR) to render verbatim and then go silent forever:
	// no banner, no argv record, no further bytes of any kind. This is the
	// deterministic fake pane the preview needs (SPEC Phase 2b-1 requirement
	// 5) -- byte-stable across repeated capture-pane ticks. It is orthogonal
	// to commandsEnvironment's interactive "fixture"/"hook" command loop,
	// which keeps talking.
	silentFixtureEnvironment = "FAKE_CLAUDE_FIXTURE"
	// sizesLogName is where this fixture appends its initial terminal size
	// and every SIGWINCH-observed size, one "COLSxROWS" line per observation
	// (SPEC Phase 2b-1 requirement 4). This is what lets a scenario assert
	// the agent's own experience of a resize rather than infer it from tmux
	// bookkeeping.
	sizesLogName = "fake-claude-sizes.log"
	// replayReceiptName is where this fixture appends, under DECK_HOME/log, one
	// "<conversation id> <launch generation> <sha256 hex>" receipt for every
	// replay it has rendered on --resume, written only after the replay line
	// was written to its output. The launch generation is the
	// DECK_LAUNCH_GENERATION deck minted for this one launch (SPEC §9.3; "-"
	// when the launch carries none), so a receipt names the specific resume
	// that rendered it and an earlier resume's receipt is never taken for a
	// later one. The digest covers the exact rendered line, so a scenario can
	// check which replay happened without racing the resumed pane's short
	// life, and the receipt never carries the message (pane text) itself.
	replayReceiptName = "fake-claude-replay-receipts.log"
	// replayPrefix starts the line the fixture renders for a replayed message.
	replayPrefix = "fake-claude replay: "
	// sigwinchCountName is where this fixture overwrites the exact running
	// total of SIGWINCH signals it has received, as a bare decimal integer
	// (never appended, unlike sizesLogName above) via write-to-temp-then-
	// rename, so a poller never observes a partial write (identical
	// mechanism to cmd/deck's -tags deckinputcount writeInputCount).
	// requirement 11 / II-2 needs an exact count, not a comparison of
	// before/after sizes: two SIGWINCH that happen to land the pane at the
	// same size would still be one count each here, and this counter never
	// calls pty.Getsize (recordSize's own early-return on failure), so it can
	// never silently undercount a SIGWINCH the sizes log missed.
	sigwinchCountName = "fake-claude-sigwinch-count"
	// repaintModeEnvironment selects this fixture's repaint behaviour
	// (PRD phase3b-interactive-preview.md requirement 1 / II-1): repaintModeSigwinch,
	// repaintModeKeystroke or repaintModeNever. Setting it puts the fixture into a
	// dedicated mode (see runRepaintFixture) mutually exclusive with the
	// silent-fixture mode above and the argv/commands flow below -- it never
	// prints the Claude banner, it only emits repaint markers per the selected
	// behaviour and drains stdin until EOF.
	repaintModeEnvironment = "FAKE_CLAUDE_REPAINT_MODE"
)

// Repaint modes for repaintModeEnvironment. "Repaint" here means the fixture
// writes an observable "repaint #N" marker line to its own pane -- distinct
// from startSizeRecorder's requirement-4 size log, which keeps recording
// unconditionally regardless of the mode selected here. A scenario asserts
// the marker's presence/timing against the pane's screen, not the size log,
// to distinguish the three behaviours.
const (
	// repaintModeSigwinch repaints immediately on every SIGWINCH.
	repaintModeSigwinch = "sigwinch"
	// repaintModeKeystroke ignores SIGWINCH but repaints once on the next byte
	// read from stdin after a SIGWINCH arrived (a keystroke forwarded into the
	// pane, in the real interactive-mode flow this fixture stands in for).
	repaintModeKeystroke = "keystroke"
	// repaintModeNever never repaints, regardless of SIGWINCH or input -- the
	// realistic worst case (a target waiting on a network round-trip), and the
	// mode requirement 49 / II-49's "has not repainted" announcement uses.
	repaintModeNever = "never"
)

var permissionModes = map[string]bool{
	"manual":            true,
	"plan":              true,
	"acceptEdits":       true,
	"auto":              true,
	"dontAsk":           true,
	"bypassPermissions": true,
}

type options struct {
	sessionID      string
	resume         string
	permissionMode string
	settings       string
	message        string
	name           string
	// trusted marks a launch whose folder-trust dialog was just accepted.
	trusted bool
}

func main() {
	code, err := runWithIO(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv, os.Getwd)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fake-claude:", err)
		code = 2
	}
	os.Exit(code)
}

func run(args []string, stdout io.Writer, getenv func(string) string, getwd func() (string, error)) (int, error) {
	return runWithIO(args, strings.NewReader(""), stdout, io.Discard, getenv, getwd)
}

// isHelpRequest reports whether args is exactly one --help or -h.
func isHelpRequest(args []string) bool {
	return len(args) == 1 && (args[0] == "--help" || args[0] == "-h")
}

func runWithIO(args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string, getwd func() (string, error)) (int, error) {
	if isHelpRequest(args) {
		say(stdout, helpText)
		return 0, nil
	}

	// Recording starts before anything else is parsed so this fixture's
	// initial size is captured even if the invocation goes on to fail, and so
	// a SIGWINCH racing the earliest possible moment is never missed.
	stopSizeRecorder := startSizeRecorder(getenv)
	defer stopSizeRecorder()

	if name := getenv(silentFixtureEnvironment); name != "" {
		return 0, renderThenFallSilent(stdin, stdout, getenv(fixtureDirectoryEnvironment), name)
	}

	if mode := getenv(repaintModeEnvironment); mode != "" {
		return 0, runRepaintFixture(mode, stdin, stdout)
	}

	options, err := parse(args)
	if err != nil {
		return 0, err
	}
	choice, err := passTrustDialog(stdin, stdout, getenv, getwd)
	if err != nil || !choice.proceeds() {
		return trustExitCode(choice), err
	}
	options.trusted = choice == trustAccepted

	encoded, err := json.Marshal(args)
	if err != nil {
		return 0, fmt.Errorf("encode argv: %w", err)
	}

	announceLaunch(stdout, options, encoded)

	// The replay is what this launch resumed: the conversation's last prompt as
	// it stood before the launch, read before the launch records a prompt of
	// its own (a resume argv may carry one, as `claude --resume <id> -- <p>`
	// does), so a prompt this launch submits is never replayed as the history.
	replay, replayErr := loadResumeReplay(options, getenv, getwd)

	if err := runNamedSession(options, stdin, stdout, stderr, getenv, getwd); err != nil {
		return 0, err
	}

	reportReplay(stdout, replay, replayErr)

	return configuredExitCode(getenv(exitCodeEnvironment))
}

// reportReplay renders the history a resume replays, or says why there is none.
func reportReplay(stdout io.Writer, replay resumeReplay, replayErr error) {
	if replayErr != nil {
		// Transcript persistence is best-effort scaffolding around the fixture's
		// real observable contract (the banner, argv record, and exit status);
		// an unwritable HOME (e.g. no real home directory provisioned for the
		// caller) must not turn an otherwise-accepted invocation into a fixture
		// crash.
		fmt.Fprintln(os.Stderr, "fake-claude: transcript unavailable:", replayErr)
		return
	}
	replay.render(stdout)
}

// runNamedSession applies the launch name, serves the pane commands when they
// are enabled, and writes a still-held launch name when a message was given.
func runNamedSession(options options, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string, getwd func() (string, error)) error {
	sessionNames := newNames(options, getenv, getwd, stdout)
	if sessionNames != nil {
		sessionNames.holdReply = getenv(replyOnStopEnvironment) == "1"
	}
	if err := sessionNames.launch(options.name); err != nil {
		fmt.Fprintln(os.Stderr, "fake-claude: name unavailable:", err)
	}
	if err := runFirstTurn(options, stdout, stderr, getenv, sessionNames); err != nil {
		return err
	}
	if getenv(commandsEnvironment) == "1" {
		if err := runCommandsNamed(stdin, stdout, stderr, options.settings, getenv(fixtureDirectoryEnvironment), sessionNames); err != nil {
			return err
		}
	}
	return nil
}

// runFirstTurn plays the prompt the launch carried. A launch whose trust
// dialog was just accepted starts its session first and ends the turn after.
func runFirstTurn(options options, stdout, stderr io.Writer, getenv func(string) string, sessionNames *names) error {
	if options.trusted {
		if err := startTrustedSession(options, stdout, stderr, getenv); err != nil {
			return err
		}
	}
	if err := fireInitialPrompt(options, stdout, stderr, sessionNames); err != nil {
		return err
	}
	if err := recordInitialTurn(options.message, sessionNames); err != nil {
		// Best-effort, like the rest of the transcript scaffolding.
		fmt.Fprintln(os.Stderr, "fake-claude: transcript unavailable:", err)
	}
	if !options.trusted {
		return nil
	}
	return endTrustedTurn(options, stdout, stderr)
}

// passTrustDialog shows the folder-trust dialog when this launch is to start on
// it, and returns how it ended.
func passTrustDialog(stdin io.Reader, stdout io.Writer, getenv func(string) string, getwd func() (string, error)) (trustChoice, error) {
	if getenv(trustEnvironment) != "1" {
		return trustNotShown, nil
	}
	return showTrustDialog(stdin, stdout, getenv, getwd)
}

// trustExitCode is the exit of a dialog that was not accepted: `No, exit`
// ends the agent with 1.
func trustExitCode(choice trustChoice) int {
	if choice == trustDeclined {
		return 1
	}
	return 0
}

// announceLaunch prints the fixture's startup banner: deliberately small and
// deterministic so a real terminal/pane assertion can prove both that the
// fixture started and which argv reached it.
func announceLaunch(stdout io.Writer, options options, encodedArgv []byte) {
	sayln(stdout, "Fake Claude Code")
	sayf(stdout, "fake-claude argv: %s\n", encodedArgv)
	if options.sessionID != "" {
		sayf(stdout, "fake-claude session-id: %s\n", options.sessionID)
	}
	if options.resume != "" {
		sayf(stdout, "fake-claude resume: %s\n", options.resume)
	}
	if options.permissionMode != "" {
		sayf(stdout, "fake-claude permission-mode: %s\n", options.permissionMode)
	}
	// The empty composer a rename push waits for (R267). It uses ">" rather
	// than "❯" so the pane probe's idle rule ("Claude Code" with "❯") is not
	// tripped by the banner.
	sayln(stdout, "> ")
}

// replayAndRecord implements the per-conversation transcript persisted at the real
// Claude on-disk path/naming convention: $HOME/.claude/projects/<escaped-cwd>/<id>.jsonl,
// one JSON object per line. On --resume it prints ("replays") the resumed id's own last
// recorded prompt.
func replayAndRecord(options options, getenv func(string) string, getwd func() (string, error), stdout io.Writer) error {
	replay, err := loadResumeReplay(options, getenv, getwd)
	if err != nil {
		return err
	}
	replay.render(stdout)
	return nil
}

// resumeReplay is the history a --resume launch replays: the resumed
// conversation's last recorded prompt ("" for none, or for a launch that is
// not a resume) and the receipt its rendering is attested by.
type resumeReplay struct {
	message string
	receipt replayReceipt
}

// loadResumeReplay reads, for a --resume launch, the resumed conversation's
// last recorded prompt as the transcript holds it now. A launch that is not a
// resume, or has no transcript path, replays nothing.
func loadResumeReplay(options options, getenv func(string) string, getwd func() (string, error)) (resumeReplay, error) {
	conversationID := options.conversationID()
	if conversationID == "" {
		return resumeReplay{}, nil
	}
	path, err := transcriptPath(getenv, getwd, conversationID)
	if err != nil || path == "" || options.resume == "" {
		return resumeReplay{}, err
	}
	last, err := lastMessage(path)
	if err != nil {
		return resumeReplay{}, err
	}
	receipt := replayReceipt{path: replayReceiptPath(getenv), conversationID: conversationID, launchGeneration: getenv(launchGenerationEnv)}
	return resumeReplay{message: last, receipt: receipt}, nil
}

// render prints ("replays") the loaded message, if any. Once the line was
// written it also records the receipt; a failed write records none.
func (r resumeReplay) render(stdout io.Writer) {
	if r.message == "" {
		return
	}
	line := replayPrefix + r.message + "\n"
	// Rendering is best-effort like every other say*; no render, no receipt.
	if _, writeErr := io.WriteString(stdout, line); writeErr == nil {
		appendReplayReceipt(r.receipt, line)
	}
}

// conversationID is the id the transcript is keyed to: --session-id wins over --resume.
func (o options) conversationID() string {
	if o.sessionID != "" {
		return o.sessionID
	}
	return o.resume
}

// launchGenerationEnv is deck's per-launch discriminator (internal/agent's
// LaunchGenerationEnv), exported into a resumed pane's environment.
const launchGenerationEnv = "DECK_LAUNCH_GENERATION"

// replayReceipt names where a rendered replay is receipted and which launch of
// which conversation rendered it.
type replayReceipt struct {
	path             string // "" records nothing
	conversationID   string
	launchGeneration string // "" when the launch carries none
}

// replayReceiptPath resolves the replay-receipt path under DECK_HOME, or "" when
// DECK_HOME is not set (a bare invocation with no deck-managed environment).
func replayReceiptPath(getenv func(string) string) string {
	home := getenv("DECK_HOME")
	if home == "" {
		return ""
	}
	return filepath.Join(home, "log", replayReceiptName)
}

// replayDigest is the lower-case hex SHA-256 of a rendered replay line.
func replayDigest(renderedLine string) string {
	sum := sha256.Sum256([]byte(renderedLine))
	return hex.EncodeToString(sum[:])
}

// appendReplayReceipt appends one "<conversation id> <launch generation or ->
// <digest of renderedLine>" line to receipt.path, creating its directory and
// the file as needed. The receipt holds the digest only, never the rendered
// text. Like appendSizeLine it is scaffolding for a test harness, never the
// fixture's observable contract, so every failure is swallowed.
func appendReplayReceipt(receipt replayReceipt, renderedLine string) {
	path := receipt.path
	if path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // G304: the receipt path is derived from DECK_HOME, set by the test that launches this test double
	if err != nil {
		return
	}
	defer func() { _ = file.Close() }() // recording is scaffolding; see the doc comment
	generation := receipt.launchGeneration
	if generation == "" || strings.ContainsAny(generation, " \t\r\n") {
		generation = "-" // keep the receipt three fields; deck's tokens are hex
	}
	sayf(file, "%s %s %s\n", receipt.conversationID, generation, replayDigest(renderedLine))
}

// projectDirOutside matches every character Claude Code does not keep in the
// name of a project directory.
var projectDirOutside = regexp.MustCompile(`[^A-Za-z0-9]`)

// transcriptPath mirrors the real Claude Code layout: a project directory derived from
// the current working directory (every character outside [A-Za-z0-9] replaced
// with "-"), holding one "<conversation id>.jsonl" file per conversation. Claude
// sees the physical directory as its cwd, so a link in it is resolved.
func transcriptPath(getenv func(string) string, getwd func() (string, error), conversationID string) (string, error) {
	home := getenv("HOME")
	if home == "" {
		// A missing HOME means this fixture is running in an environment that
		// hasn't provided one (deck's own service layer always resolves and
		// passes one; a bare launcher may not). Degrade to "no transcript"
		// rather than erroring: replay/record is best-effort, not the fixture's
		// core observable contract.
		return "", nil
	}
	cwd, err := getwd()
	if err != nil {
		return "", fmt.Errorf("resolve cwd: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(cwd); err == nil {
		cwd = resolved
	}
	project := projectDirOutside.ReplaceAllString(cwd, "-")
	return filepath.Join(home, ".claude", "projects", project, conversationID+".jsonl"), nil
}

// transcriptEntry is the part of a transcript line the replay reads: the prompt
// text a prompt line records. An assistant line's message is an object, not a
// prompt, so it is kept raw and never decoded as text.
type transcriptEntry struct {
	Message json.RawMessage `json:"message"`
}

// prompt is the prompt the line records, "" for any other line.
func (e transcriptEntry) prompt() string {
	var text string
	if json.Unmarshal(e.Message, &text) != nil {
		return ""
	}
	return text
}

// promptEntry is the line a prompt is recorded as.
type promptEntry struct {
	Message string `json:"message"`
}

func appendMessage(path, message string) error {
	return appendJSON(path, promptEntry{Message: message})
}

// appendJSON appends one JSON object as a line of the transcript at path.
func appendJSON(path string, record any) (err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil { // #nosec G703 -- the transcript path comes from this fake's own session id and home
		return fmt.Errorf("create transcript directory: %w", err)
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // G304: the transcript path is derived by this fake from its own session id and home
	if err != nil {
		return fmt.Errorf("open transcript: %w", err)
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil && err == nil {
			err = fmt.Errorf("close transcript: %w", closeErr)
		}
	}()

	encoded, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("encode transcript entry: %w", err)
	}
	if _, err := file.Write(append(encoded, '\n')); err != nil {
		return fmt.Errorf("write transcript entry: %w", err)
	}
	return nil
}

func lastMessage(path string) (string, error) {
	file, err := os.Open(path) //nolint:gosec // G304: the transcript path is derived by this fake from its own session id and home
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("open transcript: %w", err)
	}
	defer func() { _ = file.Close() }() // read-only handle: Close cannot lose data

	var last string
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			continue
		}
		var entry transcriptEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			return "", fmt.Errorf("decode transcript entry: %w", err)
		}
		if prompt := entry.prompt(); prompt != "" {
			last = prompt // name and reply records carry no prompt and never replace one
		}
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("read transcript: %w", err)
	}
	return last, nil
}

func parse(args []string) (options, error) {
	var result options
	var message []string
	for index := 0; index < len(args); index++ {
		argument := args[index]
		if argument == "--" {
			message = append(message, args[index+1:]...) // Remaining positional prompt text is accepted by Claude.
			break
		}
		if len(argument) <= 1 || argument[0] != '-' {
			message = append(message, argument)
			continue
		}
		next, err := result.applyAt(args, index)
		if err != nil {
			return result, err
		}
		index = next
	}
	result.message = strings.Join(message, " ")
	return result, nil
}

// applyAt applies the option at args[index] -- the attached
// "--name=value" form (R268) or a "--option value" pair -- and returns the
// index of the last argument it consumed.
func (o *options) applyAt(args []string, index int) (int, error) {
	argument := args[index]
	if flag, value, attached := strings.Cut(argument, "="); attached && flag == "--name" {
		return index, o.apply(flag, value)
	}
	if index+1 == len(args) {
		return index, fmt.Errorf("option %q requires a value", argument)
	}
	return index + 1, o.apply(argument, args[index+1])
}

// apply validates one "--option value" pair and records it.
func (o *options) apply(argument, value string) error {
	switch argument {
	case "--session-id":
		return setUUIDOption(&o.sessionID, argument, value)
	case "--resume":
		return setUUIDOption(&o.resume, argument, value)
	case "--permission-mode":
		if !permissionModes[value] {
			return fmt.Errorf("invalid value for --permission-mode: %q", value)
		}
		o.permissionMode = value
	case "--name", "-n":
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("invalid value for %s: blank name", argument)
		}
		o.name = value
	case "--settings":
		if _, err := hookCommands(value); err != nil {
			return fmt.Errorf("invalid --settings: %w", err)
		}
		o.settings = value
	default:
		return fmt.Errorf("unknown option %q", argument)
	}
	return nil
}

// setUUIDOption records a UUID-valued option.
func setUUIDOption(target *string, argument, value string) error {
	if err := validUUID(argument, value); err != nil {
		return err
	}
	*target = value
	return nil
}

var supportedHookEvents = map[string]bool{
	"SessionStart":     true,
	"UserPromptSubmit": true,
	"Notification":     true,
	"Stop":             true,
	"StopFailure":      true,
	"SessionEnd":       true,
}

type fixtureCommand struct {
	Command string         `json:"command"`
	Event   string         `json:"event"`
	Payload map[string]any `json:"payload"`
	Name    string         `json:"name"`
	// OldConversationID and NewConversationID are used only by the "resume"
	// command (see runCommands): the in-session resume end/start pair that
	// SPEC Phase 2b-2 requirement 43's SessionEnd taxonomy exercises. If
	// NewConversationID is empty, a fresh UUID is generated so a scenario
	// does not have to invent one itself.
	OldConversationID string `json:"old_session_id"`
	NewConversationID string `json:"new_session_id"`
}

type claudeSettings struct {
	Hooks map[string][]struct {
		Hooks []struct {
			Type    string `json:"type"`
			Command string `json:"command"`
		} `json:"hooks"`
	} `json:"hooks"`
}

func hookCommands(raw string) (map[string]string, error) {
	if raw == "" {
		return nil, nil
	}
	var settings claudeSettings
	if err := json.Unmarshal([]byte(raw), &settings); err != nil {
		return nil, err
	}
	commands := make(map[string]string)
	for event, groups := range settings.Hooks {
		for _, group := range groups {
			for _, hook := range group.Hooks {
				if hook.Type == "command" && hook.Command != "" {
					commands[event] = hook.Command
					break
				}
			}
		}
	}
	return commands, nil
}

// runCommands is the pane-side control surface used by black-box scenarios. Each
// input line asks the fake agent to fire an injected hook or render a corpus file.
// Hook subprocesses inherit the fake agent's environment, exactly as a Claude hook
// does; the harness does not invoke deck _hook itself.
func runCommands(input io.Reader, stdout, stderr io.Writer, rawSettings, fixtureDirectory string) error {
	return runCommandsNamed(input, stdout, stderr, rawSettings, fixtureDirectory, nil)
}

// runCommandsNamed is runCommands for a fake that also keeps a session name
// (names.go); a nil sessionNames keeps no name.
func runCommandsNamed(input io.Reader, stdout, stderr io.Writer, rawSettings, fixtureDirectory string, sessionNames *names) error {
	commands, err := hookCommands(rawSettings)
	if err != nil {
		return fmt.Errorf("decode hook settings: %w", err)
	}
	scanner := bufio.NewScanner(input)
	var paste pasteDecoder
	composer := newComposer(input, stdout)
	composer.draw("")
	for scanner.Scan() {
		decoded := paste.line(scanner.Text())
		if decoded.pending {
			continue
		}
		done, err := runInputLine(stdout, stderr, commands, fixtureDirectory, sessionNames, decoded)
		if err != nil {
			return err
		}
		if done {
			return nil
		}
		composer.draw(decoded.text)
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("read command: %w", err)
	}
	return nil
}

// composerPrompt is the fake's empty composer: what is typed next is echoed
// after it, so deck reads a typed command on the composer's line (R538).
const composerPrompt = "> "

// composer draws the fake's composer under what it has printed. A fixture
// command puts up a screen of its own, which holds its composer or none: from
// then on nothing is drawn under it until something is typed again.
type composer struct {
	out        io.Writer
	screenIsUp bool
}

// newComposer draws on stdout when input is a terminal, which echoes what is
// typed after the prompt, and nowhere otherwise.
func newComposer(input io.Reader, stdout io.Writer) *composer {
	if file, ok := input.(*os.File); ok && term.IsTerminal(file.Fd()) {
		return &composer{out: stdout}
	}
	return &composer{out: io.Discard}
}

// draw follows the input line that was just handled.
func (c *composer) draw(line string) {
	var request fixtureCommand
	if json.Unmarshal([]byte(line), &request) != nil {
		c.screenIsUp = false
	} else if request.Command == "fixture" {
		c.screenIsUp = true
	}
	if !c.screenIsUp {
		say(c.out, composerPrompt)
	}
}

// runInputLine acts on one decoded input line: an extra submit, a rename, a
// typed prompt or a JSON pane command. done reports an "exit" command.
func runInputLine(stdout, stderr io.Writer, commands map[string]string, fixtureDirectory string, sessionNames *names, decoded pasteLine) (done bool, err error) {
	line := decoded.text
	if decoded.extraSubmit {
		return false, sessionNames.recordPrompt(extraSubmitMarker)
	}
	if name, ok := typedRename(line); ok {
		return false, sessionNames.rename(name)
	}
	if prompt, ok := typedPrompt(line); ok {
		return false, submitTypedPrompt(stdout, stderr, commands, sessionNames, prompt)
	}
	var request fixtureCommand
	if err := json.Unmarshal([]byte(line), &request); err != nil {
		return false, fmt.Errorf("decode command: %w", err)
	}
	return runCommand(stdout, stderr, commands, fixtureDirectory, request, sessionNames)
}

// runCommand executes one pane command; done reports that the command was
// "exit" and the command loop must end with a clean status.
func runCommand(stdout, stderr io.Writer, commands map[string]string, fixtureDirectory string, request fixtureCommand, sessionNames *names) (done bool, err error) {
	if handled, err := sessionNames.nameCommand(request); handled {
		return false, err
	}
	switch request.Command {
	case "fixture":
		return false, renderFixture(stdout, fixtureDirectory, request.Name)
	case "hook":
		return false, runHookCommand(stdout, stderr, commands, request, sessionNames)
	case "resume":
		return false, fireResumePair(stdout, stderr, commands, request)
	case "exit":
		// Ends the command loop (and, via the caller's exec-replaced wrapper
		// script, this process) with a clean status 0 exit -- the
		// pane-side control a scenario reaches for when it needs this
		// fixture's own tmux pane to actually disappear (deck's
		// remain-on-exit=failed destroys a zero-exit pane and, with it,
		// the session), rather than merely posing a terminal status
		// while the pane a real hook subprocess is independent of stays
		// alive underneath it.
		return true, nil
	default:
		return false, fmt.Errorf("unknown command %q", request.Command)
	}
}

// runHookCommand executes the "hook" pane command: a UserPromptSubmit first
// flushes any pending session name, a Stop first releases a reply held for
// it (FAKE_CLAUDE_REPLY_ON_STOP), and the hook then fires with the payload
// annotated by the session's name state.
func runHookCommand(stdout, stderr io.Writer, commands map[string]string, request fixtureCommand, sessionNames *names) error {
	if request.Payload == nil {
		request.Payload = make(map[string]any)
	}
	switch request.Event {
	case "UserPromptSubmit":
		if err := sessionNames.flush(); err != nil {
			return err
		}
	case "Stop":
		if err := sessionNames.releaseReply(); err != nil {
			return err
		}
	}
	sessionNames.annotate(request.Event, request.Payload)
	return fireHook(stdout, stderr, commands, request.Event, request.Payload)
}

// fireResumePair implements the pane-side command that exercises requirement
// 43's in-session resume taxonomy: it fires SessionEnd reason=resume for the
// conversation named by OldConversationID, immediately followed by
// SessionStart reason=resume for a NEW conversation id (NewConversationID, or
// a freshly generated UUID if that is left empty), in the same pane -- the
// tmux session, the pane and this process all survive, exactly as a resumed
// Claude Code session does. It announces the id it picked on stdout so a
// scenario driving a scripted "resume" command without naming its own new id
// can still fire a later Stop/Notification for the right conversation.
func fireResumePair(stdout, stderr io.Writer, commands map[string]string, request fixtureCommand) error {
	if request.OldConversationID == "" {
		return errors.New(`"resume" command requires "old_session_id"`)
	}
	newID := request.NewConversationID
	if newID == "" {
		newID = uuid.NewString()
	}
	if err := fireHook(stdout, stderr, commands, "SessionEnd", map[string]any{"session_id": request.OldConversationID, "reason": "resume"}); err != nil {
		return err
	}
	if err := fireHook(stdout, stderr, commands, "SessionStart", map[string]any{"session_id": newID, "reason": "resume"}); err != nil {
		return err
	}
	sayf(stdout, "fake-claude resume: %s -> %s\n", request.OldConversationID, newID)
	return nil
}

// fireHook fires event's injected --settings command with payload on its
// stdin, exactly as runCommands's "hook" pane command always has: the
// subprocess inherits this fixture's own (deck-injected) environment and is
// invoked directly, never via "deck _hook". It is shared by the plain "hook"
// command and by fireResumePair's SessionEnd/SessionStart pair so both paths
// have identical, single-sourced hook-firing behaviour.
func fireHook(stdout, stderr io.Writer, commands map[string]string, event string, payload map[string]any) error {
	if !supportedHookEvents[event] {
		return fmt.Errorf("unsupported hook event %q", event)
	}
	command := commands[event]
	if command == "" {
		return fmt.Errorf("hook event %q was not injected in --settings", event)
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
	process := exec.Command("sh", "-c", command) //nolint:gosec // G204: a hook command is the shell line deck itself wrote into the agent's settings, run as the real agent would
	process.Stdin = bytes.NewReader(append(encoded, '\n'))
	process.Stdout = stdout
	process.Stderr = stderr
	if err := process.Run(); err != nil {
		return fmt.Errorf("fire %s hook: %w", event, err)
	}
	sayf(stdout, "fake-claude hook fired: %s\n", event)
	return nil
}

// renderFixture copies the named corpus file without adding a marker or newline.
// This lets probe golden tests and pane-driven scenarios consume identical bytes.
func renderFixture(output io.Writer, directory, name string) error {
	if directory == "" {
		return errors.New("FAKE_AGENT_FIXTURE_DIR is not set")
	}
	if name == "" || !filepath.IsLocal(name) {
		return fmt.Errorf("invalid fixture name %q", name)
	}
	contents, err := os.ReadFile(filepath.Join(directory, name)) //nolint:gosec // G304: name is checked filepath.IsLocal just above, so it stays inside the fixture directory
	if err != nil {
		return fmt.Errorf("read fixture %q: %w", name, err)
	}
	if _, err := output.Write(contents); err != nil {
		return fmt.Errorf("render fixture %q: %w", name, err)
	}
	return nil
}

// runRepaintFixture is a dedicated, self-contained mode (mutually exclusive
// with the argv-parsing banner flow, the commands loop and the silent-fixture
// mode above) that exists purely to give a scenario a selectable, observable
// repaint behaviour (requirement 1 / II-1). It never terminates on its own;
// it exits when stdin reaches EOF, exactly like the other blocking modes in
// this file, so the harness's normal teardown (closing/killing the pane)
// still works.
func runRepaintFixture(mode string, stdin io.Reader, stdout io.Writer) error {
	if mode != repaintModeSigwinch && mode != repaintModeKeystroke && mode != repaintModeNever {
		return fmt.Errorf("invalid %s %q: want %q, %q or %q", repaintModeEnvironment, mode, repaintModeSigwinch, repaintModeKeystroke, repaintModeNever)
	}

	// A real full-screen coding agent draws its own representation of
	// typed input rather than relying on the tty's own local echo (PRD
	// phase3b requirement 49 states plainly that a frozen agent's frame
	// is "byte-identical before and after typing" -- true only if the
	// tty itself never echoes the keystroke back on deck's behalf).
	// disableStdinEcho is a no-op unless stdin is a real *os.File backed
	// by an actual tty (every unit test in this package drives
	// watchAndRepaint directly over a plain io.Pipe, never this
	// function, so none of them are affected).
	disableStdinEcho(stdin)

	// Registered here, synchronously, before any goroutine starts reading from
	// the (buffered, capacity-1) channel: a SIGWINCH delivered any time after
	// this call returns is queued in the channel regardless of whether a
	// consumer has started selecting on it yet, so there is no race between
	// "registration happened" and "the test's signal arrives" (watchAndRepaint
	// below is what a test drives directly, with its own Notify call made the
	// same way, to keep that guarantee visible at the call site).
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGWINCH)
	defer signal.Stop(signals)
	return watchAndRepaint(mode, stdin, stdout, signals)
}

// disableStdinEcho turns off local ECHO/ECHONL on stdin's own tty, when
// stdin is in fact a real tty -- a bare unix.IoctlGetTermios error
// (stdin is a pipe, a regular file, or otherwise not a tty) degrades to a
// silent no-op rather than an error, since neither case is a fixture
// misconfiguration worth failing the process over. Only ECHO/ECHONL are
// cleared; every other terminal mode (canonical line editing, signal
// generation, etc.) is left exactly as the pty already had it, since
// this fixture reads a byte at a time from a raw pipe-pane stream and
// has no need to change anything else about how the kernel line
// discipline behaves.
func disableStdinEcho(stdin io.Reader) {
	file, ok := stdin.(*os.File)
	if !ok {
		return
	}
	fd := int(file.Fd())
	term, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return
	}
	term.Lflag &^= unix.ECHO | unix.ECHONL
	_ = unix.IoctlSetTermios(fd, unix.TCSETS, term)
}

// watchAndRepaint is runRepaintFixture's behaviour with signal registration
// factored out, so a test can register its own channel (guaranteeing no race
// against the signal it is about to send) and drive this loop directly.
func watchAndRepaint(mode string, stdin io.Reader, stdout io.Writer, signals <-chan os.Signal) error {
	painter := &repainter{mode: mode, stdout: stdout}
	done := make(chan struct{})
	defer close(done)
	go painter.watchSignals(signals, done)

	buffer := make([]byte, 4096)
	for {
		n, err := stdin.Read(buffer)
		if n > 0 {
			painter.onInput()
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

// repainter is the state watchAndRepaint's two concurrent loops share: the
// repaint counter and, in keystroke mode, the remembered SIGWINCH.
type repainter struct {
	mode   string
	stdout io.Writer

	mu      sync.Mutex
	counter int
	pending bool
}

func (r *repainter) repaint() {
	r.mu.Lock()
	r.counter++
	n := r.counter
	r.mu.Unlock()
	sayf(r.stdout, "repaint #%d\n", n)
}

// watchSignals reacts to each SIGWINCH according to the mode until done closes.
func (r *repainter) watchSignals(signals <-chan os.Signal, done <-chan struct{}) {
	for {
		select {
		case <-signals:
			r.onSignal()
		case <-done:
			return
		}
	}
}

func (r *repainter) onSignal() {
	switch r.mode {
	case repaintModeSigwinch:
		r.repaint()
	case repaintModeKeystroke:
		// Ignore the SIGWINCH itself; remember it happened so the
		// next byte read from stdin (a forwarded keystroke) triggers
		// the repaint instead.
		r.mu.Lock()
		r.pending = true
		r.mu.Unlock()
	case repaintModeNever:
		// Never repaints, whatever arrives.
	}
}

// onInput repaints once if a SIGWINCH is waiting for the next keystroke.
func (r *repainter) onInput() {
	if r.mode != repaintModeKeystroke {
		return
	}
	r.mu.Lock()
	fire := r.pending
	r.pending = false
	r.mu.Unlock()
	if fire {
		r.repaint()
	}
}

// renderThenFallSilent renders the named fixture exactly once and then blocks
// forever, producing no further output of any kind (requirement 5). It reads
// stdin to end-of-file rather than selecting on a channel, so the blocking
// call is a real syscall wait tied to the pane's own lifetime -- when the
// pane is killed and the pty closes, the read returns and this process exits
// cleanly, exactly like a real agent idling for input that never arrives.
func renderThenFallSilent(input io.Reader, output io.Writer, directory, name string) error {
	if err := renderFixture(output, directory, name); err != nil {
		return err
	}
	_, err := io.Copy(io.Discard, input)
	return err
}

func validUUID(name, value string) error {
	if _, err := uuid.Parse(value); err != nil {
		return fmt.Errorf("invalid UUID for %s: %q", name, value)
	}
	return nil
}

// startSizeRecorder appends this process's initial terminal size, and then
// every subsequent SIGWINCH-observed size, to $DECK_HOME/log/fake-claude-sizes.log,
// one "COLSxROWS" line per observation (requirement 4). Sizes are always
// read from the kernel via the pane's own pty, never inferred from
// COLUMNS/LINES or any other environment hint.
//
// Like transcript persistence above, this is best-effort scaffolding around
// the fixture's real observable contract: an unresolved DECK_HOME, or a
// stdout that is not a terminal (for example, a unit test), degrades to "no
// recording" rather than a fixture crash. The returned stop function releases
// the signal handler and its goroutine; it does not need to run before the
// process exits, only before a test process reuses this fixture's code in a
// loop.
func startSizeRecorder(getenv func(string) string) func() {
	path := sizesLogPath(getenv)
	countPath := sigwinchCountPath(getenv)
	if path == "" && countPath == "" {
		return func() {}
	}
	if path != "" {
		recordSize(path)
	}

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGWINCH)
	done := make(chan struct{})
	go func() {
		var count int64
		for {
			select {
			case <-signals:
				if path != "" {
					recordSize(path)
				}
				if countPath != "" {
					count++
					recordSigwinchCount(countPath, count)
				}
			case <-done:
				return
			}
		}
	}()
	return func() {
		signal.Stop(signals)
		close(done)
	}
}

// sizesLogPath resolves the size-log path under DECK_HOME, or "" when
// DECK_HOME is not set (a bare invocation with no deck-managed environment).
func sizesLogPath(getenv func(string) string) string {
	home := getenv("DECK_HOME")
	if home == "" {
		return ""
	}
	return filepath.Join(home, "log", sizesLogName)
}

// sigwinchCountPath resolves the SIGWINCH-count path under DECK_HOME,
// identically to sizesLogPath, or "" when DECK_HOME is not set.
func sigwinchCountPath(getenv func(string) string) string {
	home := getenv("DECK_HOME")
	if home == "" {
		return ""
	}
	return filepath.Join(home, "log", sigwinchCountName)
}

// recordSigwinchCount overwrites path with total as a bare decimal integer,
// via write-to-temp-then-rename, exactly as cmd/deck's inputcount_hook.go
// writeInputCount does for the same reason: a concurrent reader (the test
// harness polling this file) must never observe a partially written value.
// Any failure is silently swallowed -- counting is scaffolding for a test
// harness, never part of this fixture's observable contract.
func recordSigwinchCount(path string, total int64) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".fake-claude-sigwinch-count-*")
	if err != nil {
		return
	}
	name := tmp.Name()
	_, writeErr := fmt.Fprint(tmp, strconv.FormatInt(total, 10))
	closeErr := tmp.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(name) // best-effort cleanup of the scratch file
		return
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name) // best-effort cleanup of the scratch file
	}
}

// recordSize reads the current size of this process's own controlling
// terminal (its pty slave, inherited as stdout) and appends it to path. Any
// failure (no controlling terminal, an unwritable path) is silently
// swallowed: recording is scaffolding, never the fixture's observable
// contract.
func recordSize(path string) {
	rows, cols, err := pty.Getsize(os.Stdout)
	if err != nil {
		return
	}
	appendSizeLine(path, rows, cols)
}

// appendSizeLine appends one "COLSxROWS" line to path, creating its directory
// and the file as needed; recordSize's best-effort contract applies, so every
// failure is swallowed.
func appendSizeLine(path string, rows, cols int) {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // G304: the size-log path is an environment knob of this test double, set by the test that launches it
	if err != nil {
		return
	}
	defer func() { _ = file.Close() }() // recording is scaffolding; see the doc comment
	sayf(file, "%dx%d\n", cols, rows)
}

func configuredExitCode(value string) (int, error) {
	if value == "" {
		return 0, nil
	}
	code, err := strconv.Atoi(value)
	if err != nil || code < 0 || code > 125 {
		return 0, errors.New("FAKE_CLAUDE_EXIT_CODE must be an integer from 0 through 125")
	}
	return code, nil
}

const helpText = `Fake Claude Code fixture

Usage: fake-claude [options] [prompt]

Options:
  --session-id <uuid>             Use a UUID assigned by the caller.
  --resume <uuid>                 Resume a UUID conversation.
  --permission-mode <mode>        One of: manual, plan, acceptEdits, auto, dontAsk, bypassPermissions.
  --settings <json>               Accept Claude-compatible per-session hook settings.
  --help, -h                      Show this help.

Set FAKE_CLAUDE_EXIT_CODE to an integer from 0 through 125 to control this fixture's exit status.
Set FAKE_CLAUDE_FIXTURE=<name> to render that fixture from FAKE_AGENT_FIXTURE_DIR verbatim and
then produce no further output (this process idles forever, exactly like a real agent waiting
for input that never arrives). Mutually exclusive with FAKE_CLAUDE_COMMANDS's interactive loop.
Set FAKE_CLAUDE_REPAINT_MODE=sigwinch|keystroke|never to switch this fixture into a dedicated
repaint-observation mode (mutually exclusive with FAKE_CLAUDE_FIXTURE and FAKE_CLAUDE_COMMANDS):
it prints no banner and reads no commands, it only ever writes "repaint #N" lines to the pane
per the selected behaviour (sigwinch: on every SIGWINCH; keystroke: on the next byte read from
stdin after a SIGWINCH; never: not at all) until stdin reaches EOF.
Set FAKE_CLAUDE_REPLY_ON_STOP=1 to write the reply to the launch prompt to the transcript when
a Stop hook command is fired (rather than at launch), so the turn reads unanswered until then.
Set FAKE_CLAUDE_COMMANDS=1 to read newline-delimited commands from the pane. A hook
command has the form {"command":"hook","event":"SessionStart","payload":{...}}.
It invokes that event's command from --settings with the payload on stdin and with
this process's injected environment; it never calls deck _hook directly. A fixture
command has the form {"command":"fixture","name":"claude/running-no-shell.txt"} and copies
that file from FAKE_AGENT_FIXTURE_DIR to the pane without changing its bytes.
An exit command has the form {"command":"exit"} and ends the loop (and, via
the wrapper's exec, this process) with a clean status 0 exit -- the pane-side
control for a scenario that needs this fixture's own tmux pane to actually
disappear rather than merely pose a terminal status while the pane stays alive.
A resume command has the form {"command":"resume","old_session_id":"<uuid>",
"new_session_id":"<uuid, optional>"} and fires SessionEnd reason=resume for
old_session_id immediately followed by SessionStart reason=resume for
new_session_id (a fresh UUID is generated and announced on stdout as
"fake-claude resume: <old> -> <new>" if new_session_id is omitted), both via
the same injected --settings commands the "hook" command uses, in the same
pane: the tmux session, the pane and this process all survive, exactly like a
real in-session Claude Code resume.

When $HOME is set and writable, trailing prompt text given with --session-id or
--resume is appended to a per-conversation transcript at the real Claude Code
path and naming convention ($HOME/.claude/projects/<escaped-cwd>/<id>.jsonl),
and --resume replays that conversation's own last recorded message before
accepting any new one.
`
