// Command fake-pi is a deterministic, black-box test fixture for the pi coding
// agent. It intentionally implements only the pi flags deck uses. It has no
// deck-specific IPC or status channel: observable behavior is its terminal
// output and eventual process exit, just as it is for the real CLI.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"

	"github.com/n-orlov/deck/internal/agent"
)

const (
	exitCodeEnvironment         = "FAKE_PI_EXIT_CODE"
	commandsEnvironment         = "FAKE_PI_COMMANDS"
	fixtureDirectoryEnvironment = "FAKE_AGENT_FIXTURE_DIR"
	// silentFixtureEnvironment names a fixture (relative to
	// FAKE_AGENT_FIXTURE_DIR) to render verbatim and then go silent forever
	// (requirement 5), identical in contract to cmd/fake-claude's own knob of
	// the same purpose.
	silentFixtureEnvironment = "FAKE_PI_FIXTURE"
	// sizesLogName is where this fixture appends its initial terminal size
	// and every SIGWINCH-observed size, one "COLSxROWS" line per observation
	// (SPEC Phase 2b-1 requirement 4).
	sizesLogName = "fake-pi-sizes.log"
	// sigwinchCountName is where this fixture overwrites the exact running
	// total of SIGWINCH signals it has received, identical in mechanism and
	// contract to cmd/fake-claude's own copy of this constant (requirement
	// 11 / II-2's exact count, distinct from and never derived from the
	// sizes log above).
	sigwinchCountName = "fake-pi-sigwinch-count"
	// repaintModeEnvironment selects this fixture's repaint behaviour
	// (PRD phase3b-interactive-preview.md requirement 1 / II-1), identical in
	// contract to cmd/fake-claude's own knob of the same purpose: see
	// runRepaintFixture below.
	repaintModeEnvironment = "FAKE_PI_REPAINT_MODE"
)

// Repaint modes for repaintModeEnvironment -- identical in meaning to
// cmd/fake-claude's own copy of these constants.
const (
	repaintModeSigwinch  = "sigwinch"
	repaintModeKeystroke = "keystroke"
	repaintModeNever     = "never"
)

type options struct {
	sessionID string
	approve   bool
	message   string
	// extension is the file named by -e/--extension: the deck-owned Pi
	// extension whose events become `deck _hook` calls (hook.go).
	extension string
	// name is the value of --name/-n: the session's display name (R261).
	name string
	// initialMessage is the value of the attached --deck-initial-message=<text>,
	// the flag deck's extension registers for a launch message that begins with
	// `-` (agent.PiInitialMessageFlag). Like pi, the fixture refuses it when no
	// extension is loaded, since nothing registered it.
	initialMessage *string
}

func main() {
	code, err := runWithIO(os.Args[1:], os.Stdin, os.Stdout, os.Getenv, os.Getwd)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fake-pi:", err)
		code = 2
	}
	os.Exit(code)
}

func run(args []string, stdout io.Writer, getenv func(string) string, getwd func() (string, error)) (int, error) {
	return runWithIO(args, os.Stdin, stdout, getenv, getwd)
}

// isHelpRequest reports whether args is exactly one --help or -h.
func isHelpRequest(args []string) bool {
	return len(args) == 1 && (args[0] == "--help" || args[0] == "-h")
}

// serveCommands runs the pane-command loop with the extension hooks. The
// control file opens at the "start" command (session_start) and goes at the
// end (session_shutdown).
func serveCommands(opts options, stdin io.Reader, stdout io.Writer, getenv func(string) string, getwd func() (string, error)) error {
	out := &lockedWriter{w: stdout}
	hooks := newExtensionHooks(opts, getenv).withSession(opts, getenv, getwd)
	defer hooks.close()
	if err := hooks.firePrompt(out, opts.message); err != nil {
		return err
	}
	return runCommands(stdin, out, getenv(fixtureDirectoryEnvironment), hooks)
}

