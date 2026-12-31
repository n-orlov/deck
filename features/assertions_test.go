package features

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cucumber/godog"
	"github.com/n-orlov/deck/internal/racebuild"
	"github.com/n-orlov/deck/internal/testexec"
	_ "modernc.org/sqlite"
)

// registerBlackBoxAssertionSteps deliberately talks only to the released deck
// binary, tmux CLI, SQLite file, audit JSONL, and filesystem. It never imports
// a deck internal package, so features observe the same contracts as users.
func registerBlackBoxAssertionSteps(sc *godog.ScenarioContext) {
	sc.Step(`^deck client "([^"]+)" is started$`, startNamedClient)
	sc.Step(`^deck client "([^"]+)" sends "([^"]*)"$`, sendClientKeys)
	sc.Step(`^deck client "([^"]+)" screen contains "([^"]+)"$`, clientScreenContains)
	sc.Step(`^within one configured reconcile interval deck client "([^"]+)" screen contains "([^"]+)"$`, clientScreenContainsWithinReconcileInterval)
	sc.Step(`^within one configured reconcile interval deck client "([^"]+)" screen does not contain "([^"]+)"$`, clientScreenDoesNotContainWithinReconcileInterval)
	sc.Step(`^after one configured reconcile interval deck client "([^"]+)" screen still contains "([^"]+)"$`, clientScreenStillContainsAfterReconcileInterval)
	sc.Step(`^after one configured reconcile interval deck client "([^"]+)" row "([^"]+)" does not contain "([^"]+)"$`, clientRowDoesNotContainAfterReconcileInterval)
	sc.Step(`^the private tmux session "([^"]+)" exists$`, privateSessionExists)
	sc.Step(`^the private tmux session "([^"]+)" has one pane in "([^"]+)"$`, privateSessionPaneCWD)
	sc.Step(`^the private tmux session "([^"]+)" has exactly one pane running "([^"]+)"$`, privateSessionPaneCommand)
	sc.Step(`^the private tmux session "([^"]+)" has one pane in the created working directory$`, privateSessionPaneInCreatedWorkingDir)
	sc.Step(`^the private tmux option "([^"]+)" is "([^"]+)"$`, privateOptionIs)
	sc.Step(`^the state database has schema version ([0-9]+)$`, databaseSchemaVersion)
	sc.Step(`^the state database journal mode is "([^"]+)"$`, databaseJournalMode)
	sc.Step(`^the state database has a table "([^"]+)"$`, databaseHasTable)
	sc.Step(`^the state database contains session "([^"]+)" with status "([^"]+)"$`, databaseSessionStatus)
	sc.Step(`^the state database contains session "([^"]+)"$`, databaseContainsSession)
	sc.Step(`^the state database session "([^"]+)" is "([^"]+)" from "([^"]+)" with killed_by_user=([01])$`, databaseSessionTerminalFields)
	sc.Step(`^the released running hook fires for session "([^"]+)"$`, releasedRunningHookForSession)
	sc.Step(`^the released waiting hook fires for session "([^"]+)"$`, releasedWaitingHookForSession)
	sc.Step(`^the state database session "([^"]+)" is "([^"]+)" from "([^"]+)" and is (seen|unseen), with notify_epoch=([0-9]+), and ([0-9]+) attached events?$`, databaseSessionSeenFields)
	sc.Step(`^after one configured reconcile interval deck client "([^"]+)" row "([^"]+)" still contains "([^"]+)"$`, clientRowStillContainsAfterReconcileInterval)
	sc.Step(`^the state database session "([^"]+)" has ([0-9]+) attached events?$`, databaseSessionAttachedEventCount)
	sc.Step(`^the audit log is valid JSONL$`, auditLogIsJSONL)
	sc.Step(`^the audit log contains event "([^"]+)" for a session$`, auditContainsSessionEvent)
	sc.Step(`^the scenario home has mode "([0-7]+)"$`, scenarioHomeMode)
	sc.Step(`^the state database has mode "([0-7]+)"$`, stateDatabaseMode)
	sc.Step(`^deck client "([^"]+)" creates shell session "([^"]+)"$`, clientCreatesShellSession)
	sc.Step(`^the private tmux session "([^"]+)" does not exist$`, privateSessionDoesNotExist)
	sc.Step(`^the private tmux sessions "([^"]+)" and "([^"]+)" do not exist$`, privateSessionsDoNotExist)
	sc.Step(`^the default tmux socket does not have session "([^"]+)"$`, defaultSessionDoesNotExist)
	sc.Step(`^deck client "([^"]+)" attempts shell session "([^"]+)"$`, clientAttemptsShellSession)
	sc.Step(`^deck client "([^"]+)" closes the create modal$`, clientClosesCreateModal)
	sc.Step(`^deck client "([^"]+)" is started without tmux$`, startClientWithoutTMux)
	sc.Step(`^deck client "([^"]+)" is started with tmux version "([^"]+)"$`, startClientWithTMuxVersion)
	sc.Step(`^deck client "([^"]+)" attaches to and detaches from its session$`, clientAttachesAndDetaches)
	sc.Step(`^deck client "([^"]+)" attaches to and detaches from its selected agent$`, clientAttachesToSelectedAgentAndDetaches)
	sc.Step(`^deck client "([^"]+)" kills its selected session$`, clientKillsSelectedSession)
	sc.Step(`^deck client "([^"]+)" is killed with SIGKILL$`, clientIsKilledWithSIGKILL)
	sc.Step(`^the agent process "([^"]+)" in private tmux session "([^"]+)" is killed with SIGKILL$`, agentProcessInPrivateSessionIsKilledWithSIGKILL)
	sc.Step(`^the private tmux session "([^"]+)" retains a dead pane with a nonzero termination$`, privateSessionRetainsNonzeroDeadPane)
	sc.Step(`^the created working-directory sentinel is unchanged$`, createdSentinelIsUnchanged)
	sc.Step(`^deck client "([^"]+)" exits cleanly$`, clientExitsCleanly)
}

func assertionHarness(ctx context.Context) (*ScenarioHarness, error) { return scenarioHarness(ctx) }

func startNamedClient(ctx context.Context, name string) (err error) {
	defer withholdPromptsFrom(ctx, &err)
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	client, err := h.StartNamedClient(ctx, name)
	if err != nil {
		return err
	}
	return client.WaitForFrame(ctx, false, "deck - sessions")
}

