package features

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"
)

// registerCtlAddressSteps wires SPEC §3.4's address form: a call in one profile
// that reaches another profile's session (R571). Both profiles run on the
// sockets deck derives, moved onto private ones by the socket-alias fixture.
func registerCtlAddressSteps(sc *godog.ScenarioContext) {
	sc.Step(`^deck runs use the tmux socket deck derives for each profile$`, ctlUseDerivedSockets)
	sc.Step(`^a shell session "([^"]+)" is created in the profile "([^"]+)"$`, ctlCreateProfileShell)
	sc.Step(`^the pane of session "([^"]+)" of profile "([^"]+)" on socket "([^"]+)" shows "([^"]+)"$`, ctlProfilePaneShows)
	sc.Step(`^the socket "([^"]+)" has no session "([^"]+)"$`, ctlSocketLacksSession)
	sc.Step(`^the socket "([^"]+)" has the session "([^"]+)"$`, ctlSocketHasSession)
	sc.Step(`^I run deck with the quoted arguments "([^"]+)" and a pipe on stdin$`, func(ctx context.Context, args string) error {
		return ctlRunDeckArgv(ctx, ctlSplitArguments(args), false)
	})
	sc.Step(`^a claude session "([^"]+)" is created in the profile "([^"]+)"$`, ctlCreateProfileClaude)
	sc.Step(`^the profile "([^"]+)" records (\d+) "([^"]+)" events? and (\d+) audit lines?$`, ctlProfileRecords)
	sc.Step(`^"([^"]+)" gives the same output and exit code as "([^"]+)"$`, ctlSameAnswer)
	sc.Step(`^"([^"]+)" with the id of session "([^"]+)" of profile "([^"]+)" gives the same output and exit code as "([^"]+)"$`, ctlSameAnswerByID)
}

func ctlUseDerivedSockets(ctx context.Context) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	h.registerSocketAlias("deck")
	h.registerSocketAlias("deck-work")
	aliasPATH, err := h.socketAliasPATHEnv()
	if err != nil {
		return err
	}
	h.ctlEnv = append(h.ctlEnv, "DECK_TMUX_SOCKET=", aliasPATH)
	return nil
}

func ctlCreateProfileShell(ctx context.Context, name, profile string) error {
	return ctlCreateProfileSession(ctx, "shell", name, profile)
}

func ctlCreateProfileClaude(ctx context.Context, name, profile string) error {
	return ctlCreateProfileSession(ctx, "claude", name, profile)
}

func ctlCreateProfileSession(ctx context.Context, kind, name, profile string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	cwd, err := ctlNewCWD(h)
	if err != nil {
		return err
	}
	if err := ctlRunDeckArgv(ctx, []string{profile, "-ctl", "new", "--agent", kind, "--name", name, "--cwd", cwd}, false); err != nil {
		return err
	}
	return ctlExitCodeIs(ctx, 0)
}

// ctlProfileDir is the scenario's directory of profile's state and log.
func ctlProfileDir(h *ScenarioHarness, profile string) string {
	if profile == "default" {
		return h.Home
	}
	return filepath.Join(h.Home, "profiles", profile)
}

// ctlProfileValue reads one value from profile's state database, read-only.
func ctlProfileValue(ctx context.Context, h *ScenarioHarness, profile, query string, args ...any) (string, error) {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(ctlProfileDir(h, profile), "state.db")+"?mode=ro&_pragma=busy_timeout(2000)")
	if err != nil {
		return "", err
	}
	defer func() { _ = db.Close() }()
	var value string
	if err := db.QueryRowContext(ctx, query, args...).Scan(&value); err != nil {
		return "", fmt.Errorf("observe profile %q: %w", profile, err)
	}
	return value, nil
}

