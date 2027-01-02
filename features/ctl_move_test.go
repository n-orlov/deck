package features

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"
	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/testexec"
)

// registerCtlMoveSteps wires SPEC §3.4's `move`: a stopped session goes to
// another profile and resumes there (R572). The socket, profile and record
// steps are ctl_address_test.go's.
func registerCtlMoveSteps(sc *godog.ScenarioContext) {
	moved := &ctlMovedSession{}
	sc.Step(`^a claude session "([^"]+)" with permission "([^"]+)", a launch argument "([^"]+)" and a first message has run and stopped in the profile "([^"]+)"$`, ctlRunAndStopClaude)
	sc.Step(`^a dead pane of session "([^"]+)" is retained on socket "([^"]+)"$`, ctlRetainDeadPane)
	sc.Step(`^the default profile's config\.toml sets a post_destroy and an event hook that each leave a file$`, ctlSetLeavingHooks)
	sc.Step(`^the row and the transcript of session "([^"]+)" of profile "([^"]+)" are remembered$`, moved.remember)
	sc.Step(`^deck says only that "([^"]+)" moved to profile "([^"]+)"$`, ctlSaysMoved)
	sc.Step(`^neither the post_destroy nor the event hook has left a file$`, ctlNoHookLeftAFile)
	sc.Step(`^the transcript of session "([^"]+)" has the same bytes$`, moved.sameTranscript)
	sc.Step(`^session "([^"]+)" of profile "([^"]+)" has the remembered id, conversation, cwd, permission and launch arguments$`, moved.sameRow)
	sc.Step(`^the pane of session "([^"]+)" of profile "([^"]+)" was resumed with the remembered conversation, cwd, permission and launch arguments$`, moved.resumedAsRemembered)
	sc.Step(`^the (post_destroy|event hook) has left its file$`, ctlHookLeftItsFile)
}

func ctlSaysMoved(ctx context.Context, name, profile string) error {
	_, run, err := ctlLastRun(ctx)
	if err != nil {
		return err
	}
	if want := fmt.Sprintf("%s: moved to profile %q\n", name, profile); run.stdout != want || run.stderr != "" {
		return fmt.Errorf("deck wrote %q and %q on stderr, want %q and nothing", run.stdout, run.stderr, want)
	}
	return nil
}

// ctlMovedRow is the columns of a session a move must carry and a relaunch
// uses.
const ctlMovedRow = `SELECT id || '|' || conversation_id || '|' || cwd || '|' || permission_profile || '|' || launch_args FROM sessions WHERE name = ? AND deleted_at = 0`

type ctlMovedSession struct {
	row, id, conversation, cwd, permission, transcript string
	bytes                                              []byte
}

func ctlRunAndStopClaude(ctx context.Context, name, permission, argument, profile string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	cwd, err := ctlNewCWD(h)
	if err != nil {
		return err
	}
	create := []string{profile, "-ctl", "new", "--agent", "claude", "--name", name, "--cwd", cwd, "--permission", permission, "--", "remember this"}
	if err := ctlRunDeckArgv(ctx, create, false); err != nil {
		return err
	}
	if err := ctlExitCodeIs(ctx, 0); err != nil {
		return err
	}
	// The fake writes the transcript when it takes its first prompt.
	conversation, err := ctlProfileValue(ctx, h, profile, `SELECT conversation_id FROM sessions WHERE name = ?`, name)
	if err != nil {
		return err
	}
	if err := waitForFile(ctlClaudeTranscript(h, cwd, conversation), ctlNewObserveDeadline); err != nil {
		return err
	}
	if err := ctlRunDeckArgv(ctx, []string{profile, "-ctl", "stop", name}, false); err != nil {
		return err
	}
	if err := ctlExitCodeIs(ctx, 0); err != nil {
		return err
	}
	return ctlProfileExec(ctx, h, profile, `UPDATE sessions SET launch_args = json_array(?) WHERE name = ?`, argument, name)
}

func ctlClaudeTranscript(h *ScenarioHarness, cwd, conversation string) string {
	return filepath.Join(h.agentHOMEDir, ".claude", "projects", agent.ClaudeProjectDir(cwd), conversation+".jsonl")
}

func ctlProfileExec(ctx context.Context, h *ScenarioHarness, profile, query string, args ...any) error {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(ctlProfileDir(h, profile), "state.db")+"?_pragma=busy_timeout(2000)")
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	_, err = db.ExecContext(ctx, query, args...)
	return err
}