func sendClientKeys(ctx context.Context, name, keys string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	client, err := h.Client(name)
	if err != nil {
		return err
	}
	if err := client.Send(keys); err != nil {
		return err
	}
	// A pty write burst of the same raw key deck's input loop processes back
	// to back can coalesce/drop all but the first byte (the pacing gotcha
	// this package already documents), most visibly when a scenario cycles
	// `|` repeatedly through every layout mode; a short pause after every
	// send lets this step's keystroke land before the next one is written,
	// matching the pacing every other repeated-keystroke step already needs.
	time.Sleep(25 * time.Millisecond)
	return nil
}

func clientScreenContains(ctx context.Context, name, want string) (err error) {
	defer withholdPromptsFrom(ctx, &err)
	return clientScreenContainsBefore(ctx, name, want, 5*time.Second)
}

// clientScreenContainsWithinReconcileInterval makes the multi-client timing
// contract observable. The deadline is one DECK_RECONCILE_MS cadence plus a
// bounded allowance for the scheduled tick's tmux/SQLite work and PTY render;
// unlike the general-purpose timeout, it cannot conceal a missed tick.
func clientScreenContainsWithinReconcileInterval(ctx context.Context, name, want string) error {
	return clientScreenContainsBefore(ctx, name, want, reconcileIntervalPollDeadline(racebuild.Enabled))
}

// clientScreenStillContainsAfterReconcileInterval is deliberately not a
// polling assertion: it waits out a complete cadence before inspecting the
// current frame. This proves a value visible immediately after creation also
// survives a subsequent released-binary reconciliation pass.
func clientScreenStillContainsAfterReconcileInterval(ctx context.Context, name, want string) error {
	timer := time.NewTimer(scenarioReconcileInterval + 100*time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
	}

	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	client, err := h.Client(name)
	if err != nil {
		return err
	}
	frame := client.Frame(false)
	if !strings.Contains(frame, want) {
		return fmt.Errorf("client %q does not still show %q after reconcile interval %s:\n%s", name, want, scenarioReconcileInterval, frame)
	}
	return nil
}

// clientRowStillContainsAfterReconcileInterval waits one reconcile interval,
// then asserts the row still shows want: the positive twin of the step above
// for a marker (the unseen "!") that must survive looking at the row (R320).
func clientRowStillContainsAfterReconcileInterval(ctx context.Context, clientName, sessionName, want string) error {
	timer := time.NewTimer(scenarioReconcileInterval + 100*time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
	}
	return clientRowStillContains(ctx, clientName, sessionName, want)
}

// clientRowStillContains asserts the session's own sidebar row (never a
// preview line that echoes its name) shows want as one of its badges.
func clientRowStillContains(ctx context.Context, clientName, sessionName, want string) error {
	runs, err := clientRowBadgeRuns(ctx, clientName, sessionName)
	if err != nil {
		return err
	}
	for _, run := range runs {
		if slices.Contains(run, want) {
			return nil
		}
	}
	return fmt.Errorf("deck client %q row %q no longer contains %q: %s", clientName, sessionName, want, strings.Join(runs[0], " "))
}

func clientRowDoesNotContainAfterReconcileInterval(ctx context.Context, clientName, sessionName, unwanted string) error {
	timer := time.NewTimer(scenarioReconcileInterval + 100*time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
	}
	return clientRowDoesNotContain(ctx, clientName, sessionName, unwanted)
}

// clientScreenDoesNotContainWithinReconcileInterval is the polling negation of
// clientScreenContainsWithinReconcileInterval: it passes as soon as the frame
// stops showing unwanted, within the same deadline. A one-shot Frame check
// races the TUI applying an async result (e.g. R's sessionRestarted) that
// the store and the pane have already reflected.
func clientScreenDoesNotContainWithinReconcileInterval(ctx context.Context, name, unwanted string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	client, err := h.Client(name)
	if err != nil {
		return err
	}
	timeout := reconcileIntervalPollDeadline(racebuild.Enabled)
	wait, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := client.WaitForFrameGone(wait, false, unwanted); err != nil {
		return fmt.Errorf("client %q still showed %q after %s: %w", name, unwanted, timeout, err)
	}
	return nil
}

func clientScreenContainsBefore(ctx context.Context, name, want string, timeout time.Duration) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	client, err := h.Client(name)
	if err != nil {
		return err
	}
	wait, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := client.WaitForFrame(wait, false, want); err != nil {
		return fmt.Errorf("client %q did not show %q within %s: %w", name, want, timeout, err)
	}
	return nil
}

func tmuxOutput(ctx context.Context, h *ScenarioHarness, args ...string) ([]byte, error) {
	commandCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	output, err := exec.CommandContext(commandCtx, "tmux", append([]string{"-L", h.Socket}, args...)...).CombinedOutput()
	if err != nil {
		return output, fmt.Errorf("tmux -L %s %s: %w: %s", h.Socket, strings.Join(args, " "), err, strings.TrimSpace(string(output)))
	}
	if len(args) > 0 && args[0] == "capture-pane" {
		// A pane capture is pane text: a private scenario withholds it
		// from any message that quotes it.
		h.paneText.record(string(output))
	}
	return output, nil
}

// agentProcessInPrivateSessionIsKilledWithSIGKILL deliberately discovers the
// process through tmux's pane facts and signals that OS process. It does not
// use kill-pane/kill-session and does not touch any ScreenDriver (deck client).
func agentProcessInPrivateSessionIsKilledWithSIGKILL(ctx context.Context, wantCommand, session string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	// Whatever deadline the caller's context has (or lacks), the step spends at
	// most the launch budget on pane queries.
	ctx, cancel := context.WithTimeout(ctx, fakeAgentLaunchBudget)
	defer cancel()
	output, err := tmuxOutput(ctx, h, "list-panes", "-t", session, "-F", "#{pane_pid}|#{pane_current_command}|#{pane_dead}")
	if err != nil {
		return fmt.Errorf("locate agent process in session %q: %w", session, err)
	}
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	if len(lines) != 1 {
		return fmt.Errorf("session %q has %d panes, want exactly one: %q", session, len(lines), strings.TrimSpace(string(output)))
	}
	fields := strings.Split(lines[0], "|")
	if len(fields) != 3 {
		return fmt.Errorf("parse pane facts for session %q: %q", session, lines[0])
	}
	pid, err := strconv.Atoi(fields[0])
	if err != nil {
		return fmt.Errorf("parse pane PID for session %q from %q: %w", session, fields[0], err)
	}
	if pid <= 0 {
		return fmt.Errorf("pane PID for session %q = %d, want positive", session, pid)
	}
	if fields[1] != wantCommand {
		return fmt.Errorf("session %q pane process command = %q, want agent %q", session, fields[1], wantCommand)
	}
	if fields[2] != "0" {
		return fmt.Errorf("session %q pane is already dead", session)
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return fmt.Errorf("find agent process %d in session %q: %w", pid, session, err)
	}
	if err := process.Signal(syscall.SIGKILL); err != nil {
		return fmt.Errorf("SIGKILL agent process %d in session %q: %w", pid, session, err)
	}
	return nil
}

