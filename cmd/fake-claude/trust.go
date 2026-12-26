package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	// trustEnvironment makes this fixture start on Claude's folder-trust
	// dialog, which comes before anything else of the session.
	trustEnvironment = "FAKE_CLAUDE_TRUST"
	// trustHoldEnvironment makes an accepted session fire SessionStart and
	// then hold its first prompt until trustReleaseName exists.
	trustHoldEnvironment = "FAKE_CLAUDE_TRUST_HOLD"
	// trustKeysLogName is where, under DECK_HOME/log, every byte that reaches
	// the dialog is appended, so a scenario can assert what did.
	trustKeysLogName = "fake-claude-trust-keys.log"
	// trustReleaseName is the file under DECK_HOME/log that ends the hold.
	trustReleaseName = "fake-claude-trust-release"
)

// trustChoice is how the dialog ended.
type trustChoice int

const (
	trustUnanswered trustChoice = iota // stdin ended with the dialog up
	trustAccepted
	trustDeclined
	trustNotShown // the launch did not start on the dialog
)

// proceeds reports whether the launch goes on to start its session.
func (c trustChoice) proceeds() bool {
	return c == trustAccepted || c == trustNotShown
}

// trustOptionLabels are the dialog's options in screen order; the cursor
// starts on the first.
var trustOptionLabels = []string{"No, exit", "Yes, I trust this folder"}

// showTrustDialog draws the dialog as docs/spikes/captures/claude/
// waiting-trust-folder.txt shows it, records every byte typed at it and takes
// the arrow keys and Enter until one option is chosen or stdin ends.
func showTrustDialog(stdin io.Reader, stdout io.Writer, getenv func(string) string, getwd func() (string, error)) (choice trustChoice, err error) {
	cwd, err := getwd()
	if err != nil {
		return trustUnanswered, fmt.Errorf("resolve cwd: %w", err)
	}
	keys, closeKeys, err := openTrustKeysLog(getenv("DECK_HOME"))
	if err != nil {
		return trustUnanswered, err
	}
	defer func() {
		if closeErr := closeKeys(); closeErr != nil && err == nil {
			err = fmt.Errorf("close trust keys log: %w", closeErr)
		}
	}()
	defer rawStdin(stdin)()
	drawTrustDialog(stdout, "", cwd, 0)
	return readTrustChoice(io.TeeReader(stdin, keys), stdout, cwd)
}

// drawTrustDialog writes before and the dialog in one write, so a redraw
// never leaves a blank or half-drawn pane to be captured.
func drawTrustDialog(stdout io.Writer, before, cwd string, cursor int) {
	options := ""
	for i, label := range trustOptionLabels {
		mark := "  "
		if i == cursor {
			mark = "❯ "
		}
		options += " " + mark + label + "\n"
	}
	sayf(stdout, "%s%s\n Trust this folder?\n\n %s\n\n Files here can run code without asking. Learn more\n\n"+
		"%s\n enter to confirm · esc to cancel\n", before, strings.Repeat("─", 80), cwd, options)
}

// readTrustChoice takes keys one byte at a time, so that nothing typed after
// Enter is consumed: an arrow redraws the dialog with the cursor moved, Enter
// chooses the option under it.
func readTrustChoice(stdin io.Reader, stdout io.Writer, cwd string) (trustChoice, error) {
	cursor, sequence, one := 0, "", make([]byte, 1)
	for {
		if _, err := stdin.Read(one); errors.Is(err, io.EOF) {
			return trustUnanswered, nil
		} else if err != nil {
			return trustUnanswered, fmt.Errorf("read the trust dialog's keys: %w", err)
		}
		if one[0] == '\r' || one[0] == '\n' {
			return chosenTrust(stdout, cursor), nil
		}
		if sequence = trustSequence(sequence, one[0]); len(sequence) == 3 {
			if moved := moveTrustCursor(cursor, sequence[2]); moved != cursor {
				cursor = moved
				drawTrustDialog(stdout, clearScreen, cwd, cursor)
			}
			sequence = ""
		}
	}
}

