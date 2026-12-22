// Command fake-qwen is a deterministic, black-box test fixture for Qwen Code
// (docs/spikes/qwen-code.md). It implements the Qwen flags deck uses and the
// parts of Qwen's behaviour deck depends on: the launch rules around a saved
// conversation, the transcript under <root>/projects/<slug>/chats/, the hooks
// of the settings file named by QWEN_CODE_SYSTEM_DEFAULTS_PATH and the panes.
// It has no deck-specific IPC or status channel: observable behaviour is its
// terminal output, its files, the hook commands it runs and its exit status.
package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

const (
	exitCodeEnvironment = "FAKE_QWEN_EXIT_CODE"
	commandsEnvironment = "FAKE_QWEN_COMMANDS"
	// screenEnvironment=1 renders the TUI (alternate screen, composer, footers,
	// dialogs, SIGWINCH redraws) instead of plain progress lines.
	screenEnvironment = "FAKE_QWEN_SCREEN"
	// defaultsEnvironment names the settings file Qwen reads below the user's.
	defaultsEnvironment = "QWEN_CODE_SYSTEM_DEFAULTS_PATH"
	// sizesLogName is appended, under $DECK_HOME/log, one "COLSxROWS" line for
	// the size at launch and for every SIGWINCH-observed size.
	sizesLogName = "fake-qwen-sizes.log"
)

// uuidPattern is the shape of a session id: a canonical 8-4-4-4-12 hex UUID.
var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// options is the argv deck builds.
type options struct {
	sessionID    string
	resume       string
	approvalMode string
	model        string
	// prompt is the -i value: the first prompt, played once the session is up.
	prompt string
}

func main() {
	os.Exit(runWithIO(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv, os.Getwd, collectSignals(signal.Notify)))
}

// collectSignals registers the signals the fixture reacts to. Each kind gets
// its own one-slot channel, so a pending SIGWINCH cannot swallow a Ctrl-C.
// SIGHUP and SIGTERM keep their default: the spike says nothing about hooks
// for them, so the fixture fires none.
func collectSignals(register func(chan<- os.Signal, ...os.Signal)) <-chan os.Signal {
	merged := make(chan os.Signal)
	for _, kind := range []os.Signal{syscall.SIGINT, syscall.SIGWINCH} {
		slot := make(chan os.Signal, 1)
		register(slot, kind)
		go func() {
			for sig := range slot {
				merged <- sig
			}
		}()
	}
	return merged
}

// runWithIO is the whole program with its process-level inputs injected. It
// returns the exit status: 1 for an argv or session Qwen rejects, 2 for a
// fixture fault, otherwise the configured exit code.
func runWithIO(args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string, getwd func() (string, error), signals <-chan os.Signal) int {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		say(stdout, helpText)
		return 0
	}
	opts, rejection := parse(args)
	if rejection != "" {
		sayln(stderr, rejection)
		return 1
	}
	exit, ok := configuredExitCode(getenv(exitCodeEnvironment))
	if !ok {
		sayf(stderr, "fake-qwen: %s must be an integer from 0 through 125\n", exitCodeEnvironment)
		return 2
	}
	app, code := startApp(opts, args, stdout, stderr, getenv, getwd)
	if app == nil {
		return code
	}
	if err := app.run(stdin, getenv(commandsEnvironment) == "1", signals); err != nil {
		sayf(stderr, "fake-qwen: %v\n", err)
		return 2
	}
	return exit
}

// startApp resolves the session and announces the launch. A nil app means the
// launch was refused and code is the exit status.
func startApp(opts options, args []string, stdout, stderr io.Writer, getenv func(string) string, getwd func() (string, error)) (*app, int) {
	cwd, err := getwd()
	if err != nil {
		sayf(stderr, "fake-qwen: resolve cwd: %v\n", err)
		return nil, 2
	}
	sess, rejection, err := openSession(opts, getenv, cwd)
	if err != nil {
		sayf(stderr, "fake-qwen: %v\n", err)
		return nil, 2
	}
	if rejection != "" {
		sayln(stderr, rejection)
		return nil, 1
	}
	launched := &app{opts: opts, sess: sess, out: stdout, errOut: stderr,
		hooks: hookRunner{settings: getenv(defaultsEnvironment), cwd: cwd}, recordSize: sizeRecorder(stdout, getenv)}
	if getenv(screenEnvironment) == "1" {
		launched.screen = newScreen(stdout, cwd, opts.approvalMode)
		launched.out = launched.screen
	} else {
		// The composer takes a bracketed paste in either mode.
		say(stdout, esc+"[?2004h")
	}
	announceLaunch(launched.out, opts, sess, args)
	return launched, 0
}