func privateSessionRetainsNonzeroDeadPane(ctx context.Context, session string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(3 * time.Second)
	var facts string
	for time.Now().Before(deadline) {
		output, queryErr := tmuxOutput(ctx, h, "list-panes", "-t", session, "-F", "#{pane_dead}|#{pane_dead_status}|#{pane_dead_signal}")
		if queryErr == nil {
			facts = strings.TrimSpace(string(output))
			fields := strings.Split(facts, "|")
			if len(fields) == 3 && fields[0] == "1" {
				// tmux reports an ordinary nonzero exit in pane_dead_status,
				// but a SIGKILL in pane_dead_signal with an empty status.
				// Either is a nonzero process termination retained by
				// remain-on-exit=failed.
				for _, value := range fields[1:] {
					termination, parseErr := strconv.Atoi(value)
					if parseErr == nil && termination != 0 {
						return nil
					}
				}
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	return fmt.Errorf("private tmux session %q did not retain a nonzero dead pane; last facts %q", session, facts)
}

func waitForPrivateSession(ctx context.Context, name string) error {
	for {
		if err := privateSessionExists(ctx, name); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for private tmux session %q: %w", name, ctx.Err())
		case <-time.After(25 * time.Millisecond):
		}
	}
}

// privateSessionDoesNotExist polls has-session to a deadline rather than
// checking once. tmux's own session teardown (kill-session, remain-on-exit
// reaping, deck's reconcile loop tearing down an orphan) is asynchronous
// with whatever action the scenario just took, so a single has-session call
// races the very teardown it means to observe; a scenario that presses the
// key which tears the session down and immediately asserts absence can
// observe tmux's session table before the teardown lands. This mirrors
// clientScreenStopsContaining's polling shape (features/preview_test.go)
// rather than widening the fixed 5s command timeout used elsewhere.
func privateSessionDoesNotExist(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	const wait = 3 * time.Second
	deadline := time.Now().Add(wait)
	var lastOutput string
	for {
		commandCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		output, err := exec.CommandContext(commandCtx, "tmux", "-L", h.Socket, "has-session", "-t", name).CombinedOutput()
		cancel()
		if err != nil {
			return nil
		}
		lastOutput = strings.TrimSpace(string(output))
		if time.Now().After(deadline) {
			return fmt.Errorf("private tmux session %q still existed after waiting %s: %s", name, wait, lastOutput)
		}
		time.Sleep(observationPoll)
	}
}

// privateSessionsDoNotExist is privateSessionDoesNotExist for several
// sessions behind one tmux process per poll. A scenario that checks a batch
// kill inside the live undo window pays for one tmux spawn instead of one per
// session.
func privateSessionsDoNotExist(ctx context.Context, first, second string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	return waitForPrivateSessionsGone(ctx, h.Socket, 3*time.Second, first, second)
}

// waitForPrivateSessionsGone polls the private socket's session list until
// none of names is listed. A socket with no server has no sessions. wait is
// the whole observation budget: every listing and every pause between polls
// is spent from it.
func waitForPrivateSessionsGone(ctx context.Context, socket string, wait time.Duration, names ...string) error {
	deadline := time.Now().Add(wait)
	var present []string
	for first := true; ; first = false {
		if !first && !time.Now().Before(deadline) {
			return fmt.Errorf("private tmux sessions %q still existed after waiting %s", present, wait)
		}
		listed, err := listPrivateSessionNamesBefore(ctx, socket, deadline)
		if errors.Is(err, errListingDeadline) && len(present) != 0 {
			return fmt.Errorf("private tmux sessions %q still existed after waiting %s", present, wait)
		}
		if err != nil {
			return err
		}
		present = nil
		for _, name := range listed {
			if slices.Contains(names, name) {
				present = append(present, name)
			}
		}
		if len(present) == 0 {
			return nil
		}
		pauseBefore(deadline, observationPoll)
	}
}

// privateListSettle is the whole budget of a one-shot session listing: the
// listing subprocess and any wait for a shutting-down tmux server to finish
// going away are spent from it together.
const privateListSettle = 5 * time.Second

// listPrivateSessionNames is listPrivateSessionNamesBefore with settle as the
// budget from now.
func listPrivateSessionNames(ctx context.Context, socket string, settle time.Duration) ([]string, error) {
	return listPrivateSessionNamesBefore(ctx, socket, time.Now().Add(settle))
}

// errListingDeadline marks a listing that did not answer within its budget.
var errListingDeadline = errors.New("list-sessions did not answer before its deadline")

// listPrivateSessionNamesBefore returns the session names on the private
// socket; a socket with no server (or no socket file) has none. A client that
// connects while the server is exiting (its last session just ended, or
// kill-server) is told the server "exited unexpectedly": that server is going
// away, so the list is retried until it answers "no server running" or
// deadline passes. Each listing subprocess runs under deadline, and an answer
// that arrives after it is an error, not an observation. A listing cut off by
// deadline before it printed anything leaves the previous answer as the one
// the deadline error reports.
func listPrivateSessionNamesBefore(ctx context.Context, socket string, deadline time.Time) ([]string, error) {
	return listPrivateSessionNamesWith(ctx, socket, deadline, tmuxListSessions)
}

// listSessionsRun is one list-sessions invocation: its combined output and its
// error.
type listSessionsRun func(ctx context.Context, socket string) ([]byte, error)

// tmuxListSessions runs the real tmux client on the private socket.
func tmuxListSessions(ctx context.Context, socket string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "tmux", "-L", socket, "list-sessions", "-F", "#{session_name}")
	cmd.WaitDelay = 50 * time.Millisecond
	return cmd.CombinedOutput()
}

// listPrivateSessionNamesWith is listPrivateSessionNamesBefore with the
// list-sessions invocation supplied by run.
func listPrivateSessionNamesWith(ctx context.Context, socket string, deadline time.Time, run listSessionsRun) ([]string, error) {
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	var last string
	for first := true; ; first = false {
		if !first && !time.Now().Before(deadline) {
			return nil, fmt.Errorf("tmux -L %s %w: %s", socket, errListingDeadline, last)
		}
		output, err := run(ctx, socket)
		if answer := strings.TrimSpace(string(output)); answer != "" || ctx.Err() == nil {
			last = answer
		}
		if !time.Now().Before(deadline) {
			return nil, fmt.Errorf("tmux -L %s %w: %s", socket, errListingDeadline, last)
		}
		if err == nil {
			return strings.Fields(last), nil
		}
		if strings.Contains(last, "no server running") || strings.Contains(last, "no sessions") ||
			strings.Contains(last, "error connecting to") && strings.Contains(last, "No such file or directory") {
			return nil, nil
		}
		if !strings.Contains(last, "server exited unexpectedly") {
			return nil, fmt.Errorf("tmux -L %s list-sessions: %w: %s", socket, err, last)
		}
		pauseBefore(deadline, observationPoll)
	}
}

// pauseBefore sleeps for d, or until deadline if that comes first.
func pauseBefore(deadline time.Time, d time.Duration) {
	time.Sleep(min(d, time.Until(deadline)))
}

func privateSessionExists(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	output, err := tmuxOutput(ctx, h, "has-session", "-t", name)
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(output)) != "" {
		return fmt.Errorf("unexpected has-session output for %q: %q", name, output)
	}
	return nil
}

