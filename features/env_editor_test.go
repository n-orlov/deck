package features

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"
)

// registerEnvEditorSteps exposes task 020's `e` env editor and task 021's
// own write path (SPEC §6.1/§6.3): opening it for a named session, editing
// the highlighted row, and asserting a session's durable env map, its
// env_dirty flag, tmux's own mirrored environment table, and -- critically
// -- the live pane's own already-running process environment, all directly
// against their real sources rather than deck's own view of them.
func registerEnvEditorSteps(sc *godog.ScenarioContext) {
	sc.Step(`^deck client "([^"]+)" opens the env editor for session "([^"]+)"$`, clientOpensEnvEditorForSession)
	sc.Step(`^deck client "([^"]+)" edits the highlighted env key to "([^"]*)"$`, clientEditsHighlightedEnvKeyToValue)
	sc.Step(`^the state database session "([^"]+)" has no env key "([^"]+)"$`, sessionHasNoEnvKey)
	sc.Step(`^the state database session "([^"]+)" has env key "([^"]+)" with value "([^"]*)"$`, sessionHasEnvKeyWithValue)
	sc.Step(`^the state database session "([^"]+)" is marked env_dirty$`, sessionIsMarkedEnvDirty)
	sc.Step(`^the state database session "([^"]+)" is not marked env_dirty$`, sessionIsNotMarkedEnvDirty)
	sc.Step(`^the live tmux environment for session "([^"]+)" has key "([^"]+)" with value "([^"]*)"$`, liveTmuxEnvironmentHasKeyWithValue)
	sc.Step(`^the live pane process environment for session "([^"]+)" key "([^"]+)" is captured as "([^"]+)"$`, livePaneProcessEnvironmentKeyIsCapturedAs)
	sc.Step(`^the live pane process environment for session "([^"]+)" key "([^"]+)" still matches the captured "([^"]+)"$`, livePaneProcessEnvironmentKeyStillMatchesCaptured)
	sc.Step(`^the live pane process environment for session "([^"]+)" key "([^"]+)" is "([^"]*)"$`, livePaneProcessEnvironmentKeyEquals)
	sc.Step(`^the live pane process environment for session "([^"]+)" has no key "([^"]+)"$`, livePaneProcessEnvironmentHasNoKey)
	sc.Step(`^the live pane pid for session "([^"]+)" is captured as "([^"]+)"$`, livePanePidIsCapturedAs)
	sc.Step(`^the live pane pid for session "([^"]+)" still matches the captured "([^"]+)"$`, livePanePidStillMatchesCaptured)
	sc.Step(`^the live pane pid for session "([^"]+)" no longer matches the captured "([^"]+)"$`, livePanePidDiffersFromCaptured)
	sc.Step(`^the live shell for session "([^"]+)" echoes env key "([^"]+)" as "([^"]+)"$`, liveShellEchoesEnvKeyAs)
}

// clientOpensEnvEditorForSession selects the named row and sends `e` (SPEC
// §6.1/§6.3), the only way envView opens.
func clientOpensEnvEditorForSession(ctx context.Context, clientName, sessionName string) error {
	if err := clientSelectsSessionByName(ctx, clientName, sessionName); err != nil {
		return err
	}
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	client, err := h.Client(clientName)
	if err != nil {
		return err
	}
	if err := client.Send("e"); err != nil {
		return err
	}
	return client.WaitForFrame(ctx, false, "Environment for "+sessionName)
}

// clientEditsHighlightedEnvKeyToValue sends enter to open the row the
// cursor is already on for editing (task 021: envView's own `>` marker,
// left where a prior step -- opening the editor always starts at row 0 --
// or navigation put it), then the new value's runes, then enter to commit
// it. It relies on the first typed rune replacing the prefilled buffer
// wholesale (updateEnvDialog), so the caller never needs to know the old
// value's length to clear it first.
func clientEditsHighlightedEnvKeyToValue(ctx context.Context, clientName, newValue string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	client, err := h.Client(clientName)
	if err != nil {
		return err
	}
	if err := client.Send("\r"); err != nil {
		return err
	}
	if err := client.WaitForFrame(ctx, false, "Enter saves this key"); err != nil {
		return fmt.Errorf("open the highlighted env key for editing: %w", err)
	}
	if newValue != "" {
		if err := client.Send(newValue); err != nil {
			return err
		}
		if err := client.WaitForFrame(ctx, false, newValue); err != nil {
			return fmt.Errorf("type new env value %q: %w", newValue, err)
		}
	}
	return client.Send("\r")
}