func runWithIO(args []string, stdin io.Reader, stdout io.Writer, getenv func(string) string, getwd func() (string, error)) (int, error) {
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

	opts, err := parse(args)
	if err != nil {
		return 0, err
	}

	encoded, err := json.Marshal(args)
	if err != nil {
		return 0, fmt.Errorf("encode argv: %w", err)
	}

	return playLaunch(opts, encoded, stdin, stdout, getenv, getwd)
}

// playLaunch records the launch name, announces the launch, plays the pane
// commands and the launch's own prompt, and persists the transcript.
func playLaunch(opts options, encoded []byte, stdin io.Reader, stdout io.Writer, getenv func(string) string, getwd func() (string, error)) (int, error) {
	recordLaunchName(opts, getenv, getwd)

	announceLaunch(stdout, opts, encoded)

	if getenv(commandsEnvironment) == "1" {
		if err := serveCommands(opts, stdin, stdout, getenv, getwd); err != nil {
			return 0, err
		}
	} else if err := newExtensionHooks(opts, getenv).firePrompt(stdout, opts.message); err != nil {
		return 0, err
	}

	if err := replayAndRecord(opts, getenv, getwd, stdout); err != nil {
		// Transcript persistence is best-effort scaffolding around the fixture's
		// real observable contract (the banner, argv record, and exit status);
		// an unwritable HOME must not turn an otherwise-accepted invocation into
		// a fixture crash. Identical reasoning to cmd/fake-claude's own copy of
		// this guard.
		fmt.Fprintln(os.Stderr, "fake-pi: transcript unavailable:", err)
	}

	return configuredExitCode(getenv(exitCodeEnvironment))
}

// announceLaunch prints the fixture's startup banner.
func announceLaunch(stdout io.Writer, opts options, encodedArgv []byte) {
	// Keep this output deliberately small and deterministic so a real
	// terminal/pane assertion can prove both that the fixture started and
	// which argv reached it.
	sayln(stdout, "Fake pi")
	sayf(stdout, "fake-pi argv: %s\n", encodedArgv)
	if opts.sessionID != "" {
		// pi uses the same --session-id flag for both launch and resume: the
		// id is caller-assigned, and pi creates the conversation if it does
		// not already exist.
		sayf(stdout, "fake-pi session-id: %s\n", opts.sessionID)
	}
	if opts.approve {
		sayln(stdout, "fake-pi approve: true")
	}
	if opts.name != "" {
		sayf(stdout, "fake-pi name: %s\n", opts.name)
	}
	if opts.extension != "" {
		sayf(stdout, "fake-pi extension: %s\n", opts.extension)
	}
}

// replayAndRecord implements the per-conversation transcript persisted at the
// real pi CLI's on-disk path/naming convention (see transcriptDir and
// createTranscript below for the convention itself and its provenance).
// Unlike Claude Code's separate --session-id/--resume flags, pi reuses a
// single --session-id flag for both creating and resuming a conversation
// (see the comment where opts.sessionID is echoed above), so "resuming" here
// means the caller passed a --session-id that already has a transcript file
// on disk: this fixture then replays that conversation's own last recorded
// message before appending anything new, exactly as cmd/fake-claude's
// --resume path does.
func replayAndRecord(opts options, getenv func(string) string, getwd func() (string, error), stdout io.Writer) error {
	if opts.sessionID == "" {
		return nil
	}

	dir, err := transcriptDir(getenv, getwd)
	if err != nil {
		return err
	}
	if dir == "" {
		return nil
	}

	path, err := resumeOrCreateTranscript(dir, opts.sessionID, getwd, stdout)
	if err != nil {
		return err
	}

	if opts.message != "" {
		if err := appendMessage(path, opts.message); err != nil {
			return err
		}
		if err := appendReply(path, opts.message); err != nil {
			return err
		}
	}
	return nil
}

