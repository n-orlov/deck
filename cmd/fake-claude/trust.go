package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	// trustEnvironment makes this fixture start on Claude's folder-trust
	// dialog, which comes before anything else of the session.
	trustEnvironment = "FAKE_CLAUDE_TRUST"
	// trustKeysLogName is where, under DECK_HOME/log, every byte that reaches
	// the dialog is appended, so a scenario can assert that no key did.
	trustKeysLogName = "fake-claude-trust-keys.log"
)

// showTrustDialog draws the dialog as docs/spikes/captures/claude/
// waiting-trust-folder.txt shows it, then records what is typed at it until
// stdin ends. It answers nothing and starts no session.
func showTrustDialog(stdin io.Reader, stdout io.Writer, getenv func(string) string, getwd func() (string, error)) (err error) {
	cwd, err := getwd()
	if err != nil {
		return fmt.Errorf("resolve cwd: %w", err)
	}
	keys, closeKeys, err := openTrustKeysLog(getenv("DECK_HOME"))
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := closeKeys(); closeErr != nil && err == nil {
			err = fmt.Errorf("close trust keys log: %w", closeErr)
		}
	}()
	rawStdin(stdin)
	sayf(stdout, "%s\n Trust this folder?\n\n %s\n\n Files here can run code without asking. Learn more\n\n"+
		" ❯ No, exit\n   Yes, I trust this folder\n\n enter to confirm · esc to cancel\n", strings.Repeat("─", 80), cwd)
	_, err = io.Copy(keys, stdin)
	return err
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
// every key arrives as it is typed. Anything else is left alone.
func rawStdin(stdin io.Reader) {
	file, ok := stdin.(*os.File)
	if !ok {
		return
	}
	fd := int(file.Fd())
	term, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return
	}
	term.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG
	term.Iflag &^= unix.ICRNL | unix.IXON
	term.Cc[unix.VMIN], term.Cc[unix.VTIME] = 1, 0
	_ = unix.IoctlSetTermios(fd, unix.TCSETS, term)
}