// defaultSessionDoesNotExist proves the managed name was not created on the
// user's ordinary tmux socket. Unlike the private helpers, this deliberately
// omits -L and does not attempt to create a default server.
func defaultSessionDoesNotExist(ctx context.Context, name string) error {
	commandCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	output, err := exec.CommandContext(commandCtx, "tmux", "has-session", "-t", name).CombinedOutput()
	if err == nil {
		return fmt.Errorf("default tmux socket unexpectedly has deck session %q: %s", name, strings.TrimSpace(string(output)))
	}
	return nil
}

func privateSessionPaneInCreatedWorkingDir(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	if h.workingDir == "" {
		return errors.New("no scenario working directory was created")
	}
	return privateSessionPaneCWD(ctx, name, h.workingDir)
}

// privateSessionPaneCommand observes the process tmux reports for the one
// managed pane. This is intentionally a direct query against the scenario's
// private socket rather than a product-internal launch assertion.
func privateSessionPaneCommand(ctx context.Context, name, wantCommand string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	output, err := tmuxOutput(ctx, h, "list-panes", "-t", name, "-F", "#{pane_current_command}")
	if err != nil {
		return err
	}
	commands := strings.Fields(string(output))
	if len(commands) != 1 {
		return fmt.Errorf("private session %q has %d pane commands, want one: %q", name, len(commands), output)
	}
	if commands[0] != wantCommand {
		return fmt.Errorf("private session %q pane command = %q, want %q", name, commands[0], wantCommand)
	}
	return nil
}

func privateSessionPaneCWD(ctx context.Context, name, wantCWD string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	output, err := tmuxOutput(ctx, h, "list-panes", "-t", name, "-F", "#{pane_current_path}")
	if err != nil {
		return err
	}
	paths := strings.Fields(string(output))
	if len(paths) != 1 {
		return fmt.Errorf("private session %q has %d panes, want one: %q", name, len(paths), output)
	}
	wantCWD, err = filepath.Abs(wantCWD)
	if err != nil {
		return err
	}
	if paths[0] != wantCWD {
		return fmt.Errorf("private session %q pane cwd = %q, want %q", name, paths[0], wantCWD)
	}
	return nil
}

func privateOptionIs(ctx context.Context, option, want string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	// exit-empty is a server option; aggressive-resize is a window option; the
	// other two are global session options. Query their actual scopes directly.
	args := []string{"show-options", "-g", option}
	if option == "exit-empty" {
		args = []string{"show-options", "-s", option}
	}
	if option == "aggressive-resize" {
		args = []string{"show-window-options", "-g", option}
	}
	output, err := tmuxOutput(ctx, h, args...)
	if err != nil {
		return err
	}
	fields := strings.Fields(string(output))
	if len(fields) != 2 || fields[0] != option || fields[1] != want {
		return fmt.Errorf("private tmux option %q = %q, want %q", option, strings.TrimSpace(string(output)), option+" "+want)
	}
	return nil
}

func openObservedDatabase(h *ScenarioHarness) (*sql.DB, error) {
	db, err := sql.Open("sqlite", filepath.Join(h.Home, "state.db"))
	if err != nil {
		return nil, err
	}
	// Observers race real released clients. Keep the connection-local busy
	// policy aligned with the product store so a transient WAL writer never
	// turns an external read assertion into an immediate SQLITE_BUSY failure.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if _, err := db.Exec(`PRAGMA busy_timeout=5000`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("configure observed database: %w", err)
	}
	return db, nil
}

// observedConnection is a state-database connection together with the file it
// was opened on.
type observedConnection struct {
	db   *sql.DB
	file os.FileInfo
}

// observedDatabase returns the harness's long-lived read connection to the
// state database, reopening it when the file at that path is a different one
// (a scenario that replaces state.db). The caller must not close it.
//
// A step that polls the database inside a live undo or delete grace window
// (200ms, real wall clock) spends that window on every observation, and
// opening a database per poll is the largest share of an observation.
// Querying an open connection keeps the observation chain between a kill or
// delete and the u that undoes it a small fraction of the window.
func (h *ScenarioHarness) observedDatabase() (*sql.DB, error) {
	path := filepath.Join(h.Home, "state.db")
	info, err := os.Stat(path)
	if err == nil && h.observer != nil && os.SameFile(info, h.observer.file) {
		return h.observer.db, nil
	}
	if h.observer != nil {
		_ = h.observer.db.Close()
		h.observer = nil
	}
	db, err := openObservedDatabase(h)
	if err != nil {
		return nil, err
	}
	// The pragma in openObservedDatabase opened the file, so it exists now.
	info, err = os.Stat(path)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	h.observer = &observedConnection{db: db, file: info}
	return db, nil
}

// observationPoll is the gap between two polls of a state or tmux assertion
// that can race a live undo or delete grace window.
const observationPoll = 5 * time.Millisecond

func databaseSchemaVersion(ctx context.Context, want int) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := openObservedDatabase(h)
	if err != nil {
		return err
	}
	defer db.Close()
	var got int
	if err := db.QueryRowContext(ctx, `SELECT version FROM meta WHERE key = 'schema_version'`).Scan(&got); err != nil {
		return fmt.Errorf("observe schema version: %w", err)
	}
	if got != want {
		return fmt.Errorf("schema version = %d, want %d", got, want)
	}
	return nil
}

func databaseHasTable(ctx context.Context, table string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := openObservedDatabase(h)
	if err != nil {
		return err
	}
	defer db.Close()
	var count int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&count); err != nil {
		return fmt.Errorf("observe table %s: %w", table, err)
	}
	if count != 1 {
		return fmt.Errorf("table %s count = %d, want 1", table, count)
	}
	return nil
}