// resumeOrCreateTranscript returns the conversation's transcript path: an
// existing transcript has its last message replayed to stdout, otherwise a new
// one is created (header only) for the current working directory.
func resumeOrCreateTranscript(dir, conversationID string, getwd func() (string, error), stdout io.Writer) (string, error) {
	path, err := findExistingTranscript(dir, conversationID)
	if err != nil {
		return "", err
	}
	if path != "" {
		last, err := lastMessage(path)
		if err != nil {
			return "", err
		}
		if last != "" {
			sayf(stdout, "fake-pi replay: %s\n", last)
		}
		return path, nil
	}
	cwd, err := getwd()
	if err != nil {
		return "", fmt.Errorf("resolve cwd: %w", err)
	}
	return createTranscript(dir, conversationID, cwd)
}

// transcriptDir returns pi's own session-storage directory for the current
// working directory: $HOME/.pi/agent/sessions/--<encoded-cwd>--, per pi's
// documented layout (docs/session-format.md's "File Location" section,
// ~/.pi/agent/sessions/--<path>--/<timestamp>_<uuid>.jsonl) and confirmed by
// running a real pi 0.84.1 binary (see docs/reports/phase3-fake-pi-transcript-provenance.md for
// the capture). Returns "" when HOME is unset, exactly like
// cmd/fake-claude's transcriptPath degrading to "no transcript" rather than
// erroring: replay/record is best-effort, not the fixture's core observable
// contract.
func transcriptDir(getenv func(string) string, getwd func() (string, error)) (string, error) {
	home := getenv("HOME")
	if home == "" {
		return "", nil
	}
	cwd, err := getwd()
	if err != nil {
		return "", fmt.Errorf("resolve cwd: %w", err)
	}
	return filepath.Join(home, ".pi", "agent", "sessions", encodeCwd(cwd)), nil
}

// encodeCwd reproduces pi's own encoding exactly (pi-mono's
// session-manager.ts getDefaultSessionDirPath: strip a single leading "/" or
// "\\", then replace every remaining "/", "\\" or ":" with "-", and wrap the
// result in a literal "--" prefix/suffix).
func encodeCwd(cwd string) string {
	trimmed := cwd
	if len(trimmed) > 0 && (trimmed[0] == '/' || trimmed[0] == '\\') {
		trimmed = trimmed[1:]
	}
	replaced := strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == ':' {
			return '-'
		}
		return r
	}, trimmed)
	return "--" + replaced + "--"
}

// findExistingTranscript looks for a file already ending in "_<conversationID>.jsonl"
// in dir. Real pi's filename embeds a creation timestamp that a caller who
// only knows the conversation id cannot predict, so resuming means globbing
// for the id suffix rather than recomputing the exact name (this fixture's
// stand-in for what a real deck adapter's TranscriptPaths lookup will also
// have to do).
func findExistingTranscript(dir, conversationID string) (string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read transcript directory: %w", err)
	}
	suffix := "_" + conversationID + ".jsonl"
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), suffix) {
			return filepath.Join(dir, entry.Name()), nil
		}
	}
	return "", nil
}

// createTranscript creates a new transcript file named exactly as real pi
// names one (<fileTimestamp>_<conversationID>.jsonl, fileTimestamp being an
// ISO-8601 UTC timestamp with every ":" and "." replaced by "-") and writes
// its session header line, mirroring the header a real pi always writes
// immediately on session creation (observed in the capture recorded in
// docs/reports/phase3-fake-pi-transcript-provenance.md), before any message exists.
func createTranscript(dir, conversationID, cwd string) (string, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", fmt.Errorf("create transcript directory: %w", err)
	}
	now := time.Now().UTC()
	stamp := strings.NewReplacer(":", "-", ".", "-").Replace(now.Format("2006-01-02T15:04:05.000Z"))
	path := filepath.Join(dir, stamp+"_"+conversationID+".jsonl")

	header := map[string]any{
		"type":      "session",
		"version":   3,
		"id":        conversationID,
		"timestamp": now.Format("2006-01-02T15:04:05.000Z"),
		"cwd":       cwd,
	}
	encoded, err := json.Marshal(header)
	if err != nil {
		return "", fmt.Errorf("encode transcript header: %w", err)
	}
	if err := os.WriteFile(path, append(encoded, '\n'), 0o600); err != nil {
		return "", fmt.Errorf("write transcript header: %w", err)
	}
	return path, nil
}