// sessionHasNoEnvKey reads the sessions.env JSON column directly (never
// Go internals) and asserts the named key is absent, proving an env
// editor that never writes anything (task 020 is read-only; task 021
// adds the write path) left the session's own env map untouched.
func sessionHasNoEnvKey(ctx context.Context, name, key string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := openObservedDatabase(h)
	if err != nil {
		return err
	}
	defer db.Close()
	var envJSON string
	if err := db.QueryRowContext(ctx, `SELECT env FROM sessions WHERE name = ?`, name).Scan(&envJSON); err != nil {
		return fmt.Errorf("observe session %q env: %w", name, err)
	}
	var env map[string]string
	if err := json.Unmarshal([]byte(envJSON), &env); err != nil {
		return fmt.Errorf("parse session %q env JSON %q: %w", name, envJSON, err)
	}
	if _, present := env[key]; present {
		return fmt.Errorf("session %q env unexpectedly has key %q (value %q) after an env-editor-only interaction", name, key, env[key])
	}
	return nil
}

// sessionEnvValue is sessionHasNoEnvKey's own env-column read, factored out
// so the with-value and env_dirty steps below share it rather than each
// reimplementing the same JSON column read.
func sessionEnvValue(ctx context.Context, name, key string) (string, bool, error) {
	h, err := assertionHarness(ctx)
	if err != nil {
		return "", false, err
	}
	db, err := openObservedDatabase(h)
	if err != nil {
		return "", false, err
	}
	defer db.Close()
	var envJSON string
	if err := db.QueryRowContext(ctx, `SELECT env FROM sessions WHERE name = ?`, name).Scan(&envJSON); err != nil {
		return "", false, fmt.Errorf("observe session %q env: %w", name, err)
	}
	var env map[string]string
	if err := json.Unmarshal([]byte(envJSON), &env); err != nil {
		return "", false, fmt.Errorf("parse session %q env JSON %q: %w", name, envJSON, err)
	}
	value, present := env[key]
	return value, present, nil
}

// sessionHasEnvKeyWithValue proves an env-editor commit (task 021) landed
// in the sessions.env JSON column itself, not merely on screen.
func sessionHasEnvKeyWithValue(ctx context.Context, name, key, want string) error {
	value, present, err := sessionEnvValue(ctx, name, key)
	if err != nil {
		return err
	}
	if !present {
		return fmt.Errorf("session %q env has no key %q, want value %q", name, key, want)
	}
	if value != want {
		return fmt.Errorf("session %q env key %q = %q, want %q", name, key, value, want)
	}
	return nil
}

// sessionIsMarkedEnvDirty proves a committed edit (task 021) set the
// sessions.env_dirty column, the same flag the sidebar's `env↻` badge and
// task 022's restart-to-apply flow both read.
func sessionIsMarkedEnvDirty(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := openObservedDatabase(h)
	if err != nil {
		return err
	}
	defer db.Close()
	var dirty int
	if err := db.QueryRowContext(ctx, `SELECT env_dirty FROM sessions WHERE name = ?`, name).Scan(&dirty); err != nil {
		return fmt.Errorf("observe session %q env_dirty: %w", name, err)
	}
	if dirty == 0 {
		return fmt.Errorf("session %q env_dirty = 0, want 1 (nonzero) after a committed env edit", name)
	}
	return nil
}