func databaseJournalMode(ctx context.Context, want string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := openObservedDatabase(h)
	if err != nil {
		return err
	}
	defer db.Close()
	var got string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&got); err != nil {
		return fmt.Errorf("observe journal mode: %w", err)
	}
	if !strings.EqualFold(got, want) {
		return fmt.Errorf("journal mode = %q, want %q", got, want)
	}
	return nil
}

func databaseSessionTerminalFields(ctx context.Context, name, wantStatus, wantSource string, wantKilled int) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := openObservedDatabase(h)
	if err != nil {
		return err
	}
	defer db.Close()

	var status, source string
	var killed int
	if err := db.QueryRowContext(ctx, `SELECT status, status_source, killed_by_user FROM sessions WHERE name = ?`, name).Scan(&status, &source, &killed); err != nil {
		return fmt.Errorf("observe terminal fields for session %q: %w", name, err)
	}
	if status != wantStatus || source != wantSource || killed != wantKilled {
		return fmt.Errorf("session %q terminal fields = status %q, source %q, killed_by_user=%d; want %q, %q, %d", name, status, source, killed, wantStatus, wantSource, wantKilled)
	}
	return nil
}

// releasedRunningHookForSession invokes the hidden released-binary receiver
// immediately, with no clock advance or fixture sleep between the preceding
// user-kill assertion and this process. Using the injected durable row ID
// exercises the same fallback identity that deck supplies to a real pane.
func releasedRunningHookForSession(ctx context.Context, name string) error {
	// UserPromptSubmit is what enters running; SessionStart lands on idle (R307).
	return releasedHookForSession(ctx, name, `{"hook_event_name":"UserPromptSubmit"}`)
}

func releasedWaitingHookForSession(ctx context.Context, name string) error {
	return releasedHookForSession(ctx, name, `{"hook_event_name":"Notification","notification_type":"permission_prompt"}`)
}

func releasedHookForSession(ctx context.Context, name, payload string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := openObservedDatabase(h)
	if err != nil {
		return err
	}
	var sessionID string
	var leaseOwner string
	if err := db.QueryRowContext(ctx, `SELECT id, COALESCE(launch_lease_owner, '') FROM sessions WHERE name = ?`, name).Scan(&sessionID, &leaseOwner); err != nil {
		_ = db.Close()
		return fmt.Errorf("resolve hook target %q: %w", name, err)
	}
	if err := db.Close(); err != nil {
		return err
	}
	// A real hook process inherits the environment of the pane it runs in, which
	// for a leased launch includes that launch's generation token (issue #11,
	// R74): without it this fixture would be impersonating a pane deck has
	// already replaced, and the receiver would correctly drop the write. The
	// token is read from the row's own launch_lease_owner, i.e. exactly what the
	// current launch exported. A row whose only launch came from create holds
	// none, and then none is exported -- same as the real pane.
	env := []string{"DECK_SESSION_ID=" + sessionID}
	if _, generation, found := strings.Cut(leaseOwner, "#"); found && generation != "" {
		env = append(env, "DECK_LAUNCH_GENERATION="+generation)
	}

	commandCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(commandCtx, h.Binary, "_hook")
	cmd.Env = append(os.Environ(), h.Environment(env...)...)
	cmd.Stdin = strings.NewReader(payload)
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("released hook for session %q: %w: %s", name, err, strings.TrimSpace(string(output)))
	}
	return nil
}

// databaseSessionSeenFields is the seen-vocabulary form of
// databaseSessionAttentionFields: "seen" means seen_status_at = status_at.
func databaseSessionSeenFields(ctx context.Context, name, wantStatus, wantSource, seen string, wantEpoch, wantAttachedEvents int) error {
	wantSeen := 0
	if seen == "seen" {
		wantSeen = 1
	}
	return databaseSessionAttentionFields(ctx, name, wantStatus, wantSource, wantSeen, wantEpoch, wantAttachedEvents)
}

func databaseSessionAttentionFields(ctx context.Context, name, wantStatus, wantSource string, wantSeen, wantEpoch, wantAttachedEvents int) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := openObservedDatabase(h)
	if err != nil {
		return err
	}
	defer db.Close()
	var status, source, sessionID string
	var seen, epoch, attachedEvents int
	if err := db.QueryRowContext(ctx, `SELECT id, status, status_source, (seen_status_at = status_at), notify_epoch FROM sessions WHERE name = ?`, name).Scan(
		&sessionID, &status, &source, &seen, &epoch); err != nil {
		return fmt.Errorf("observe attention fields for session %q: %w", name, err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM events WHERE session_id = ? AND kind = 'attached'`, sessionID).Scan(&attachedEvents); err != nil {
		return fmt.Errorf("observe attached events for session %q: %w", name, err)
	}
	if status != wantStatus || source != wantSource || seen != wantSeen || epoch != wantEpoch || attachedEvents != wantAttachedEvents {
		return fmt.Errorf("session %q attention fields = status %q source %q seen=%d notify_epoch=%d attached_events=%d; want %q %q %d %d %d",
			name, status, source, seen, epoch, attachedEvents, wantStatus, wantSource, wantSeen, wantEpoch, wantAttachedEvents)
	}
	return nil
}

// databaseSessionAttachedEventCount is the narrower counterpart of
// databaseSessionAttentionFields for scenarios that only need to prove
// requirement 24 (a mouse gesture reaching the hidden main view while a
// full-screen takeover is painted must never attach) -- pinning the
// session's status/status_source/seen/notify_epoch as well would
// couple this proof to unrelated probe timing.
func databaseSessionAttachedEventCount(ctx context.Context, name string, wantAttachedEvents int) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := openObservedDatabase(h)
	if err != nil {
		return err
	}
	defer db.Close()
	var sessionID string
	if err := db.QueryRowContext(ctx, `SELECT id FROM sessions WHERE name = ?`, name).Scan(&sessionID); err != nil {
		return fmt.Errorf("observe session id for %q: %w", name, err)
	}
	var attachedEvents int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM events WHERE session_id = ? AND kind = 'attached'`, sessionID).Scan(&attachedEvents); err != nil {
		return fmt.Errorf("observe attached events for session %q: %w", name, err)
	}
	if attachedEvents != wantAttachedEvents {
		return fmt.Errorf("session %q has %d attached event(s), want %d", name, attachedEvents, wantAttachedEvents)
	}
	return nil
}

func databaseContainsSession(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := openObservedDatabase(h)
	if err != nil {
		return err
	}
	defer db.Close()
	var count int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sessions WHERE name = ?", name).Scan(&count); err != nil {
		return fmt.Errorf("observe durable session %q: %w", name, err)
	}
	if count != 1 {
		return fmt.Errorf("durable session %q count = %d, want 1", name, count)
	}
	return nil
}

