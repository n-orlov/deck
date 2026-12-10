package features

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/creack/pty"
	"github.com/cucumber/godog"
)

// ctlRunDeadline bounds one `deck ... -ctl ...` invocation. A ctl call never
// opens the TUI and never waits for input, so one that reaches this bound has
// hung (for instance on a profile prompt it must not show).
const ctlRunDeadline = 20 * time.Second

// ctlRun is one finished run of the real binary: its separately captured
// stdout and stderr, and its exit code.
type ctlRun struct {
	args     []string
	stdout   string
	stderr   string
	exitCode int
}

func registerCtlSurfaceSteps(sc *godog.ScenarioContext) {
	sc.Step(`^the profile "([^"]+)" exists$`, ctlProfileExists)
	sc.Step(`^DECK_PROFILE is "([^"]+)" for deck runs$`, ctlSetDeckProfile)
	sc.Step(`^I run deck with the arguments "([^"]*)" and a pipe on stdin$`, func(ctx context.Context, args string) error {
		return ctlRunDeck(ctx, args, false)
	})
	sc.Step(`^I run deck with the arguments "([^"]*)" and a terminal on stdin$`, func(ctx context.Context, args string) error {
		return ctlRunDeck(ctx, args, true)
	})
	sc.Step(`^deck exits with code (\d+)$`, ctlExitCodeIs)
	// A quoted argument may carry \" for a literal quote.
	sc.Step(`^deck stdout contains "((?:[^"\\]|\\.)+)"$`, func(ctx context.Context, want string) error {
		return ctlStreamContains(ctx, "stdout", unescapeQuotes(want), true)
	})
	sc.Step(`^deck stderr contains "((?:[^"\\]|\\.)+)"$`, func(ctx context.Context, want string) error {
		return ctlStreamContains(ctx, "stderr", unescapeQuotes(want), true)
	})
	sc.Step(`^deck stdout is empty$`, ctlStdoutIsEmpty)
	sc.Step(`^deck output does not contain "([^"]+)"$`, ctlOutputLacks)
	sc.Step(`^no TUI was opened$`, ctlNoTUIOpened)
	sc.Step(`^no profile directory named "([^"]+)" exists$`, ctlNoProfileDirectory)
	sc.Step(`^deck client "([^"]+)" is launched for the existing profile "([^"]+)"$`, launchClientForNewProfile)
}

func unescapeQuotes(s string) string { return strings.ReplaceAll(s, `\"`, `"`) }

func ctlProfileExists(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	return os.MkdirAll(filepath.Join(h.Home, "profiles", name), 0o755)
}

func ctlSetDeckProfile(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	h.ctlEnv = append(h.ctlEnv, "DECK_PROFILE="+name)
	return nil
}

// ctlRunDeck runs the scenario's real binary with args (split on spaces) and
// records the result. With onTerminal, stdin is the slave side of a real pty,
// so deck sees a terminal and a prompt would be possible; stdout and stderr
// stay separate pipes either way.
func ctlRunDeck(ctx context.Context, args string, onTerminal bool) error {
	return ctlRunDeckArgv(ctx, strings.Fields(args), onTerminal)
}

// ctlRunDeckArgv is ctlRunDeck for an argument list that is already split, so
// one argument (a message) may hold spaces, quotes and newlines.
func ctlRunDeckArgv(ctx context.Context, argv []string, onTerminal bool) error {
	return ctlRunDeckInput(ctx, argv, onTerminal, "")
}