// announceLaunch prints which conversation and argv reached the fixture.
func announceLaunch(stdout io.Writer, opts options, sess *session, args []string) {
	encoded, _ := json.Marshal(args) // a []string always encodes
	sayln(stdout, "Fake qwen")
	sayf(stdout, "fake-qwen argv: %s\n", encoded)
	sayf(stdout, "fake-qwen session-id: %s\n", sess.id)
	sayf(stdout, "fake-qwen session: %s\n", sess.source)
	sayf(stdout, "fake-qwen approval-mode: %s\n", opts.approvalMode)
}

// run plays the launch: SessionStart, the -i prompt, then the pane commands
// when commands is set, else a clean exit.
func (a *app) run(stdin io.Reader, commands bool, signals <-chan os.Signal) error {
	a.recordSize()
	a.fire("SessionStart", map[string]any{"source": a.sess.source, "model": a.model()})
	if a.opts.prompt != "" {
		if err := a.prompt(a.opts.prompt, false); err != nil {
			return err
		}
	}
	if !commands {
		a.shutdown()
		return nil
	}
	if a.screen != nil {
		disableStdinEcho(stdin)
	}
	return a.serve(stdin, signals)
}

// commandLines feeds stdin's lines to the serve loop until EOF.
func commandLines(stdin io.Reader) <-chan string {
	lines := make(chan string)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(stdin)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
	}()
	return lines
}

// serve reads the pane's lines until stdin closes, the session exits or a
// Ctrl-C arrives; each is a clean shutdown.
func (a *app) serve(stdin io.Reader, signals <-chan os.Signal) error {
	lines := commandLines(stdin)
	var paste pasteDecoder
	for {
		select {
		case line, open := <-lines:
			if !open {
				a.shutdown()
				return nil
			}
			text, pending := paste.line(stripTerminalReplies(line))
			if pending {
				continue
			}
			quit, err := a.input(text)
			if err != nil || quit {
				return err
			}
		case sig := <-signals:
			if a.onSignal(sig) {
				return nil
			}
		}
	}
}

// onSignal redraws on SIGWINCH and shuts down on anything else. The result is
// true when the serve loop must stop.
func (a *app) onSignal(sig os.Signal) bool {
	if sig == syscall.SIGWINCH {
		a.recordSize()
		if a.screen != nil {
			a.screen.redraw()
		}
		return false
	}
	a.shutdown()
	return true
}

// configuredExitCode reads FAKE_QWEN_EXIT_CODE; empty is 0.
func configuredExitCode(value string) (int, bool) {
	if value == "" {
		return 0, true
	}
	code, err := strconv.Atoi(value)
	return code, err == nil && code >= 0 && code <= 125
}

// flagTargets maps each flag deck builds (or a user may add) to its field.
var flagTargets = map[string]func(*options) *string{
	"--session-id":         func(o *options) *string { return &o.sessionID },
	"--resume":             func(o *options) *string { return &o.resume },
	"--approval-mode":      func(o *options) *string { return &o.approvalMode },
	"-i":                   func(o *options) *string { return &o.prompt },
	"--prompt-interactive": func(o *options) *string { return &o.prompt },
	"-m":                   func(o *options) *string { return &o.model },
	"--model":              func(o *options) *string { return &o.model },
}

var approvalModes = map[string]bool{"default": true, "plan": true, "auto-edit": true, "auto": true, "yolo": true}