func databaseSessionStatus(ctx context.Context, name, want string) (err error) {
	defer withholdPromptsFrom(ctx, &err)
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := h.observedDatabase()
	if err != nil {
		return err
	}
	// Poll rather than reading once: a session that just finished launching
	// (e.g. an agent fixture exiting on its own into "stopped") settles on
	// its own schedule, and this step is also used to observe several
	// sessions created back-to-back in one scenario.
	deadline := time.Now().Add(defaultWaitDeadline)
	var got string
	for {
		if err := db.QueryRowContext(ctx, "SELECT status FROM sessions WHERE name = ?", name).Scan(&got); err != nil {
			return fmt.Errorf("observe session %q: %w", name, err)
		}
		if got == want {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("session %q status = %q, want %q", name, got, want)
		}
		time.Sleep(observationPoll)
	}
}

func readAudit(h *ScenarioHarness) ([]map[string]json.RawMessage, error) {
	return readAuditFile(filepath.Join(h.Home, "log", "deck.jsonl"))
}

// readAuditFile parses one audit JSONL file (readAudit's body, for any
// state root).
func readAuditFile(path string) ([]map[string]json.RawMessage, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read audit log: %w", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) == 0 || lines[0] == "" {
		return nil, errors.New("audit log is empty")
	}
	records := make([]map[string]json.RawMessage, 0, len(lines))
	for number, line := range lines {
		var record map[string]json.RawMessage
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			return nil, fmt.Errorf("parse audit JSONL line %d: %w", number+1, err)
		}
		if _, ok := record["event"]; !ok {
			return nil, fmt.Errorf("audit JSONL line %d has no event", number+1)
		}
		records = append(records, record)
	}
	return records, nil
}

func auditLogIsJSONL(ctx context.Context) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	_, err = readAudit(h)
	return err
}

func auditContainsSessionEvent(ctx context.Context, want string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	records, err := readAudit(h)
	if err != nil {
		return err
	}
	for _, record := range records {
		var event, sessionID string
		_ = json.Unmarshal(record["event"], &event)
		_ = json.Unmarshal(record["session_id"], &sessionID)
		if event == want && sessionID != "" {
			return nil
		}
	}
	return fmt.Errorf("audit log has no %q event with a session_id", want)
}

func expectedMode(value string) (fs.FileMode, error) {
	parsed, err := strconv.ParseUint(value, 8, 32)
	if err != nil {
		return 0, fmt.Errorf("parse mode %q: %w", value, err)
	}
	return fs.FileMode(parsed), nil
}

func assertMode(path, expected string) error {
	want, err := expectedMode(expected)
	if err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("stat %s: %w", path, err)
	}
	if got := info.Mode().Perm(); got != want {
		return fmt.Errorf("mode of %s = %04o, want %04o", path, got, want)
	}
	return nil
}

func scenarioHomeMode(ctx context.Context, want string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	return assertMode(h.Home, want)
}

func stateDatabaseMode(ctx context.Context, want string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	return assertMode(filepath.Join(h.Home, "state.db"), want)
}

func clientCreatesShellSession(ctx context.Context, clientName, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	client, err := h.Client(clientName)
	if err != nil {
		return err
	}
	cwd := filepath.Join(h.Home, "walking-skeleton-cwd")
	if err := os.MkdirAll(cwd, 0o700); err != nil {
		return fmt.Errorf("create scenario working directory: %w", err)
	}
	h.workingDir, h.sentinel = cwd, []byte("deck must not alter user cwd\n")
	if err := os.WriteFile(filepath.Join(cwd, "sentinel"), h.sentinel, 0o600); err != nil {
		return fmt.Errorf("write working-directory sentinel: %w", err)
	}
	if err := client.Send("n"); err != nil {
		return err
	}
	// Not a wait on the "Create shell session" title: the modal pre-selects
	// the last-created agent (task 024), so this step has to put the Agent
	// field back on shell itself rather than assume it.
	if err := ensureCreateModalAgent(ctx, client, "shell"); err != nil {
		return err
	}
	if err := client.SendAwaitingVisible(ctx, name, name); err != nil {
		return err
	}
	if err := client.Send("\x1b[B" + cwd + "\r"); err != nil {
		return err
	}
	return waitForSettledSessionRow(ctx, client, name)
}

// waitForSettledSessionRow waits for the just-created session's own sidebar
// row to settle into either "starting" or "running" (task 006, inventory
// mechanism M1). A plain `client.WaitForFrame(ctx, false, "starting")` used
// to be the wait here, but SPEC §7's shell-only fast-forward rule promotes
// a shell row from starting to running the moment tmux reports the pane
// alive -- and WaitForFrame only samples the frame each time d.updated
// fires, so a "starting" render that is overwritten by "running" within
// the very same pty read (or that is simply never rendered at all, when
// the first post-create frame already shows the promoted state) is never
// observed, and the wait ran out the full default deadline even though the
// row settled correctly (36798676638, 36707106029 and the rest of M1's
// attach_scroll/profile_side_by_side failures).
//
// task 006 closed that race by accepting either status WORD
// (frameSidebarRowContains, which parses the trailing badge run text) --
// but the badge run is the LAST thing padTrunc lays down on the row, so a
// session name long enough to fill the sidebar's content width on its own
// pushes the word out of the row entirely, replacing it with a bare
// "..." ellipsis and nothing else (task 008, no_leak_scan.feature:17's own
// 24-character control name "leak-scan-control-9c2f1a": glyph + space +
// name + space already consumes 27 of the sidebar's 33 content columns,
// leaving no room at all for "starting" (8) or "running" (7) --
// sidebarRowBadges correctly reports "no readable status word" rather than
// mis-parsing the truncated field, but a wait that only ever asks for the
// WORD then simply never settles, no matter how long it waits: this is not
// a race, it reproduces every single time (3/3 local runs, 46s each,
// before this fix). Reading the row's own leading STATUS GLYPH instead
// (frameSidebarRowGlyph) closes this at the true root: the glyph is the
// same lossless encoding of session.Status (sidebarStatusGlyph) the word
// is, SPEC §11 always paints it immediately after the gutter -- BEFORE the
// name, so it is never a candidate for the trailing-badge ellipsis
// padTrunc applies -- and it settles the original M1 race exactly as well
// as the word did (same WaitForFrameFunc polling against the same
// d.updated signal), for every session name length, not just short ones.
//
// Task 026 (event_log.feature:11, 1/20 -race): the row being PAINTED is not
// proof the TUI has processed the create's own result. A periodic reload
// can paint the new row first; requirement 52 then moves the selection
// onto it only on the first load after that result (internal/tui
// pendingSelectSessionID), so a navigation step sent in between sees the
// selection move, mistakes it for its own key's effect, and sends its next
// key while the first is still unread. The wait therefore also requires
// the row to be SELECTED, as waitForAgentCreateRecorded does for agents.
// Every caller is the client that just submitted the create.
func waitForSettledSessionRow(ctx context.Context, client *ScreenDriver, rowName string) error {
	pred := func(frame string) bool {
		glyph, selected, ok := frameSidebarRowGlyphSelected(frame, rowName)
		return ok && selected && startingOrRunningRowGlyphs[glyph]
	}
	frame, err := client.WaitForFrameFunc(ctx, false, pred)
	if err != nil {
		return fmt.Errorf("session %q row never settled to starting or running with the create's requirement-52 selection on it: %w\nframe:\n%s", rowName, err, frame)
	}
	return nil
}

