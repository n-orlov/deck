package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

// helpWorld is a private machine with no tmux on PATH: every root deck can
// write lies under root.
type helpWorld struct {
	root, deckHome string
	env            []string
}

func newHelpWorld(t *testing.T) helpWorld {
	t.Helper()
	root := t.TempDir()
	w := helpWorld{root: root, deckHome: filepath.Join(root, "deckhome")}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "DECK_") && !strings.HasPrefix(kv, "TMUX") {
			w.env = append(w.env, kv)
		}
	}
	w.env = append(w.env,
		"PATH="+t.TempDir(),
		"HOME="+filepath.Join(root, "home"),
		"DECK_HOME="+w.deckHome,
		"XDG_CONFIG_HOME="+filepath.Join(root, "xdg-config"),
		"XDG_DATA_HOME="+filepath.Join(root, "xdg-data"),
		"XDG_STATE_HOME="+filepath.Join(root, "xdg-state"),
		"DECK_UPDATE_CHECK=0",
	)
	return w
}

func (w helpWorld) run(t *testing.T, binary string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var outBuf, errBuf bytes.Buffer
	cmd := exec.Command(binary, args...)
	cmd.Env, cmd.Stdout, cmd.Stderr = w.env, &outBuf, &errBuf
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("run deck %v: %v", args, err)
		}
		code = exitErr.ExitCode()
	}
	return code, outBuf.String(), errBuf.String()
}

// TestHelpPrintsUsageBeforeConfig (R527): the three spellings print the usage
// with no config and with a config.toml that cannot be parsed, without tmux,
// and create nothing.
func TestHelpPrintsUsageBeforeConfig(t *testing.T) {
	binary := buildDeckProfileCreationTestBinary(t)
	const malformed = "[ui]\nmouse = \"not-a-bool\"\n"
	writeMalformed := func(t *testing.T, w helpWorld) {
		t.Helper()
		if err := os.MkdirAll(w.deckHome, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(w.deckHome, "config.toml"), []byte(malformed), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, spelling := range []string{"help", "--help", "-h"} {
		for _, file := range []string{"no config.toml", "malformed config.toml"} {
			t.Run(spelling+"/"+file, func(t *testing.T) {
				w := newHelpWorld(t)
				if file == "malformed config.toml" {
					writeMalformed(t, w)
				}
				before := treeOf(t, w.root)
				code, stdout, stderr := w.run(t, binary, spelling)
				if code != 0 || stderr != "" || !strings.HasPrefix(stdout, "usage: deck [<profile>]") {
					t.Fatalf("deck %s = %d, stdout %q, stderr %q, want the usage on stdout and exit 0", spelling, code, stdout, stderr)
				}
				if after := treeOf(t, w.root); !slices.Equal(before, after) {
					t.Fatalf("deck %s changed the file tree: %v, then %v", spelling, before, after)
				}
			})
		}
	}
	// The control: the same config.toml does stop a launch at the config, so
	// the malformed rows above go red if help is dispatched after it.
	t.Run("control: bare deck reads the malformed config.toml", func(t *testing.T) {
		w := newHelpWorld(t)
		writeMalformed(t, w)
		_, _, stderr := w.run(t, binary)
		if !strings.Contains(stderr, "deck configuration:") {
			t.Fatalf("bare deck stderr = %q, want it to contain %q", stderr, "deck configuration:")
		}
	})
}

// TestHelpUsageNamesTheForms (R527): the usage names every form.
func TestHelpUsageNamesTheForms(t *testing.T) {
	code, stdout, stderr := runWithEnv(t, tempDeckEnv(t), "help")
	if code != 0 {
		t.Fatalf("deck help: exit %d %q", code, stderr)
	}
	for _, form := range []string{
		"deck [<profile>]", "-ctl", "-ctl help", "new", "update", "help",
		"--version", "--profiles", "--create-profile",
	} {
		if !strings.Contains(stdout, form) {
			t.Errorf("the usage does not name %q:\n%s", form, stdout)
		}
	}
}

// TestHelpExtraArgumentIsUsageError (R527): a further argument is exit 2.
func TestHelpExtraArgumentIsUsageError(t *testing.T) {
	for _, spelling := range []string{"help", "--help", "-h"} {
		t.Run(spelling, func(t *testing.T) {
			env := tempDeckEnv(t)
			code, stdout, stderr := runWithEnv(t, env, spelling, "x")
			if code != 2 || stdout != "" || !strings.Contains(stderr, "takes no argument") {
				t.Fatalf("deck %s x = %d, stdout %q, stderr %q, want exit 2 and the usage error", spelling, code, stdout, stderr)
			}
			assertEmptyDirs(t, env)
		})
	}
}

// TestProfileNamedHelpIsReachable (R527): the verb does not shadow the profile
// `help`, which -ctl and DECK_PROFILE still reach.
func TestProfileNamedHelpIsReachable(t *testing.T) {
	t.Run("deck help -ctl list", func(t *testing.T) {
		clearDeckProfile(t)
		env := seedCtlSessions(t, []string{"in-default"}, nil)
		makeProfile(t, env, "help")
		seedProfileSession(t, "help", "in-help")
		code, stdout, stderr := runWithEnv(t, env, "help", "-ctl", "list")
		if code != 0 || !strings.Contains(stdout, "in-help") || strings.Contains(stdout, "in-default") {
			t.Fatalf("deck help -ctl list = %d, stdout %q, stderr %q, want the sessions of profile help", code, stdout, stderr)
		}
	})
	t.Run("DECK_PROFILE=help deck", func(t *testing.T) {
		env := tempDeckEnv(t)
		makeProfile(t, env, "help")
		opened := withRecordedTUI(t)
		code, stdout, stderr := runWithEnv(t, append(env, "DECK_PROFILE=help"))
		if code != 0 || !slices.Equal(*opened, []string{"help"}) {
			t.Fatalf("DECK_PROFILE=help deck = %d, stdout %q, stderr %q, opened %v, want the TUI of profile help", code, stdout, stderr, *opened)
		}
	})
}

// seedProfileSession writes one shell row into the profile's state database,
// under the environment the caller has already applied.
func seedProfileSession(t *testing.T, profile, name string) {
	t.Helper()
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, profile)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(settings.Paths)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.CreateSession(context.Background(), store.CreateSessionInput{
		ID: "id-" + name, Name: name, CWD: "/work", Agent: "shell", CapturedPath: "/bin/sh",
		Status: "idle", StatusSource: "hook", StatusAt: 1000, CreatedAt: 1000, NameSource: "user", PermissionProfile: "safe",
	}); err != nil {
		t.Fatal(err)
	}
}
