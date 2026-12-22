// Command fake-agy is a deterministic, black-box test fixture for the
// Antigravity CLI (docs/spikes/agy.md). It implements the agy flags deck uses
// and the parts of agy's behaviour deck depends on: a conversation id minted at
// the first prompt, the silent empty conversation for an unknown id, the
// transcript under $HOME/.gemini/antigravity-cli/brain/, the hooks of each
// --add-dir directory and the panes. It has no deck-specific IPC or status
// channel: observable behaviour is its terminal output, its files, the hook
// commands it runs and its exit status.
package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

const (
	exitCodeEnvironment = "FAKE_AGY_EXIT_CODE"
	commandsEnvironment = "FAKE_AGY_COMMANDS"
	// screenEnvironment=1 renders the inline TUI (composer, footers, dialogs,
	// SIGWINCH redraws) instead of plain progress lines.
	screenEnvironment = "FAKE_AGY_SCREEN"
	// trustEnvironment=1 starts on the folder-trust dialog, as agy does in a
	// workspace it has not been told to trust.
	trustEnvironment = "FAKE_AGY_TRUST"
	// sizesLogName is appended, under $DECK_HOME/log, one "COLSxROWS" line for
	// the size at launch and for every SIGWINCH-observed size.
	sizesLogName = "fake-agy-sizes.log"
)

// options is the argv deck builds, plus what a user may add.
type options struct {
	conversation string
	mode         string
	settings     string
	// prompt is the -i value: the first prompt, played once the session is up.
	prompt  string
	addDirs []string
	yolo    bool
}

func main() {
	os.Exit(runWithIO(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv, os.Getwd, collectSignals(signal.Notify)))
}

// collectSignals registers the signals the fixture reacts to. Each kind gets
// its own one-slot channel, so a pending SIGWINCH cannot swallow a Ctrl-C.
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
// returns the exit status: 1 for an argv agy rejects, 2 for a fixture fault,
// otherwise the configured exit code.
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
		sayf(stderr, "fake-agy: %s must be an integer from 0 through 125\n", exitCodeEnvironment)
		return 2
	}
	app, err := startApp(opts, args, stdout, stderr, getenv, getwd)
	if err == nil {
		err = app.run(stdin, getenv(commandsEnvironment) == "1", signals)
	}
	if err != nil {
		sayf(stderr, "fake-agy: %v\n", err)
		return 2
	}
	return exit
}

// startApp resolves the conversation and announces the launch.
func startApp(opts options, args []string, stdout, stderr io.Writer, getenv func(string) string, getwd func() (string, error)) (*app, error) {
	cwd, err := getwd()
	if err != nil {
		return nil, err
	}
	conv, err := openConversation(opts.conversation, getenv("HOME"))
	if err != nil {
		return nil, err
	}
	launched := &app{opts: opts, conv: conv, cwd: cwd, out: stdout, errOut: stderr,
		trusting: getenv(trustEnvironment) == "1", recordSize: sizeRecorder(stdout, getenv),
		hooks: hookRunner{dirs: opts.addDirs, cwd: cwd}}
	if getenv(screenEnvironment) == "1" {
		launched.screen = newScreen(stdout, cwd, opts.mode)
		launched.out = launched.screen
	} else {
		// The composer takes a bracketed paste in either mode.
		say(stdout, esc+"[?2004h")
	}
	announceLaunch(launched.out, conv, args)
	return launched, nil
}

// announceLaunch prints which conversation and argv reached the fixture.
func announceLaunch(stdout io.Writer, conv *conversation, args []string) {
	encoded, _ := json.Marshal(args) // a []string always encodes
	id, source := conv.id, "resume"
	if id == "" {
		id, source = "none", "new"
	}
	sayln(stdout, "Fake agy")
	sayf(stdout, "fake-agy argv: %s\n", encoded)
	sayf(stdout, "fake-agy conversation-id: %s\n", id)
	sayf(stdout, "fake-agy conversation: %s\n", source)
}

