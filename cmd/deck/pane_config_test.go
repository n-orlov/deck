package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/testexec"
)

// R524: a deck run by a process that has the environment of a live deck pane
// uses the user's own config, on the layout of a real install: no DECK_HOME
// and no XDG variable outside deck. The real binary runs every command, and the
// pane environment is the one a launched agent reports about itself.

const (
	paneUserKey   = "R524_USER_KEY"
	paneUserValue = "from the user's config"
)

// paneInstall is one user's install: a HOME of its own, a private tmux server
// and a fake claude that writes down the environment of each session.
type paneInstall struct {
	binary, profile string
	// userEnv is the environment of the user's shell, outside any pane.
	userEnv []string
	// The three deck directories of the whole install, and this profile's log.
	dataRoot, logDir string
	// Markers the config's commands and the fake agent write.
	out, cwd string
}

// newPaneInstall lays out the install and writes the profile's config.toml.
func newPaneInstall(t *testing.T, binary, profile string, adopt bool) paneInstall {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("no tmux to launch a pane")
	}
	home, out, bin := t.TempDir(), t.TempDir(), t.TempDir()
	// A short directory: a tmux socket path has little room.
	tmuxDir, err := os.MkdirTemp("/tmp", "dk-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmuxDir) })
	socket := fmt.Sprintf("priv-pc-%d-%d", os.Getpid(), time.Now().UnixNano())

	sub := ""
	if profile != "default" {
		sub = filepath.Join("profiles", profile)
	}
	p := paneInstall{
		binary: binary, profile: profile, out: out, cwd: t.TempDir(),
		dataRoot: filepath.Join(home, ".local", "share", "deck"),
		logDir:   filepath.Join(home, ".local", "state", "deck", sub, "log"),
	}
	configDir := filepath.Join(home, ".config", "deck", sub)
	for _, dir := range []string{filepath.Join(p.dataRoot, sub), configDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	hook := filepath.Join(out, "hook.sh")
	writeScript := func(path, body string) {
		if err := testexec.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeScript(hook, fmt.Sprintf("echo \"$DECK_SESSION_ID\" >>'%s'\n", filepath.Join(out, "hooked")))
	writeScript(filepath.Join(bin, "claude"), fmt.Sprintf(`/usr/bin/env -0 >'%[1]s'/"$DECK_SESSION_ID".tmp &&
	mv '%[1]s'/"$DECK_SESSION_ID".tmp '%[1]s'/"$DECK_SESSION_ID".env
exec sleep 600
`, out))

	config := fmt.Sprintf("pre_launch = %q\nevent_hook = %q\nevent_hook_default = true\nevent_hook_events = [\"idle\"]\n",
		// config.toml strings take no escapes, so the line holds no quote of its own.
		fmt.Sprintf("echo $DECK_SESSION_ID >>'%s'", filepath.Join(out, "prelaunched")), hook)
	config += fmt.Sprintf("adopt_harness_names = %v\n", adopt)
	config += fmt.Sprintf("\n[env]\n%s = %q\n", paneUserKey, paneUserValue)
	if err := os.WriteFile(filepath.Join(configDir, "config.toml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(name, "DECK_") || strings.HasPrefix(name, "XDG_") || strings.HasPrefix(name, "TMUX") ||
			name == "HOME" || name == "PATH" || name == paneUserKey {
			continue
		}
		p.userEnv = append(p.userEnv, entry)
	}
	// DECK_TMUX_SOCKET keeps the test off the operator's deck servers.
	p.userEnv = append(p.userEnv, "HOME="+home, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"TMUX_TMPDIR="+tmuxDir, "DECK_TMUX_SOCKET="+socket, "DECK_UPDATE_CHECK=0")
	t.Cleanup(func() {
		kill := exec.Command("tmux", "-L", socket, "kill-server")
		kill.Env = p.userEnv
		_ = kill.Run()
	})
	return p
}

// deck runs the binary in env and requires success.
func (p paneInstall) deck(t *testing.T, env []string, stdin string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.binary, args...)
	cmd.Env, cmd.Dir, cmd.Stdin = env, p.cwd, strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("deck %s: %v\nstdout: %s\nstderr: %s", strings.Join(args, " "), err, stdout.String(), stderr.String())
	}
	return stdout.String()
}

// ctlArgs puts the profile before -ctl for a command of the user's shell.
func (p paneInstall) ctlArgs(args ...string) []string {
	if p.profile == "default" {
		return append([]string{"-ctl"}, args...)
	}
	return append([]string{p.profile, "-ctl"}, args...)
}

// create runs `-ctl new --agent claude` in env and returns the session's id.
// A command in a pane names no profile: the pane's environment does.
func (p paneInstall) create(t *testing.T, env []string, args []string, extra ...string) string {
	t.Helper()
	output := p.deck(t, env, "", append(append(args, "--agent", "claude", "--cwd", p.cwd, "--json"), extra...)...)
	var view struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(output), &view); err != nil || view.ID == "" {
		t.Fatalf("-ctl new printed %q (%v)", output, err)
	}
	return view.ID
}