// sessionIsNotMarkedEnvDirty is sessionIsMarkedEnvDirty's inverse: task
// 022's `R` restart is the only path that clears env_dirty back to false
// once a relaunch has actually carried the edit to the new pane.
func sessionIsNotMarkedEnvDirty(ctx context.Context, name string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	db, err := openObservedDatabase(h)
	if err != nil {
		return err
	}
	defer db.Close()
	var dirty int
	if err := db.QueryRowContext(ctx, `SELECT env_dirty FROM sessions WHERE name = ?`, name).Scan(&dirty); err != nil {
		return fmt.Errorf("observe session %q env_dirty: %w", name, err)
	}
	if dirty != 0 {
		return fmt.Errorf("session %q env_dirty = %d, want 0 after a restart applies the edit", name, dirty)
	}
	return nil
}

// liveTmuxEnvironmentHasKeyWithValue asks tmux itself, via `show-environment
// -t`, never deck's own store, proving a committed edit (task 021) really
// reached tmux's own per-session environment table -- the same table new
// panes in this session inherit from, not the already-running one.
func liveTmuxEnvironmentHasKeyWithValue(ctx context.Context, name, key, want string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	slug, err := sessionSlugByName(h, name)
	if err != nil {
		return err
	}
	target := "deck_" + slug
	// deck stores the edit first and mirrors it into tmux after, so a store
	// that already holds the edit does not mean tmux does yet.
	return pollUntil(5*time.Second, func() error {
		output, err := tmuxOutput(ctx, h, "show-environment", "-t", target, key)
		if err != nil {
			return fmt.Errorf("read tmux environment for session %q key %q: %w", name, key, err)
		}
		line := strings.TrimSpace(string(output))
		if line != key+"="+want {
			return fmt.Errorf("tmux environment for session %q = %q, want %q", name, line, key+"="+want)
		}
		return nil
	})
}

// livePaneProcessEnvironmentKey reads the running pane process's own
// /proc/<pid>/environ directly -- the one thing tmux set-environment and
// deck's own SetSessionEnv both deliberately never touch -- rather than
// deck's own store or tmux's mirrored table, either of which a bug in
// task 021's write path could make agree with each other while still
// disagreeing with the actual running process.
func livePaneProcessEnvironmentKey(ctx context.Context, name, key string) (string, error) {
	return pollLivePaneProcessEnvironmentKey(ctx, name, key, func(string) bool { return true })
}