// ctlRunDeckInput is ctlRunDeckArgv with stdin's text: on a pipe, stdin holds
// exactly input and then ends.
func ctlRunDeckInput(ctx context.Context, argv []string, onTerminal bool, input string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	runCtx, cancel := context.WithTimeout(ctx, ctlRunDeadline)
	defer cancel()
	cmd := exec.CommandContext(runCtx, h.Binary, argv...)
	// DECK_PROFILE= (empty) is the harness's way to say "unset"; a scenario's
	// own DECK_PROFILE entry, appended later, wins.
	cmd.Env = append(append(os.Environ(), "DECK_PROFILE="), h.Environment(h.ctlEnv...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if onTerminal {
		ptmx, tty, err := pty.Open()
		if err != nil {
			return fmt.Errorf("open a pseudo-terminal: %w", err)
		}
		defer ptmx.Close()
		defer tty.Close()
		cmd.Stdin = tty
		if input != "" {
			// What a person would type at a prompt: queued on the terminal
			// before deck starts, read when deck asks.
			if _, err := ptmx.WriteString(input); err != nil {
				return fmt.Errorf("type %q on the terminal: %w", input, err)
			}
		}
	} else {
		cmd.Stdin = strings.NewReader(input)
	}
	runErr := cmd.Run()
	code := 0
	var exitErr *exec.ExitError
	switch {
	case runErr == nil:
	case errors.As(runErr, &exitErr):
		code = exitErr.ExitCode()
	default:
		return fmt.Errorf("run deck %s: %w", h.withholdPrompts(fmt.Sprint(argv)), runErr)
	}
	if runCtx.Err() != nil {
		return fmt.Errorf("deck %s did not return within %s (stdout %q, stderr %q)", h.withholdPrompts(fmt.Sprint(argv)), ctlRunDeadline, h.withholdPrompts(stdout.String()), h.withholdPrompts(stderr.String()))
	}
	h.ctlLast = &ctlRun{args: argv, stdout: stdout.String(), stderr: stderr.String(), exitCode: code}
	return nil
}

func ctlLastRun(ctx context.Context) (*ScenarioHarness, *ctlRun, error) {
	h, err := assertionHarness(ctx)
	if err != nil {
		return nil, nil, err
	}
	if h.ctlLast == nil {
		return nil, nil, errors.New("no deck run has happened in this scenario yet")
	}
	return h, h.ctlLast, nil
}

func ctlExitCodeIs(ctx context.Context, want int) error {
	_, run, err := ctlLastRun(ctx)
	if err != nil {
		return err
	}
	if run.exitCode != want {
		return fmt.Errorf("deck %v exited %d, want %d (stdout %q, stderr %q)", run.args, run.exitCode, want, run.stdout, run.stderr)
	}
	return nil
}

func ctlStreamContains(ctx context.Context, stream, want string, present bool) error {
	_, run, err := ctlLastRun(ctx)
	if err != nil {
		return err
	}
	got := run.stdout
	if stream == "stderr" {
		got = run.stderr
	}
	if strings.Contains(got, want) != present {
		return fmt.Errorf("deck %v %s = %q, want it to contain %q", run.args, stream, got, want)
	}
	return nil
}

func ctlStdoutIsEmpty(ctx context.Context) error {
	_, run, err := ctlLastRun(ctx)
	if err != nil {
		return err
	}
	if run.stdout != "" {
		return fmt.Errorf("deck %v wrote %q to stdout, want nothing", run.args, run.stdout)
	}
	return nil
}

func ctlOutputLacks(ctx context.Context, unwanted string) error {
	_, run, err := ctlLastRun(ctx)
	if err != nil {
		return err
	}
	if strings.Contains(run.stdout+run.stderr, unwanted) {
		return fmt.Errorf("deck %v output contains %q (stdout %q, stderr %q)", run.args, unwanted, run.stdout, run.stderr)
	}
	return nil
}

// ctlNoTUIOpened proves the run was answered without the TUI: the TUI always
// paints with terminal control sequences and opens the profile's state
// database, so neither may exist after a ctl call.
func ctlNoTUIOpened(ctx context.Context) error {
	h, run, err := ctlLastRun(ctx)
	if err != nil {
		return err
	}
	if out := run.stdout + run.stderr; strings.Contains(out, "\x1b") {
		return fmt.Errorf("deck %v wrote terminal control sequences, so it opened the TUI: %q", run.args, out)
	}
	var databases []string
	_ = filepath.WalkDir(h.Home, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() == "state.db" {
			databases = append(databases, path)
		}
		return nil
	})
	if len(databases) > 0 {
		return fmt.Errorf("deck %v opened a state database (%v), so it started the TUI", run.args, databases)
	}
	return nil
}

func ctlNoProfileDirectory(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	_, err = os.Stat(filepath.Join(h.Home, "profiles", name))
	if err == nil {
		return fmt.Errorf("profile directory %q exists, want it absent", name)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("profile directory %q: %w", name, err)
	}
	return nil
}