// parse reads the argv. The second result is the stderr text of a rejection
// (exit 1), empty when the argv is accepted.
func parse(args []string) (options, string) {
	var result options
	for index := 0; index < len(args); index++ {
		name, value, hasValue := strings.Cut(args[index], "=")
		target, known := flagTargets[name]
		if !known {
			return result, "Unknown argument: " + args[index]
		}
		if !hasValue {
			if index+1 >= len(args) {
				return result, "Not enough arguments following: " + name
			}
			index++
			value = args[index]
		}
		*target(&result) = value
	}
	return result, result.invalid()
}

// invalid is why the parsed argv is refused, "" when it is not.
func (o *options) invalid() string {
	if o.approvalMode == "" {
		o.approvalMode = "default"
	}
	switch {
	case !approvalModes[o.approvalMode]:
		return "Invalid values: approval-mode: " + o.approvalMode
	case o.sessionID != "" && o.resume != "":
		return "Cannot use both --session-id and --resume"
	case o.sessionID != "" && !uuidPattern.MatchString(o.sessionID):
		return "Invalid session ID: " + o.sessionID
	}
	return ""
}

const helpText = `Fake qwen fixture

Usage: fake-qwen [options]

Options:
  --session-id <uuid>   Start a conversation with this id; exit 1 when it is saved.
  --resume <id>         Resume a saved conversation; exit 1 when there is none.
  --approval-mode <m>   default, plan, auto-edit, auto or yolo.
  -i <message>          Play the message as the session's first turn.
  -m <model>            Accepted.
  --help, -h            Show this help.

The transcript is <root>/projects/<slug>/chats/<id>.jsonl, written at the first prompt; the root is
QWEN_RUNTIME_DIR, else QWEN_HOME, else $HOME/.qwen. Hooks are read from the settings file named by
QWEN_CODE_SYSTEM_DEFAULTS_PATH. The pane size at launch and at every SIGWINCH goes to
$DECK_HOME/log/fake-qwen-sizes.log.

Set FAKE_QWEN_SCREEN=1 to render the full-screen TUI. Set FAKE_QWEN_EXIT_CODE to an integer from 0
through 125 to control the exit status. Set FAKE_QWEN_COMMANDS=1 to stay up and read the pane: a typed
line (or a bracketed paste) is a prompt, /clear starts a new conversation, /quit exits, and a JSON
object is a command:
  {"command":"prompt","text":"...","hold":true}     (hold keeps the turn open)
  {"command":"stop"}                                 (ends a held turn)
  {"command":"tool","text":"..."}                    (PreToolUse, then a mid-turn idle_prompt)
  {"command":"dialog","kind":"permission|question","text":"...","quiet":true}  (quiet fires no hook)
  {"command":"approve"}                              (answers the dialog: PostToolUse)
  {"command":"esc"}                                  (cancels the turn or dialog: no Stop)
  {"command":"error","text":"..."}                   (API failure: StopFailure)
  {"command":"clear"}   {"command":"exit"}
`

// terminalSize reads the size of the pane's own terminal (stdout's pty). A
// stdout that is not a terminal (a unit test) is 80x24.
func terminalSize(stdout io.Writer) (int, int) {
	if file, ok := stdout.(*os.File); ok {
		if rows, cols, err := pty.Getsize(file); err == nil {
			return cols, rows
		}
	}
	return 80, 24
}

// sizeRecorder appends the pane's current size to the sizes log under
// $DECK_HOME/log; it records nothing when DECK_HOME is unset. Recording is
// scaffolding for a test, so every failure is dropped.
func sizeRecorder(stdout io.Writer, getenv func(string) string) func() {
	home := getenv("DECK_HOME")
	if home == "" {
		return func() {}
	}
	dir := filepath.Join(home, "log")
	return func() {
		if os.MkdirAll(dir, 0o750) != nil {
			return
		}
		file, err := os.OpenFile(filepath.Join(dir, sizesLogName), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // G304: a fixed name under the test's own DECK_HOME
		if err != nil {
			return
		}
		defer func() { _ = file.Close() }()
		cols, rows := terminalSize(stdout)
		sayf(file, "%dx%d\n", cols, rows)
	}
}

// disableStdinEcho turns off ECHO/ECHONL on stdin's tty, when it is one, so
// typed lines are not echoed into the frame.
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