type transcriptEntry struct {
	Message string `json:"message"`
}

func appendMessage(path, message string) error {
	return appendJSON(path, transcriptEntry{Message: message})
}

// appendJSON appends one JSON object as a line of the transcript at path.
func appendJSON(path string, record any) (err error) {
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644) //nolint:gosec // G304: the transcript path is derived by this fake from its own session id and home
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
			continue // The header line has no "message" field; skip lines that are not message entries.
		}
		if entry.Message != "" {
			last = entry.Message
		}
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("read transcript: %w", err)
	}
	return last, nil
}

type fixtureCommand struct {
	Command string         `json:"command"`
	Name    string         `json:"name"`
	Event   string         `json:"event"`
	Payload map[string]any `json:"payload"`
}

// runCommand plays one pane command.
func runCommand(request fixtureCommand, output io.Writer, fixtureDirectory string, hooks extensionHooks) error {
	switch request.Command {
	case "fixture":
		return renderFixture(output, fixtureDirectory, request.Name)
	case "hook":
		return hooks.fire(output, request.Event, request.Payload)
	case "name":
		return hooks.setName(output, request.Name)
	case "start":
		return hooks.start(output)
	case "dialog":
		return hooks.openDialog(output, request.Name)
	case "answer":
		return hooks.answerDialog(output, request.Name)
	default:
		return fmt.Errorf("unknown command %q", request.Command)
	}
}

// decodeCommand decodes one JSON pane command.
func decodeCommand(line []byte, request *fixtureCommand) error {
	if err := json.Unmarshal(line, request); err != nil {
		return fmt.Errorf("decode command: %w", err)
	}
	return nil
}

func runCommands(input io.Reader, output io.Writer, fixtureDirectory string, hooks extensionHooks) error {
	scanner := bufio.NewScanner(input)
	for scanner.Scan() {
		request, err := commandFor(scanner.Bytes(), hooks)
		if err != nil {
			return err
		}
		if err := runCommand(request, output, fixtureDirectory, hooks); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("read command: %w", err)
	}
	return nil
}

// renderFixture copies the named corpus file without adding a marker or newline.
// This lets probe golden tests and pane-driven scenarios consume identical bytes.
//
// fake-pi carries no fixture data of its own (requirement 38's derivation,
// task 008): named fixtures such as "pi/running.txt" and "pi/error.txt" are
// the exact same files internal/agent/probe_test.go's probeGoldens table
// pins and internal/agent/testdata/probes/pi-PROVENANCE.md documents as
// captures of a real pi binary. Pointing FAKE_AGENT_FIXTURE_DIR at
// internal/agent/testdata/probes (as features/status_probe_test.go and
// cmd/fake-pi/main_test.go's TestRenderedFixturesProbeToTheRealPiVerdict both
// do) is therefore sufficient for a fake-pi pane to probe to the same
// verdict a real pi pane would — there is no second corpus to keep in sync.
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

// renderThenFallSilent renders the named fixture exactly once and then blocks
// forever, producing no further output of any kind (requirement 5), for the
// identical reason and by the identical mechanism as cmd/fake-claude's own
// copy of this function.
func renderThenFallSilent(input io.Reader, output io.Writer, directory, name string) error {
	if err := renderFixture(output, directory, name); err != nil {
		return err
	}
	_, err := io.Copy(io.Discard, input)
	return err
}