// ctlRetainDeadPane leaves what `remain-on-exit` leaves of a session's ended
// process: its tmux session with a dead pane.
func ctlRetainDeadPane(ctx context.Context, name, socket string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	if err := h.requireDeckRequestedSocket(socket); err != nil {
		return err
	}
	alias, target := h.socketAlias(socket), "deck_"+name
	for _, args := range [][]string{
		{"new-session", "-d", "-s", target, "sleep 60", ";", "set-option", "-w", "-t", target + ":", "remain-on-exit", "on"},
		{"respawn-pane", "-k", "-t", target + ":", "exit 3"},
	} {
		if out, err := tmuxOutputOnSocket(ctx, h, alias, args...); err != nil {
			return fmt.Errorf("make a dead pane: %w: %s", err, out)
		}
	}
	deadline := time.Now().Add(ctlNewObserveDeadline)
	for {
		out, err := tmuxOutputOnSocket(ctx, h, alias, "list-panes", "-t", target+":", "-F", "#{pane_dead}")
		if err == nil && strings.TrimSpace(out) == "1" {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the pane of %q never died: %q, %w", name, out, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// ctlHookFiles are the files the leaving hooks write.
func ctlHookFiles(h *ScenarioHarness) []string {
	return []string{filepath.Join(h.Home, "post-destroy-ran"), filepath.Join(h.Home, "event-hook-ran")}
}

// ctlSetLeavingHooks configures both hooks of the default profile and turns
// the event hook on for the sessions it already has.
func ctlSetLeavingHooks(ctx context.Context) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	files := ctlHookFiles(h)
	script := filepath.Join(h.Home, "leave-event-file.sh")
	if err := testexec.WriteFile(script, []byte("#!/bin/sh\ncat >/dev/null\n: >'"+files[1]+"'\n"), 0o700); err != nil {
		return err
	}
	config := filepath.Join(h.Home, "config.toml")
	old, err := os.ReadFile(config)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	lines := fmt.Sprintf("post_destroy = %q\nevent_hook = %q\nevent_hook_default = true\nevent_hook_events = [\"started\", \"resumed\", \"waiting\", \"idle\", \"error\", \"ended\", \"killed\", \"renamed\"]\n", ": >'"+files[0]+"'", script)
	if err := os.WriteFile(config, append([]byte(lines), old...), 0o600); err != nil { //nolint:gosec // G703: the scenario's own temporary home
		return err
	}
	return ctlProfileExec(ctx, h, "default", `UPDATE sessions SET event_hook_enabled = 1`)
}

func ctlNoHookLeftAFile(ctx context.Context) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	for _, file := range ctlHookFiles(h) {
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			return fmt.Errorf("%s: %w, want no such file", file, err)
		}
	}
	return nil
}

// ctlHookLeftItsFile waits for the file of one of the leaving hooks: the
// proof that it would have left one during the move.
func ctlHookLeftItsFile(ctx context.Context, hook string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	file := ctlHookFiles(h)[0]
	if hook == "event hook" {
		file = ctlHookFiles(h)[1]
	}
	return waitForFile(file, ctlNewObserveDeadline)
}

func (m *ctlMovedSession) remember(ctx context.Context, name, profile string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	if m.row, err = ctlProfileValue(ctx, h, profile, ctlMovedRow, name); err != nil {
		return err
	}
	fields := strings.SplitN(m.row, "|", 5)
	m.id, m.conversation, m.cwd, m.permission = fields[0], fields[1], fields[2], fields[3]
	m.transcript = ctlClaudeTranscript(h, m.cwd, m.conversation)
	if m.bytes, err = os.ReadFile(m.transcript); err != nil {
		return fmt.Errorf("read the transcript of %q: %w", name, err)
	}
	return nil
}

func (m *ctlMovedSession) sameTranscript(name string) error {
	after, err := os.ReadFile(m.transcript)
	if err != nil {
		return fmt.Errorf("read the transcript of %q: %w", name, err)
	}
	if !bytes.Equal(after, m.bytes) {
		return fmt.Errorf("the transcript of %q changed: %d bytes, was %d", name, len(after), len(m.bytes))
	}
	return nil
}

func (m *ctlMovedSession) sameRow(ctx context.Context, name, profile string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	row, err := ctlProfileValue(ctx, h, profile, ctlMovedRow, name)
	if err != nil {
		return err
	}
	if row != m.row {
		return fmt.Errorf("session %q of profile %q is %q, was %q", name, profile, row, m.row)
	}
	return nil
}

// resumedAsRemembered reads the launch record of profile's audit log and the
// working directory of the pane on profile's socket.
func (m *ctlMovedSession) resumedAsRemembered(ctx context.Context, name, profile string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	log, err := os.ReadFile(filepath.Join(ctlProfileDir(h, profile), "log", "deck.jsonl"))
	if err != nil {
		return err
	}
	var launch string
	for _, line := range strings.Split(string(log), "\n") {
		if strings.Contains(line, `"event":"launch"`) && strings.Contains(line, m.id) {
			launch = line
		}
	}
	for _, want := range []string{`"--resume","` + m.conversation + `"`, `"--permission-mode","` + m.permission + `"`, `"launch-arg-marker"`} {
		if !strings.Contains(launch, want) {
			return fmt.Errorf("the launch of %q in profile %q lacks %s: %s", name, profile, want, launch)
		}
	}
	slug, err := ctlProfileValue(ctx, h, profile, `SELECT slug FROM sessions WHERE name = ?`, name)
	if err != nil {
		return err
	}
	out, err := tmuxOutputOnSocket(ctx, h, h.socketAlias("deck-"+profile), "list-panes", "-t", "=deck_"+slug+":", "-F", "#{pane_current_path}")
	if err != nil || strings.TrimSpace(out) != m.cwd {
		return fmt.Errorf("the pane of %q runs in %q (%w), want %q", name, strings.TrimSpace(out), err, m.cwd)
	}
	return nil
}

func waitForFile(path string, within time.Duration) error {
	deadline := time.Now().Add(within)
	for {
		_, err := os.Stat(path)
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s was never written: %w", path, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