// processEnv is the environment the process of session id has.
func (p paneInstall) processEnv(t *testing.T, id string) []string {
	t.Helper()
	path := filepath.Join(p.out, id+".env")
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		raw, err := os.ReadFile(path)
		if err == nil {
			return strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
		}
		if time.Now().After(deadline) {
			t.Fatalf("session %s never wrote its environment: %v", id, err)
		}
	}
}

// paneEnv starts a session from the user's shell and returns the environment
// of its live pane, which is what a command run by that agent has.
func (p paneInstall) paneEnv(t *testing.T) []string {
	t.Helper()
	env := p.processEnv(t, p.create(t, p.userEnv, p.ctlArgs("new"), "--name", "caller"))
	for name, want := range map[string]string{"DECK_HOME": p.dataRoot, "DECK_PROFILE": p.profile} {
		if got, ok := variableIn(env, name); got != want {
			t.Fatalf("the calling pane has %s=%q (set %v), want %q", name, got, ok, want)
		}
	}
	return env
}

// variableIn looks name up in env. A failure names the one variable it is about
// and never prints env: the rest is inherited and may hold a secret.
func variableIn(env []string, name string) (string, bool) {
	for _, entry := range env {
		if value, ok := strings.CutPrefix(entry, name+"="); ok {
			return value, true
		}
	}
	return "", false
}

func (p paneInstall) forget(t *testing.T, id string) {
	t.Helper()
	for _, name := range []string{id + ".env", "prelaunched"} {
		if err := os.Remove(filepath.Join(p.out, name)); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
}

// requireUsersLaunch asserts that session id runs with the config's [env] key
// and that the config's pre_launch ran for it.
func (p paneInstall) requireUsersLaunch(t *testing.T, id string) {
	t.Helper()
	if got, ok := variableIn(p.processEnv(t, id), paneUserKey); got != paneUserValue {
		t.Errorf("the session's process has %s=%q (set %v), want the config's [env] value %q", paneUserKey, got, ok, paneUserValue)
	}
	// pre_launch runs before the agent, so it is done once the agent wrote.
	if raw, err := os.ReadFile(filepath.Join(p.out, "prelaunched")); strings.TrimSpace(string(raw)) != id {
		t.Errorf("pre_launch ran for %q (%v), want session %s", raw, err, id)
	}
}

var paneProfiles = []string{"default", "work"}

func TestPaneNewUsesUserConfig(t *testing.T) {
	binary := buildDeckProfileCreationTestBinary(t)
	for _, profile := range paneProfiles {
		t.Run(profile, func(t *testing.T) {
			p := newPaneInstall(t, binary, profile, false)
			pane := p.paneEnv(t)
			if err := os.Remove(filepath.Join(p.out, "prelaunched")); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}

			id := p.create(t, pane, []string{"-ctl", "new"}, "--name", "target")

			p.requireUsersLaunch(t, id)
		})
	}
}