// clientAttemptsShellSession drives the real modal through a second name that
// normalizes to an existing slug. The rendered error is the observable UI
// contract; this step neither calls store code nor infers collision locally.
func clientAttemptsShellSession(ctx context.Context, clientName, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	client, err := h.Client(clientName)
	if err != nil {
		return err
	}
	if h.workingDir == "" {
		return errors.New("no scenario working directory was created")
	}
	if err := client.Send("n"); err != nil {
		return err
	}
	// Title-independent (F19): ensureCreateModalAgent forces the Agent
	// field back to shell whatever task 024's "(last used)" pre-selection
	// left it at, rather than a literal wait for "Create shell session"
	// that hangs once a non-shell agent was created earlier in the scenario.
	if err := ensureCreateModalAgent(ctx, client, "shell"); err != nil {
		return err
	}
	if err := client.Send(name); err != nil {
		return err
	}
	time.Sleep(75 * time.Millisecond)
	if err := client.Send("\x1b[B" + h.workingDir + "\r"); err != nil {
		return err
	}
	return client.WaitForFrame(ctx, false, "name collides with existing slug")
}

func clientClosesCreateModal(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	client, err := h.Client(name)
	if err != nil {
		return err
	}
	if err := client.Send("\x1b"); err != nil {
		return err
	}
	return client.WaitForFrame(ctx, false, "deck - sessions")
}

func startClientWithoutTMux(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	path := filepath.Join(h.Home, "missing-tmux-bin")
	if err := os.Mkdir(path, 0o700); err != nil {
		return fmt.Errorf("create missing-tmux PATH: %w", err)
	}
	return startClientWithPath(ctx, h, name, path)
}

func startClientWithTMuxVersion(ctx context.Context, name, version string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	path := filepath.Join(h.Home, "old-tmux-bin")
	if err := os.Mkdir(path, 0o700); err != nil {
		return fmt.Errorf("create old-tmux PATH: %w", err)
	}
	script := "#!/bin/sh\nprintf 'tmux " + version + "\\n'\n"
	if err := testexec.WriteFile(filepath.Join(path, "tmux"), []byte(script), 0o700); err != nil {
		return fmt.Errorf("write old tmux fixture: %w", err)
	}
	return startClientWithPath(ctx, h, name, path)
}

func startClientWithPath(ctx context.Context, h *ScenarioHarness, name, path string) error {
	client, err := h.StartNamedClient(ctx, name, "PATH="+path)
	if err != nil {
		return err
	}
	return client.WaitForFrame(ctx, false, "deck - sessions")
}

func clientAttachesAndDetaches(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	client, err := h.Client(name)
	if err != nil {
		return err
	}
	// a is the full-attach key (task 061, PRD Part II §11.9: Enter now
	// enters interactive mode instead). Pane input is meaningful only once
	// tmux itself reports the attach client, not after a wall-clock guess.
	if err := sendAttachKeyAndWaitForTmuxClient(ctx, h, client); err != nil {
		return err
	}
	if err := client.Send("echo walking-skeleton-attached\r"); err != nil {
		return err
	}
	wait, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := client.WaitForFrame(wait, false, "walking-skeleton-attached"); err != nil {
		return err
	}
	time.Sleep(100 * time.Millisecond)
	if err := client.Send("\x02d"); err != nil {
		return err
	}
	return client.WaitForFrame(wait, false, "deck - sessions")
}

// attachedTmuxClientBudget bounds how long an attach step waits for tmux to
// report the attach client: the same 5s every other wait in the attach steps
// spends.
const attachedTmuxClientBudget = 5 * time.Second

// attachedTmuxClientCount is how many clients are attached to a session on the
// scenario's private tmux server (list-clients lists only attached clients).
func attachedTmuxClientCount(ctx context.Context, h *ScenarioHarness) (int, error) {
	out, err := tmuxOutput(ctx, h, "list-clients", "-F", "#{client_pid}")
	if err != nil {
		return 0, err
	}
	return len(strings.Fields(string(out))), nil
}

