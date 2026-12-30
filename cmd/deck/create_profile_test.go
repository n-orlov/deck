package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/creack/pty"

	"github.com/n-orlov/deck/internal/config"
)

// terminalAnswering is a real terminal for deck's stdin with answer already
// typed on it, so a run that asks reads it and goes on instead of hanging.
func terminalAnswering(t *testing.T, answer string) *os.File {
	t.Helper()
	master, slave, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = master.Close()
		_ = slave.Close()
	})
	if _, err := master.WriteString(answer); err != nil {
		t.Fatal(err)
	}
	return slave
}

// TestUnknownProfileWithoutTerminalIsRefusedInOneLine (R528): without a
// terminal the launch asks nothing; one line names the profile, the known
// profiles and the command that creates it, and nothing is created.
func TestUnknownProfileWithoutTerminalIsRefusedInOneLine(t *testing.T) {
	for _, row := range []struct {
		name, deckProfile string
		args              []string
	}{
		{name: "deck ghost", args: []string{"ghost"}},
		{name: "DECK_PROFILE=ghost deck", deckProfile: "ghost"},
		{name: "deck new --agent shell", deckProfile: "ghost", args: []string{"new", "--agent", "shell"}},
	} {
		t.Run(row.name, func(t *testing.T) {
			env := tempDeckEnv(t)
			for _, kv := range env {
				key, value, _ := strings.Cut(kv, "=")
				t.Setenv(key, value)
			}
			t.Setenv("DECK_PROFILE", row.deckProfile)
			t.Setenv("DECK_TMUX_SOCKET", "priv-no-terminal")
			// A second profile, so that "known" is more than the constant.
			work := filepath.Join(deckEnvValue(t, env, "DECK_HOME"), "profiles", "work")
			if err := os.MkdirAll(work, 0o700); err != nil {
				t.Fatal(err)
			}
			before := treeOf(t, deckEnvValue(t, env, "DECK_HOME"))
			devNull, err := os.Open(os.DevNull)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = devNull.Close() }()

			var stdout, stderr bytes.Buffer
			code := run(append([]string{"deck"}, row.args...), devNull, &stdout, &stderr)

			want := "deck: no profile \"ghost\" yet (known: default, work); create it with: deck --create-profile ghost\n"
			if code != 1 || stdout.String() != "" || stderr.String() != want {
				t.Fatalf("exit %d, stdout %q, stderr %q, want 1 and stderr %q", code, stdout.String(), stderr.String(), want)
			}
			if after := treeOf(t, deckEnvValue(t, env, "DECK_HOME")); !slices.Equal(before, after) {
				t.Fatalf("the data root changed: %v, then %v", before, after)
			}
			for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME"} {
				if tree := treeOf(t, deckEnvValue(t, env, key)); len(tree) != 1 {
					t.Fatalf("%s is not empty: %v", key, tree)
				}
			}
		})
	}
}

// createProfileRoot points deck at empty XDG directories under one new root,
// so that the config, data and log directories of a profile are three.
func createProfileRoot(t *testing.T) string {
	t.Helper()
	isolateDeckEnv(t)
	t.Setenv("DECK_HOME", "")
	t.Setenv("DECK_PROFILE", "")
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(root, "data"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
	return root
}

func writeProfileFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestCreateProfileVerb (R528): --create-profile makes what the answer `y`
// makes, prints one line, exits 0, asks nothing and opens no TUI, even on a
// terminal; a profile that exists is left as it is.
func TestCreateProfileVerb(t *testing.T) {
	const defaultConfig = "# default profile marker\nascii = true\n"
	for _, row := range []struct {
		name           string
		config, exists bool
		want           string
	}{
		{name: "new name with a default config.toml", config: true, want: "deck: created profile \"work\"\n"},
		{name: "new name without a default config.toml", want: "deck: created profile \"work\"\n"},
		{name: "existing name", config: true, exists: true, want: "deck: profile \"work\" already exists\n"},
	} {
		t.Run(row.name, func(t *testing.T) {
			seed := func(t *testing.T) string {
				root := createProfileRoot(t)
				if row.config {
					writeProfileFixture(t, filepath.Join(root, "config", "deck", "config.toml"), defaultConfig)
				}
				if row.exists {
					writeProfileFixture(t, filepath.Join(root, "data", "deck", "profiles", "work", "kept"), "kept")
				}
				return root
			}
			var want []string
			if row.exists {
				root := seed(t)
				want = treeOf(t, root)
			} else {
				// What the answer `y` creates, in a twin machine.
				root := seed(t)
				var asked bytes.Buffer
				if code := confirmAndCreateProfile("work", os.Getenv, os.UserHomeDir, terminalAnswering(t, "y\n"), &asked); code != 0 {
					t.Fatalf("answer y: exit %d, %q", code, asked.String())
				}
				want = treeOf(t, root)
			}

			root := seed(t)
			saved := launchTUI
			t.Cleanup(func() { launchTUI = saved })
			launchTUI = func(config.Settings, io.Writer) int {
				t.Error("--create-profile opened the TUI")
				return 0
			}
			var stdout, stderr bytes.Buffer
			code := run([]string{"deck", "--create-profile", "work"}, terminalAnswering(t, "n\n"), &stdout, &stderr)

			if code != 0 || stdout.String() != row.want || stderr.String() != "" {
				t.Fatalf("exit %d, stdout %q, stderr %q, want 0 and stdout %q", code, stdout.String(), stderr.String(), row.want)
			}
			if got := treeOf(t, root); !slices.Equal(got, want) {
				t.Fatalf("tree = %q, want %q", got, want)
			}
			if row.exists {
				return
			}
			for _, dir := range []string{"data/deck/profiles/work", "config/deck/profiles/work", "state/deck/profiles/work/log"} {
				if info, err := os.Stat(filepath.Join(root, dir)); err != nil || !info.IsDir() {
					t.Fatalf("%s is not a directory: %v", dir, err)
				}
			}
			copied := slices.Contains(treeOf(t, root), "/config/deck/profiles/work/config.toml="+defaultConfig)
			if copied != row.config {
				t.Fatalf("config.toml copied = %v, want %v: %q", copied, row.config, treeOf(t, root))
			}
		})
	}
}

// TestCreateProfileVerbUsageErrors (R528): an invalid name, a missing name
// and a further argument are exit 2 and create nothing.
func TestCreateProfileVerbUsageErrors(t *testing.T) {
	for _, row := range []struct {
		name string
		args []string
		want string
	}{
		{"invalid name", []string{"--create-profile", "Work"}, `profile names are lowercase`},
		{"missing name", []string{"--create-profile"}, `takes exactly one profile name`},
		{"further argument", []string{"--create-profile", "work", "extra"}, `takes exactly one profile name`},
	} {
		t.Run(row.name, func(t *testing.T) {
			env := tempDeckEnv(t)
			code, stdout, stderr := runWithEnv(t, env, row.args...)
			if code != 2 || stdout != "" || !strings.Contains(stderr, row.want) || strings.Count(stderr, "\n") != 1 {
				t.Fatalf("exit %d, stdout %q, stderr %q, want exit 2 and one line holding %q", code, stdout, stderr, row.want)
			}
			assertEmptyDirs(t, env)
		})
	}
}