// runRepaintFixture is identical in contract and mechanism to
// cmd/fake-claude's own copy of this function: a dedicated, self-contained
// mode (mutually exclusive with the argv/banner flow, the commands loop and
// the silent-fixture mode above) giving a scenario a selectable, observable
// repaint behaviour (requirement 1 / II-1). It exits when stdin reaches EOF.
func runRepaintFixture(mode string, stdin io.Reader, stdout io.Writer) error {
	if mode != repaintModeSigwinch && mode != repaintModeKeystroke && mode != repaintModeNever {
		return fmt.Errorf("invalid %s %q: want %q, %q or %q", repaintModeEnvironment, mode, repaintModeSigwinch, repaintModeKeystroke, repaintModeNever)
	}

	// Registered here, synchronously, before any goroutine starts reading from
	// the (buffered, capacity-1) channel: identical reasoning to
	// cmd/fake-claude's own copy of this split (see watchAndRepaint below,
	// which a test drives directly with its own Notify call made the same
	// way, to avoid a race against the signal it is about to send).
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGWINCH)
	defer signal.Stop(signals)
	return watchAndRepaint(mode, stdin, stdout, signals)
}

// watchAndRepaint is runRepaintFixture's behaviour with signal registration
// factored out, so a test can register its own channel and drive this loop
// directly, race-free.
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

// flagValue returns the argument after the option at args[index].
func flagValue(args []string, index int) (string, error) {
	if index+1 >= len(args) {
		return "", fmt.Errorf("option %q requires a value", args[index])
	}
	return args[index+1], nil
}

// valueOptions are the options that take a value, and where it goes.
var valueOptions = map[string]func(*options, string){
	"--session-id": func(o *options, v string) { o.sessionID = v },
	"-n":           func(o *options, v string) { o.name = v },
	"--name":       func(o *options, v string) { o.name = v },
	"-e":           func(o *options, v string) { o.extension = v },
	"--extension":  func(o *options, v string) { o.extension = v },
}

// parseOption consumes the option at args[index] if it is one the fixture
// knows. consumed is how many arguments it used (0 for a positional argument).
func parseOption(result *options, args []string, index int) (consumed int, err error) {
	argument := args[index]
	if flag, value, attached := strings.Cut(argument, "="); attached && flag == "--name" {
		valueOptions[flag](result, value) // the attached form (R268)
		return 1, nil
	}
	if value, attached := strings.CutPrefix(argument, initialMessageFlag+"="); attached {
		result.initialMessage = &value
		return 1, nil
	}
	if set, takesValue := valueOptions[argument]; takesValue {
		value, err := flagValue(args, index)
		if err != nil {
			return 0, err
		}
		set(result, value)
		return 2, nil
	}
	if argument == "--approve" {
		result.approve = true
		return 1, nil
	}
	if len(argument) > 1 && argument[0] == '-' {
		return 0, fmt.Errorf("unknown option %q", argument)
	}
	return 0, nil
}

func parse(args []string) (options, error) {
	var result options
	var message []string
	for index := 0; index < len(args); {
		if args[index] == "--" {
			message = append(message, args[index+1:]...) // Remaining positional prompt text is accepted by pi.
			break
		}
		consumed, err := parseOption(&result, args, index)
		if err != nil {
			return result, err
		}
		if consumed == 0 {
			message = append(message, args[index])
			consumed = 1
		}
		index += consumed
	}
	result.message = strings.Join(message, " ")
	return withInitialMessage(result)
}

// initialMessageFlag is the extension flag deck writes for a launch message
// that begins with `-`; pi itself has no `--`, so the fixture takes the same
// argument.
const initialMessageFlag = "--" + agent.PiInitialMessageFlag

// withInitialMessage makes the extension flag's value the launch's prompt. As
// pi does for an unregistered flag, it refuses the flag when no extension is
// loaded, and it refuses a launch that also carries a positional prompt.
func withInitialMessage(result options) (options, error) {
	if result.initialMessage == nil {
		return result, nil
	}
	if result.extension == "" {
		return result, fmt.Errorf("unknown option %q: no extension registers it", initialMessageFlag)
	}
	if result.message != "" {
		return result, fmt.Errorf("%s and a positional prompt were both given", initialMessageFlag)
	}
	result.message = *result.initialMessage
	return result, nil
}

