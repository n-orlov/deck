package agent

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/testexec"
)

// R495: the hooks file is exactly deck's one named hook, with SessionStart,
// PreInvocation, PostToolUse and Stop, each a command with a 5-second timeout,
// and no PreToolUse. PostToolUse alone takes a matcher group.
func TestAgyHooksFileHoldsTheFourEventsOnly(t *testing.T) {
	var doc map[string]any
	if err := json.Unmarshal(AgyHooks(), &doc); err != nil {
		t.Fatalf("hooks file is not JSON: %v", err)
	}
	entries := []any{map[string]any{"type": "command", "command": agyHookCommand, "timeout": float64(5)}}
	want := map[string]any{"deck-status": map[string]any{
		"SessionStart":  entries,
		"PreInvocation": entries,
		"PostToolUse":   []any{map[string]any{"matcher": "*", "hooks": entries}},
		"Stop":          entries,
	}}
	if !reflect.DeepEqual(doc, want) {
		t.Fatalf("hooks file = %#v, want %#v", doc, want)
	}
	if bytes.Contains(AgyHooks(), []byte("PreToolUse")) {
		t.Fatalf("hooks file names PreToolUse: %s", AgyHooks())
	}
}

// installedAgyHookCommands are the commands of the written file, one per entry.
func installedAgyHookCommands(t *testing.T) []string {
	t.Helper()
	var doc map[string]map[string][]struct {
		Command string `json:"command"`
		Hooks   []struct {
			Command string `json:"command"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(AgyHooks(), &doc); err != nil {
		t.Fatal(err)
	}
	var commands []string
	for _, entries := range doc["deck-status"] {
		for _, entry := range entries {
			if entry.Command != "" {
				commands = append(commands, entry.Command)
			}
			for _, hook := range entry.Hooks {
				commands = append(commands, hook.Command)
			}
		}
	}
	if len(commands) != len(AgyHookEvents) {
		t.Fatalf("installed commands = %q, want one per event", commands)
	}
	return commands
}

// R495: each installed command prints exactly `{}` and exits 0 when deck's
// binary is missing, when it fails and when the pane names none; what deck
// prints never reaches the agent, and stdin reaches `deck _hook` untouched.
func TestAgyHookCommandPrintsAnEmptyObjectAndExitsZero(t *testing.T) {
	dir := t.TempDir()
	stdin := filepath.Join(dir, "stdin")
	failing := filepath.Join(dir, "failing")
	script := "#!/bin/sh\ncat > '" + stdin + "'; printf 'args:%s' \"$*\" >> '" + stdin + "'; echo out; echo err >&2; exit 3\n"
	if err := testexec.WriteFile(failing, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, executable := range map[string]string{"unset": "", "missing": filepath.Join(dir, "gone"), "failing": failing} {
		t.Run(name, func(t *testing.T) {
			for _, command := range installedAgyHookCommands(t) {
				var stdout, stderr bytes.Buffer
				cmd := exec.Command("sh", "-c", command)
				cmd.Stdin = strings.NewReader("payload\n")
				cmd.Stdout, cmd.Stderr = &stdout, &stderr
				cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
				if executable != "" {
					cmd.Env = append(cmd.Env, "DECK_EXE="+executable)
				}
				if err := cmd.Run(); err != nil || stdout.String() != "{}" || stderr.Len() != 0 {
					t.Fatalf("hook = %q, stderr %q, %v; want exactly {} and exit 0", stdout.String(), stderr.String(), err)
				}
			}
		})
	}
	if got, err := os.ReadFile(stdin); err != nil || string(got) != "payload\nargs:_hook" {
		t.Fatalf("the deck binary got %q, %v; want the payload and _hook", got, err)
	}
}

// R495: Instrument adds deck's own directory with --add-dir and names the deck
// binary, and the one required file is the hooks file in that directory.
func TestAgyInstrumentAddsDecksOwnDirectory(t *testing.T) {
	in := LaunchInput{DeckExecutable: "/opt/deck", DeckHome: "/data", LaunchGeneration: "g1"}
	argv, env := Agy{}.Instrument(in)
	if !slices.Equal(argv, []string{"--add-dir", "/data/agy"}) ||
		!reflect.DeepEqual(env, map[string]string{"DECK_EXE": "/opt/deck", LaunchGenerationEnv: "g1"}) {
		t.Fatalf("Instrument = %#v, %#v", argv, env)
	}
	if _, env = (Agy{}).Instrument(LaunchInput{DeckExecutable: "/opt/deck", DeckHome: "/data"}); len(env) != 1 {
		t.Fatalf("Instrument without a lease = %#v, want no generation", env)
	}
	files := Agy{}.InstrumentFiles(in)
	if len(files) != 1 || files[0].Path != "/data/agy/.agents/hooks.json" || files[0].Optional ||
		files[0].DirMode != 0o700 || string(files[0].Content) != string(AgyHooks()) {
		t.Fatalf("InstrumentFiles = %#v", files)
	}
	if argv, env := (Agy{}).Instrument(LaunchInput{}); argv != nil || env != nil || (Agy{}).InstrumentFiles(LaunchInput{}) != nil {
		t.Fatalf("a launch with no data root was instrumented: %#v, %#v", argv, env)
	}
}