// pollLivePaneProcessEnvironmentKey reads the key until it is present and
// accept approves its value, or ten seconds pass. tmux reports #{pane_pid}
// the moment it forks the pane, before the child has exec'd the shell, and a
// /proc/<pid>/environ read in that window shows the server's environment
// instead of the launch's: on a loaded host the key is "absent" or carries a
// stale value for a while even though the launch is correct. Only a positive
// lookup waits; an absence assertion stays a single read.
func pollLivePaneProcessEnvironmentKey(ctx context.Context, name, key string, accept func(string) bool) (string, error) {
	deadline := time.Now().Add(10 * time.Second)
	for {
		value, found, err := livePaneProcessEnvironmentLookup(ctx, name, key)
		if err == nil && found && accept(value) {
			return value, nil
		}
		if time.Now().After(deadline) {
			if err != nil {
				return "", err
			}
			if !found {
				return "", fmt.Errorf("live pane process environment for session %q has no key %q at all", name, key)
			}
			return value, nil
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// livePaneProcessEnvironmentLookup is livePaneProcessEnvironmentKey's
// found/not-found form, so an absence assertion (task 007's self-selecting
// global hook: the non-matching session must carry no such variable at all,
// not an empty one) can tell "the hook never exported this key" apart from
// "the pane could not be read", which stays an error either way.
func livePaneProcessEnvironmentLookup(ctx context.Context, name, key string) (string, bool, error) {
	h, err := assertionHarness(ctx)
	if err != nil {
		return "", false, err
	}
	slug, err := sessionSlugByName(h, name)
	if err != nil {
		return "", false, err
	}
	target := "deck_" + slug
	output, err := tmuxOutput(ctx, h, "list-panes", "-t", target, "-F", "#{pane_pid}")
	if err != nil {
		return "", false, fmt.Errorf("locate live pane process for session %q: %w", name, err)
	}
	pidText := strings.TrimSpace(string(output))
	pid, err := strconv.Atoi(pidText)
	if err != nil {
		return "", false, fmt.Errorf("parse pane_pid %q for session %q: %w", pidText, name, err)
	}
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid))
	if err != nil {
		return "", false, fmt.Errorf("read /proc/%d/environ for session %q's live pane: %w", pid, name, err)
	}
	for _, entry := range strings.Split(string(raw), "\x00") {
		if entry == "" {
			continue
		}
		k, v, ok := strings.Cut(entry, "=")
		if ok && k == key {
			return v, true, nil
		}
	}
	return "", false, nil
}

// livePaneProcessEnvironmentHasNoKey proves a variable is absent from the
// running pane process's own environment block entirely -- the only honest
// way to say a self-selecting hook did not fire for this session, since a
// key exported with an empty value is present, not absent.
func livePaneProcessEnvironmentHasNoKey(ctx context.Context, name, key string) error {
	value, found, err := livePaneProcessEnvironmentLookup(ctx, name, key)
	if err != nil {
		return err
	}
	if found {
		return fmt.Errorf("live pane process environment for session %q carries key %q = %q, want it absent entirely", name, key, value)
	}
	return nil
}

// livePaneProcessEnvironmentKeyIsCapturedAs snapshots one key's real,
// host-dependent value (e.g. PATH) under a label, mirroring
// scenarioConfigTOMLIsCapturedAs's own capture-then-compare shape, so a
// later step can assert it is unchanged without hardcoding an expected
// string this scenario has no business predicting.
func livePaneProcessEnvironmentKeyIsCapturedAs(ctx context.Context, name, key, label string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	value, err := livePaneProcessEnvironmentKey(ctx, name, key)
	if err != nil {
		return err
	}
	if h.livePaneEnvSnapshots == nil {
		h.livePaneEnvSnapshots = make(map[string]string)
	}
	h.livePaneEnvSnapshots[label] = value
	return nil
}

// livePaneProcessEnvironmentKeyStillMatchesCaptured proves an env-editor
// commit (task 021) never applied silently to a pane that is already
// running -- only a later restart (task 022) can -- by re-reading the
// same process's /proc/<pid>/environ value and comparing it to the one
// captured before the edit, byte for byte.
func livePaneProcessEnvironmentKeyStillMatchesCaptured(ctx context.Context, name, key, label string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	want, ok := h.livePaneEnvSnapshots[label]
	if !ok {
		return fmt.Errorf("no live pane process environment value was captured as %q", label)
	}
	got, err := livePaneProcessEnvironmentKey(ctx, name, key)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("live pane process environment for session %q key %q changed since capture %q: before %q, after %q", name, key, label, want, got)
	}
	return nil
}

// livePaneProcessEnvironmentKeyEquals is
// livePaneProcessEnvironmentKeyStillMatchesCaptured's direct-comparison
// counterpart, for task 022's own restart proof: after `R` relaunches the
// pane, the NEW process's own /proc/<pid>/environ must carry the edited
// value literally, not merely differ from whatever was captured before.
func livePaneProcessEnvironmentKeyEquals(ctx context.Context, name, key, want string) error {
	got, err := pollLivePaneProcessEnvironmentKey(ctx, name, key, func(v string) bool { return v == want })
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("live pane process environment for session %q key %q = %q, want %q", name, key, got, want)
	}
	return nil
}

// livePanePid reads a deck-owned session's current #{pane_pid} directly
// from tmux -- task 023's own proof that inject-instead never kills or
// relaunches the pane: a restart execs a brand-new process into the pane
// and therefore always produces a different pid, while an inject reuses
// the exact same one.
func livePanePid(ctx context.Context, name string) (string, error) {
	h, err := assertionHarness(ctx)
	if err != nil {
		return "", err
	}
	slug, err := sessionSlugByName(h, name)
	if err != nil {
		return "", err
	}
	target := "deck_" + slug
	output, err := tmuxOutput(ctx, h, "list-panes", "-t", target, "-F", "#{pane_pid}")
	if err != nil {
		return "", fmt.Errorf("locate live pane pid for session %q: %w", name, err)
	}
	pid := strings.TrimSpace(string(output))
	if pid == "" {
		return "", fmt.Errorf("live pane pid for session %q is empty", name)
	}
	return pid, nil
}