// waitForAttachedTmuxClientBeyond waits until the private tmux server lists
// more attached clients than before: the client deck's attach started is
// attached, so the terminal deck proxies keys to is the tmux client's own and
// no longer deck's own cooked-mode terminal. It waits on tmux's answer, never
// on elapsed time, and gives up only when ctx or the budget ends.
func waitForAttachedTmuxClientBeyond(ctx context.Context, h *ScenarioHarness, before int) error {
	ctx, cancel := context.WithTimeout(ctx, attachedTmuxClientBudget)
	defer cancel()
	var last int
	var lastErr error
	for {
		last, lastErr = attachedTmuxClientCount(ctx, h)
		if lastErr == nil && last > before {
			return nil
		}
		select {
		case <-ctx.Done():
			if lastErr != nil {
				return fmt.Errorf("no tmux client attached on the private server (clients before %d): %w", before, lastErr)
			}
			return fmt.Errorf("no tmux client attached on the private server (clients before %d, now %d): %w", before, last, ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// sendAttachKeyAndWaitForTmuxClient presses the full-attach key and returns
// once tmux lists the client it started. Until then deck's terminal is not
// yet the tmux client's: Bubble Tea has released it but deck has not yet put
// it in raw mode and started the client, and a chord sent in that window is
// echoed by the terminal and lost, so a detach never reaches tmux.
func sendAttachKeyAndWaitForTmuxClient(ctx context.Context, h *ScenarioHarness, client *ScreenDriver) error {
	before, err := attachedTmuxClientCount(ctx, h)
	if err != nil {
		return err
	}
	if err := client.Send("a"); err != nil {
		return err
	}
	return waitForAttachedTmuxClientBeyond(ctx, h, before)
}

func clientAttachesToSelectedAgentAndDetaches(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	client, err := h.Client(name)
	if err != nil {
		return err
	}
	// a is the full-attach key (task 061, PRD Part II §11.9: Enter now
	// enters interactive mode instead). tmux's detach binding is sent only
	// once tmux reports the attach client. The durable transition itself is
	// asserted separately.
	if err := sendAttachKeyAndWaitForTmuxClient(ctx, h, client); err != nil {
		return err
	}
	if err := client.Send("\x02d"); err != nil {
		return err
	}
	return client.WaitForFrame(ctx, false, "deck - sessions")
}

func clientKillsSelectedSession(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	client, err := h.Client(name)
	if err != nil {
		return err
	}
	if err := client.Send("x"); err != nil {
		return err
	}
	// "resumable" now renders on the footer for whichever row is selected
	// (task 012), not on the row itself; killing the selected session never
	// moves the selection, so the just-stopped row stays selected and the
	// footer carries its reason.
	return client.WaitForFrame(ctx, false, "resumable")
}

// clientIsKilledWithSIGKILL models an ungraceful peer loss. Once reaped, the
// driver is removed from harness ownership because its non-zero exit is the
// expected observable outcome, not a teardown leak.
func clientIsKilledWithSIGKILL(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	client, err := h.Client(name)
	if err != nil {
		return err
	}
	if client.cmd == nil || client.cmd.Process == nil {
		return fmt.Errorf("deck client %q has no process to kill", name)
	}
	if err := client.cmd.Process.Kill(); err != nil {
		return fmt.Errorf("SIGKILL deck client %q: %w", name, err)
	}
	select {
	case <-client.done:
	case <-ctx.Done():
		return fmt.Errorf("wait for SIGKILLed deck client %q: %w", name, ctx.Err())
	}
	if client.terminal != nil {
		_ = client.terminal.Close()
	}
	// Removing client from h.clients below means ScenarioHarness.Close will
	// never call Stop (and so never Close) on it -- release its
	// screen/budget emulators here instead, or its
	// drainScreenInput/drainBudgetInput goroutines leak for the rest of the
	// test binary's life (task 032) exactly like an un-Stopped driver's do.
	client.Close()
	for index, owned := range h.clients {
		if owned == client {
			h.clients = append(h.clients[:index], h.clients[index+1:]...)
			break
		}
	}
	delete(h.namedClients, name)
	return nil
}

func createdSentinelIsUnchanged(ctx context.Context) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	if h.workingDir == "" {
		return errors.New("no scenario working directory was created")
	}
	contents, err := os.ReadFile(filepath.Join(h.workingDir, "sentinel"))
	if err != nil {
		return fmt.Errorf("read working-directory sentinel: %w", err)
	}
	if string(contents) != string(h.sentinel) {
		return fmt.Errorf("working-directory sentinel changed: got %q, want %q", contents, h.sentinel)
	}
	return nil
}

func clientExitsCleanly(ctx context.Context, name string) (err error) {
	defer withholdPromptsFrom(ctx, &err)
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	client, err := h.Client(name)
	if err != nil {
		return err
	}
	if err := client.Send("q"); err != nil {
		return err
	}
	if err := client.Stop(defaultWaitDeadline); err != nil {
		return fmt.Errorf("deck client %q did not exit cleanly: %w", name, err)
	}
	return nil
}

// This is a focused regression test for the assertion surface itself. It
// creates a real session through the released TUI, then observes every fact
// through tmux, SQLite, JSONL, and permissions without product imports.
func TestBlackBoxAssertionsObserveRealSession(t *testing.T) {
	h, err := newScenarioHarness(buildDeckBinary(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(h.Binary) }()
	defer func() {
		if err := h.Close(); err != nil {
			t.Error(err)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	client, err := h.StartNamedClient(ctx, "A")
	if err != nil {
		t.Fatal(err)
	}
	if err := client.WaitForFrame(ctx, false, "No sessions"); err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	if err := client.Send("n"); err != nil {
		t.Fatal(err)
	}
	// Title-independent (F19) equivalent-row wait: the Agent row renders
	// unconditionally (internal/tui.createFieldRows) whether the modal's
	// title is "Create shell session" or plain "Create session", so this
	// stays correct even though this particular scenario's own fresh
	// DECK_HOME guarantees shell is the pre-selected agent anyway.
	if err := client.WaitForFrame(ctx, false, "Agent: "); err != nil {
		t.Fatal(err)
	}
	if err := client.Send("black-box"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond) // separate real terminal key batches
	if err := client.Send("\x1b[B"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if err := client.Send(cwd); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if err := client.Send("\r"); err != nil {
		t.Fatal(err)
	}
	stepCtx := context.WithValue(ctx, scenarioHarnessKey{}, h)
	if err := waitForPrivateSession(stepCtx, "deck_black-box"); err != nil {
		t.Fatalf("%v\nframe:\n%s", err, client.Frame(false))
	}
	if err := privateSessionExists(stepCtx, "deck_black-box"); err != nil {
		t.Fatal(err)
	}
	if err := privateSessionPaneCWD(stepCtx, "deck_black-box", cwd); err != nil {
		t.Fatal(err)
	}
	if err := privateOptionIs(stepCtx, "exit-empty", "off"); err != nil {
		t.Fatal(err)
	}
	// The pinned version is internal/store.SchemaVersion (22 as of schemaV22);
	// this pin must track that constant exactly, as it has every time the
	// constant moved before it.
	if err := databaseSchemaVersion(stepCtx, 22); err != nil {
		t.Fatal(err)
	}
	if err := databaseJournalMode(stepCtx, "wal"); err != nil {
		t.Fatal(err)
	}
	// Once the pane exists, a released client must reconcile this live shell
	// to running rather than pinning it to the transient launch state.
	if err := clientScreenContainsWithinReconcileInterval(stepCtx, "A", "running"); err != nil {
		t.Fatal(err)
	}
	if err := databaseSessionStatus(stepCtx, "black-box", "running"); err != nil {
		t.Fatal(err)
	}
	if err := auditLogIsJSONL(stepCtx); err != nil {
		t.Fatal(err)
	}
	if err := auditContainsSessionEvent(stepCtx, "launch"); err != nil {
		t.Fatal(err)
	}
	if err := scenarioHomeMode(stepCtx, "700"); err != nil {
		t.Fatal(err)
	}
	if err := stateDatabaseMode(stepCtx, "600"); err != nil {
		t.Fatal(err)
	}
	if err := client.Send("q"); err != nil {
		t.Fatal(err)
	}
	if err := client.Stop(3 * time.Second); err != nil {
		t.Fatal(err)
	}
}