func ctlProfilePaneShows(ctx context.Context, name, profile, socket, want string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	if err := h.requireDeckRequestedSocket(socket); err != nil {
		return err
	}
	slug, err := ctlProfileValue(ctx, h, profile, `SELECT slug FROM sessions WHERE name = ?`, name)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(ctlNewObserveDeadline)
	for {
		out, err := tmuxOutputOnSocket(ctx, h, h.socketAlias(socket), "capture-pane", "-p", "-t", "deck_"+slug)
		if err == nil && strings.Contains(out, want) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the pane of %q on socket %q never showed %q (capture error %w)", name, socket, want, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func ctlSocketLacksSession(ctx context.Context, socket, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	out, err := tmuxOutputOnSocket(ctx, h, h.socketAlias(socket), "list-sessions", "-F", "#{session_name}")
	// A socket with no server at all holds no session either.
	if err == nil && strings.Contains(out, "deck_"+name) {
		return fmt.Errorf("socket %q holds a session of %q: %q", socket, name, out)
	}
	return nil
}

// ctlSocketHasSession is the other half of ctlSocketLacksSession.
func ctlSocketHasSession(ctx context.Context, socket, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	if err := h.requireDeckRequestedSocket(socket); err != nil {
		return err
	}
	_, err = tmuxOutputOnSocket(ctx, h, h.socketAlias(socket), "has-session", "-t", "=deck_"+name)
	if err != nil {
		return fmt.Errorf("socket %q has no session of %q: %w", socket, name, err)
	}
	return nil
}

func ctlProfileRecords(ctx context.Context, profile string, events int, kind string, lines int) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	got, err := ctlProfileValue(ctx, h, profile, `SELECT COUNT(*) FROM events WHERE kind = ?`, kind)
	if err != nil {
		return err
	}
	if got != fmt.Sprint(events) {
		return fmt.Errorf("profile %q holds %s %q events, want %d", profile, got, kind, events)
	}
	log, err := os.ReadFile(filepath.Join(ctlProfileDir(h, profile), "log", "deck.jsonl"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if n := strings.Count(string(log), `"event":"`+kind+`"`); n != lines {
		return fmt.Errorf("the audit log of profile %q holds %d %q lines, want %d", profile, n, kind, lines)
	}
	return nil
}

// ctlSameAnswer runs both command lines and fails unless the first one's
// stdout, stderr and exit code are the second's; the first stays the last run.
func ctlSameAnswer(ctx context.Context, addressed, direct string) error {
	if err := ctlRunDeck(ctx, direct, false); err != nil {
		return err
	}
	h, want, err := ctlLastRun(ctx)
	if err != nil {
		return err
	}
	if want.exitCode != 0 {
		return fmt.Errorf("deck %q exited %d (stderr %q), want 0", direct, want.exitCode, want.stderr)
	}
	if err := ctlRunDeck(ctx, addressed, false); err != nil {
		return err
	}
	got := h.ctlLast
	if got.exitCode != want.exitCode || got.stdout != want.stdout || got.stderr != want.stderr {
		return fmt.Errorf("deck %q = %d, %q, %q; deck %q = %d, %q, %q", addressed, got.exitCode, got.stdout, got.stderr, direct, want.exitCode, want.stdout, want.stderr)
	}
	return nil
}

func ctlSameAnswerByID(ctx context.Context, addressed, name, profile, direct string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	id, err := ctlProfileValue(ctx, h, profile, `SELECT id FROM sessions WHERE name = ?`, name)
	if err != nil {
		return err
	}
	return ctlSameAnswer(ctx, strings.ReplaceAll(addressed, "{id}", id), direct)
}

// tmuxOutputOnSocket is tmuxOutput on another of the scenario's private
// sockets. Pane text it returns is withheld from a private scenario's messages.
func tmuxOutputOnSocket(ctx context.Context, h *ScenarioHarness, socket string, args ...string) (string, error) {
	commandCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(commandCtx, "tmux", append([]string{"-L", socket}, args...)...).CombinedOutput()
	if len(args) > 0 && args[0] == "capture-pane" {
		h.paneText.record(string(out))
	}
	return string(out), err
}