// clearScreen homes the cursor and erases the visible screen.
const clearScreen = "\x1b[H\x1b[2J"

// trustSequence collects an arrow key's three bytes (ESC, `[` or `O`, letter).
func trustSequence(sequence string, b byte) string {
	if b == 0x1b {
		return "\x1b"
	}
	if sequence == "" {
		return ""
	}
	return sequence + string(rune(b))
}

// moveTrustCursor is the cursor after the arrow key ending in final.
func moveTrustCursor(cursor int, final byte) int {
	switch final {
	case 'A':
		return max(cursor-1, 0)
	case 'B':
		return min(cursor+1, len(trustOptionLabels)-1)
	}
	return cursor
}

// chosenTrust clears the dialog away and names the choice under the cursor.
func chosenTrust(stdout io.Writer, cursor int) trustChoice {
	sayf(stdout, "%s", clearScreen)
	if strings.HasPrefix(trustOptionLabels[cursor], "Yes, ") {
		return trustAccepted
	}
	return trustDeclined
}

// startTrustedSession is what an accepted dialog is followed by: SessionStart,
// then, when held, the wait for the release file.
func startTrustedSession(options options, stdout, stderr io.Writer, getenv func(string) string) error {
	commands, err := hookCommands(options.settings)
	if err != nil {
		return fmt.Errorf("decode hook settings: %w", err)
	}
	if commands["SessionStart"] != "" {
		payload := map[string]any{"session_id": options.conversationID(), "source": "startup"}
		if err := fireHook(stdout, stderr, commands, "SessionStart", payload); err != nil {
			return err
		}
	}
	if getenv(trustHoldEnvironment) == "1" {
		release := filepath.Join(getenv("DECK_HOME"), "log", trustReleaseName)
		for _, err := os.Stat(release); err != nil; _, err = os.Stat(release) {
			time.Sleep(20 * time.Millisecond)
		}
	}
	return nil
}

// endTrustedTurn fires the Stop of the first prompt an accepted session ran.
func endTrustedTurn(options options, stdout, stderr io.Writer) error {
	commands, err := hookCommands(options.settings)
	if err != nil {
		return fmt.Errorf("decode hook settings: %w", err)
	}
	if options.message == "" || commands["Stop"] == "" {
		return nil
	}
	return fireHook(stdout, stderr, commands, "Stop", map[string]any{"session_id": options.conversationID()})
}

// openTrustKeysLog creates the keys log under home/log; with no home (a bare
// invocation) the keys are discarded.
func openTrustKeysLog(home string) (io.Writer, func() error, error) {
	if home == "" {
		return io.Discard, func() error { return nil }, nil
	}
	dir := filepath.Join(home, "log")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, nil, fmt.Errorf("create trust keys directory: %w", err)
	}
	file, err := os.OpenFile(filepath.Join(dir, trustKeysLogName), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // G304: the path is derived from DECK_HOME, set by the test that launches this test double
	if err != nil {
		return nil, nil, fmt.Errorf("open trust keys log: %w", err)
	}
	return file, file.Close, nil
}

// rawStdin takes a tty stdin out of line editing, echo and signal keys, so
// every key arrives as it is typed, and returns what puts it back. Anything
// else is left alone.
func rawStdin(stdin io.Reader) (restore func()) {
	restore = func() {}
	file, ok := stdin.(*os.File)
	if !ok {
		return restore
	}
	fd := int(file.Fd())
	term, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return restore
	}
	cooked := *term
	term.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG
	term.Iflag &^= unix.ICRNL | unix.IXON
	term.Cc[unix.VMIN], term.Cc[unix.VTIME] = 1, 0
	_ = unix.IoctlSetTermios(fd, unix.TCSETS, term)
	return func() { _ = unix.IoctlSetTermios(fd, unix.TCSETS, &cooked) }
}