// startSizeRecorder appends this process's initial terminal size, and then
// every subsequent SIGWINCH-observed size, to $DECK_HOME/log/fake-pi-sizes.log,
// one "COLSxROWS" line per observation (requirement 4). Sizes are always
// read from the kernel via the pane's own pty, never inferred from
// COLUMNS/LINES or any other environment hint.
//
// Like cmd/fake-claude's identical recorder, this is best-effort
// scaffolding: an unresolved DECK_HOME, or a stdout that is not a terminal
// (for example, a unit test), degrades to "no recording" rather than a
// fixture crash.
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
// via write-to-temp-then-rename, identical in mechanism and reasoning to
// cmd/fake-claude's own copy of this function.
func recordSigwinchCount(path string, total int64) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".fake-pi-sigwinch-count-*")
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
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644) //nolint:gosec // G304: the size-log path is an environment knob of this test double, set by the test that launches it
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
		return 0, errors.New("FAKE_PI_EXIT_CODE must be an integer from 0 through 125")
	}
	return code, nil
}

const helpText = `Fake pi fixture

Usage: fake-pi [options] [prompt]

Options:
  --session-id <id>   Use a caller-assigned conversation id (created if missing).
  --approve           Accept edits/actions without further prompting.
  --extension, -e <path>
                      Load an extension file. A deck-owned extension turns the "hook" pane
                      command below into the hook executable named by DECK_PI_HOOK_EXECUTABLE.
  --help, -h          Show this help.

Set FAKE_PI_EXIT_CODE to an integer from 0 through 125 to control this fixture's exit status.
Set FAKE_PI_FIXTURE=<name> to render that fixture from FAKE_AGENT_FIXTURE_DIR verbatim and then
produce no further output (this process idles forever, exactly like a real agent waiting for
input that never arrives). Mutually exclusive with FAKE_PI_COMMANDS's interactive loop.
Set FAKE_PI_REPAINT_MODE=sigwinch|keystroke|never to switch this fixture into a dedicated
repaint-observation mode (mutually exclusive with FAKE_PI_FIXTURE and FAKE_PI_COMMANDS): it
prints no banner and reads no commands, it only ever writes "repaint #N" lines to the pane per
the selected behaviour (sigwinch: on every SIGWINCH; keystroke: on the next byte read from stdin
after a SIGWINCH; never: not at all) until stdin reaches EOF.
Set FAKE_PI_COMMANDS=1 to read newline-delimited commands from the pane. A fixture
command has the form {"command":"fixture","name":"pi/waiting.txt"} and copies that
file from FAKE_AGENT_FIXTURE_DIR to the pane without changing its bytes.
A name command, {"command":"name","name":"x"}, plays Pi's own name change (the built-in /name,
which a typed "/name x" line is too): it appends a session_info entry to the session file
(~/.pi/agent/sessions/--<cwd>--/<timestamp>_<id>.jsonl) and fires the extension's
session_info_changed hook with {"name":"x","cleared":false}, or with {"name":"","cleared":true}
when the name is empty. --name appends a session_info entry at launch and fires no hook.
A start command, {"command":"start"}, plays session_start: the extension opens its control file
(when DECK_PI_CONTROL_DIR names one) and fires SessionStart with session_name set to the name
the session file holds, if any. Until then deck's rename push finds no control file.
A dialog command, {"command":"dialog","name":"Allow bash?"}, plays an extension's ui.confirm:
the pane shows the selector with its "↑↓ navigate  enter select  escape/ctrl+c cancel" hint, and
the next typed line that is not a JSON command answers it ("fake-pi dialog answered: <line>")
instead of reaching the editor, so a typed "/name x" then renames nothing.
A hook command has the form {"command":"hook","event":"SessionStart","payload":{...}}. It
plays the loaded extension: the event must be one the extension file subscribes, and its
DECK_PI_HOOK_EXECUTABLE then runs with the single argument "_hook" and no shell, with the
payload (and this session's id) on stdin and this process's injected environment. A failing
hook prints its stderr as "fake-pi notify: ..." and never stops this fixture.
`