func TestPaneResumeUsesUserConfig(t *testing.T) {
	binary := buildDeckProfileCreationTestBinary(t)
	for _, profile := range paneProfiles {
		t.Run(profile, func(t *testing.T) {
			p := newPaneInstall(t, binary, profile, false)
			pane := p.paneEnv(t)
			// The session is made and stopped outside the pane, so that the
			// resume alone is the pane's.
			id := p.create(t, p.userEnv, p.ctlArgs("new"), "--name", "target")
			p.processEnv(t, id)
			p.deck(t, p.userEnv, "", p.ctlArgs("stop", "target")...)
			p.forget(t, id)

			p.deck(t, pane, "", "-ctl", "resume", "target")

			p.requireUsersLaunch(t, id)
		})
	}
}

func TestPaneStopHookUsesUserConfig(t *testing.T) {
	binary := buildDeckProfileCreationTestBinary(t)
	const title = "the harness title"
	for _, adopt := range []bool{false, true} {
		t.Run(fmt.Sprintf("adopt_harness_names = %v", adopt), func(t *testing.T) {
			p := newPaneInstall(t, binary, "default", adopt)
			// A name of deck's own making, which an adoption may replace.
			id := p.create(t, p.userEnv, p.ctlArgs("new"))
			pane := p.processEnv(t, id)
			show := func() (view ctlSessionView) {
				output := p.deck(t, p.userEnv, "", p.ctlArgs("show", "#"+id, "--json")...)
				if err := json.Unmarshal([]byte(output), &view); err != nil {
					t.Fatalf("-ctl show printed %q: %v", output, err)
				}
				return view
			}
			before := show()
			if before.NameSource != "derived" || before.ConversationID == nil || before.Status == "idle" {
				t.Fatalf("session before the hook = %+v, want a live derived name that is not idle", before)
			}

			p.deck(t, pane, fmt.Sprintf(`{"hook_event_name":"Stop","session_id":%q,"session_title":%q}`,
				*before.ConversationID, title), "_hook")

			after := show()
			if after.Status != "idle" {
				t.Errorf("status = %q, want idle", after.Status)
			}
			if raw, err := os.ReadFile(filepath.Join(p.out, "hooked")); strings.TrimSpace(string(raw)) != id {
				t.Errorf("event_hook ran for %q (%v), want session %s", raw, err, id)
			}
			want := before.Name
			if adopt {
				want = title
			}
			if after.Name != want {
				t.Errorf("name = %q, want %q", after.Name, want)
			}
		})
	}
}

func TestPaneRunsWriteNothingBesideTheData(t *testing.T) {
	binary := buildDeckProfileCreationTestBinary(t)
	for _, profile := range paneProfiles {
		t.Run(profile, func(t *testing.T) {
			p := newPaneInstall(t, binary, profile, false)
			pane := p.paneEnv(t)

			id := p.create(t, pane, []string{"-ctl", "new"}, "--name", "target")
			p.processEnv(t, id)
			p.deck(t, pane, "", "-ctl", "stop", "target")
			p.forget(t, id)
			p.deck(t, pane, "", "-ctl", "resume", "target")
			target := p.processEnv(t, id)
			conversation, _ := variableIn(target, "DECK_SESSION_CONVERSATION_ID")
			p.deck(t, target, fmt.Sprintf(`{"hook_event_name":"Stop","session_id":%q}`, conversation), "_hook")

			raw, err := os.ReadFile(filepath.Join(p.logDir, "deck.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			written := map[string]bool{}
			for _, line := range strings.Split(string(raw), "\n") {
				var record struct {
					Event     string `json:"event"`
					SessionID string `json:"session_id"`
				}
				if json.Unmarshal([]byte(line), &record) == nil && record.SessionID == id {
					written[record.Event] = true
				}
			}
			for _, event := range []string{"ctl.new", "ctl.resume", "hook.store_write"} {
				if !written[event] {
					t.Errorf("the state directory's log has no %s line of session %s, only %v", event, id, written)
				}
			}
			err = filepath.WalkDir(p.dataRoot, func(path string, entry fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				switch entry.Name() {
				case "deck.jsonl", "config.toml", "update-install.lock":
					t.Errorf("the data root holds %s", path)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}