// livePanePidIsCapturedAs snapshots a session's current live pane pid
// under a label, mirroring livePaneProcessEnvironmentKeyIsCapturedAs's own
// capture-then-compare shape.
func livePanePidIsCapturedAs(ctx context.Context, name, label string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	pid, err := livePanePid(ctx, name)
	if err != nil {
		return err
	}
	if h.livePanePidSnapshots == nil {
		h.livePanePidSnapshots = make(map[string]string)
	}
	h.livePanePidSnapshots[label] = pid
	return nil
}

// livePanePidStillMatchesCaptured proves task 023's inject-instead path
// never killed or relaunched the pane it exported into: the pid captured
// before the inject must still be the pid tmux reports afterwards.
func livePanePidStillMatchesCaptured(ctx context.Context, name, label string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	want, ok := h.livePanePidSnapshots[label]
	if !ok {
		return fmt.Errorf("no live pane pid was captured as %q", label)
	}
	got, err := livePanePid(ctx, name)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("live pane pid for session %q changed since capture %q: before %q, after %q (the pane was killed and/or relaunched)", name, label, want, got)
	}
	return nil
}

// liveShellEchoesEnvKeyAs drives a real command into the session's own
// live shell pane (via tmux send-keys, entirely independent of deck's own
// TUI screen, which never renders another session's pane contents) and
// reads the result back via capture-pane -p, proving task 023's inject
// actually reached the running shell process's own environment -- never
// merely deck's store or tmux's own mirrored table, either of which could
// agree with each other while the live process still disagreed. It never
// reads /proc/<pid>/environ (that is a start-of-process snapshot that an
// `export` after the fact never changes) -- only the shell's own answer to
// evaluating the variable right now proves the inject took effect.
func liveShellEchoesEnvKeyAs(ctx context.Context, name, key, want string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	slug, err := sessionSlugByName(h, name)
	if err != nil {
		return err
	}
	target := "deck_" + slug
	const marker = "DECK_INJECT_CHECK"
	if _, err := tmuxOutput(ctx, h, "send-keys", "-t", target, "-l", "--", "echo "+marker+":$"+key); err != nil {
		return fmt.Errorf("send echo command to session %q's live pane: %w", name, err)
	}
	if _, err := tmuxOutput(ctx, h, "send-keys", "-t", target, "Enter"); err != nil {
		return fmt.Errorf("send Enter to session %q's live pane: %w", name, err)
	}
	deadline := time.Now().Add(3 * time.Second)
	var output []byte
	for {
		output, err = tmuxOutput(ctx, h, "capture-pane", "-p", "-t", target)
		if err == nil && strings.Contains(string(output), marker+":") {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("session %q's live pane never echoed %q; last capture:\n%s", name, marker, string(output))
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !strings.Contains(string(output), marker+":"+want) {
		return fmt.Errorf("session %q's live shell echoed env key %q as something other than %q; pane:\n%s", name, key, want, string(output))
	}
	return nil
}

// livePanePidDiffersFromCaptured is livePanePidStillMatchesCaptured's
// inverse, for the "restart really did happen" half of task 023's own
// contrast: unlike inject-instead, a genuine restart execs a brand-new
// process into the pane, so its pid must differ from whatever was
// captured beforehand.
func livePanePidDiffersFromCaptured(ctx context.Context, name, label string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	before, ok := h.livePanePidSnapshots[label]
	if !ok {
		return fmt.Errorf("no live pane pid was captured as %q", label)
	}
	after, err := livePanePid(ctx, name)
	if err != nil {
		return err
	}
	if after == before {
		return fmt.Errorf("live pane pid for session %q is still %q after a restart, want a new pid (the pane was never actually killed and relaunched)", name, after)
	}
	return nil
}