// run plays the launch: the trust dialog or the -i prompt, then the pane
// commands when commands is set, else a clean exit. A launch fires no hook.
func (a *app) run(stdin io.Reader, commands bool, signals <-chan os.Signal) error {
	a.recordSize()
	if a.trusting {
		a.showTrust()
	} else if err := a.initialPrompt(); err != nil {
		return err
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

// configuredExitCode reads FAKE_AGY_EXIT_CODE; empty is 0.
func configuredExitCode(value string) (int, bool) {
	if value == "" {
		return 0, true
	}
	code, err := strconv.Atoi(value)
	return code, err == nil && code >= 0 && code <= 125
}

// valueFlags maps each flag that takes a value to where it lands.
var valueFlags = map[string]func(*options, string){
	"--conversation":       func(o *options, v string) { o.conversation = v },
	"--mode":               func(o *options, v string) { o.mode = v },
	"--settings":           func(o *options, v string) { o.settings = v },
	"--add-dir":            func(o *options, v string) { o.addDirs = append(o.addDirs, v) },
	"-i":                   func(o *options, v string) { o.prompt = v },
	"--prompt-interactive": func(o *options, v string) { o.prompt = v },
}

const yoloFlag = "--dangerously-skip-permissions"

var modes = map[string]bool{"": true, "accept-edits": true, "auto": true, "plan": true}

// parse reads the argv. The second result is the stderr text of a rejection
// (exit 1), empty when the argv is accepted.
func parse(args []string) (options, string) {
	var result options
	for index := 0; index < len(args); index++ {
		if args[index] == yoloFlag {
			result.yolo = true
			continue
		}
		name, value, hasValue := strings.Cut(args[index], "=")
		set, known := valueFlags[name]
		if !known {
			return result, "unknown flag: " + args[index]
		}
		if !hasValue {
			if index+1 >= len(args) {
				return result, "flag needs a value: " + name
			}
			index++
			value = args[index]
		}
		set(&result, value)
	}
	return result, result.invalid()
}

// invalid is why the parsed argv is refused, "" when it is not. agy refuses a
// --settings that carries a hooks key.
func (o *options) invalid() string {
	if !modes[o.mode] {
		return "invalid value for --mode: " + o.mode
	}
	if o.settings == "" {
		return ""
	}
	var settings map[string]any
	if json.Unmarshal([]byte(o.settings), &settings) != nil {
		return "--settings is not a JSON object"
	}
	if _, found := settings["hooks"]; found {
		return "--settings may not set hooks"
	}
	return ""
}

const helpText = `Fake agy fixture

Usage: fake-agy [options]

Options:
  --conversation=<id>   Resume a saved conversation; an unknown id silently opens an empty one.
  --mode <m>            accept-edits, auto or plan.
  --settings <json>     Accepted; a hooks key exits 1.
  --dangerously-skip-permissions
                        Accepted.
  --add-dir <dir>       Run the hooks of <dir>/.agents/hooks.json.
  -i <message>          Play the message as the session's first turn.
  --help, -h            Show this help.

The conversation id is minted at the first prompt, and the transcript is
$HOME/.gemini/antigravity-cli/brain/<id>/.system_generated/logs/transcript_full.jsonl. The pane
size at launch and at every SIGWINCH goes to $DECK_HOME/log/fake-agy-sizes.log.

Set FAKE_AGY_SCREEN=1 to draw the inline TUI, FAKE_AGY_TRUST=1 to start on the folder-trust
dialog, FAKE_AGY_EXIT_CODE to an integer from 0 through 125 to control the exit status, and
FAKE_AGY_COMMANDS=1 to stay up and read the pane: a typed line (or a bracketed paste) is a prompt,
/clear starts a new conversation, /quit exits, Enter on the trust dialog trusts the folder, and a
JSON object is a command:
  {"command":"prompt","text":"...","hold":true}     (hold keeps the turn open)
  {"command":"stop"}                                 (ends a held turn)
  {"command":"tool","text":"..."}                    (a tool that needs no approval)
  {"command":"dialog","kind":"permission|question","text":"...","quiet":true}  (quiet fires no hook)
  {"command":"approve"}                              (answers the dialog: PostToolUse)
  {"command":"esc"}                                  (cancels the turn or dialog: no Stop)
  {"command":"trust"}   {"command":"clear"}   {"command":"exit"}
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
