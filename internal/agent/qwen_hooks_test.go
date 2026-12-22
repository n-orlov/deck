package agent

import (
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

// R490: the settings file holds the eight hooks, each silent and exiting 0 with
// a 5000 ms timeout, general.enableAutoUpdate: false, and no other setting.
func TestQwenSettingsHoldTheEightHooksAndAutoUpdateOffOnly(t *testing.T) {
	var doc map[string]any
	if err := json.Unmarshal(QwenSettings(), &doc); err != nil {
		t.Fatalf("settings are not JSON: %v", err)
	}
	if len(doc) != 2 || !reflect.DeepEqual(doc["general"], map[string]any{"enableAutoUpdate": false}) {
		t.Fatalf("settings = %#v, want only general.enableAutoUpdate: false and hooks", doc)
	}
	hooks, _ := doc["hooks"].(map[string]any)
	want := []string{"Notification", "PermissionRequest", "PostToolUse", "SessionEnd", "SessionStart", "Stop", "StopFailure", "UserPromptSubmit"}
	var events []string
	for event := range hooks {
		events = append(events, event)
	}
	slices.Sort(events)
	if !slices.Equal(events, want) {
		t.Fatalf("hook events = %v, want %v", events, want)
	}
	for _, event := range events {
		entry := map[string]any{"type": "command", "command": qwenHookCommand, "timeout": float64(5000)}
		if !reflect.DeepEqual(hooks[event], []any{map[string]any{"hooks": []any{entry}}}) {
			t.Fatalf("%s = %#v, want one command hook %#v", event, hooks[event], entry)
		}
	}
}

// R490: the hook command hands its stdin to the deck binary the pane names,
// prints nothing and exits 0 whatever happens.
func TestQwenHookCommandIsSilentAndExitsZero(t *testing.T) {
	dir := t.TempDir()
	stdin := filepath.Join(dir, "stdin")
	script := func(name, body string) string {
		path := filepath.Join(dir, name)
		if err := testexec.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	failing := script("failing", "cat > '"+stdin+"'; printf 'args:%s' \"$*\" >> '"+stdin+"'; echo out; echo err >&2; exit 3\n")
	for name, executable := range map[string]string{"unset": "", "missing": filepath.Join(dir, "gone"), "failing": failing} {
		t.Run(name, func(t *testing.T) {
			cmd := exec.Command("sh", "-c", qwenHookCommand)
			cmd.Stdin = strings.NewReader("payload\n")
			cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
			if executable != "" {
				cmd.Env = append(cmd.Env, "DECK_EXE="+executable)
			}
			output, err := cmd.CombinedOutput()
			if err != nil || len(output) != 0 {
				t.Fatalf("hook = %q, %v; want silence and exit 0", output, err)
			}
		})
	}
	if got, err := os.ReadFile(stdin); err != nil || string(got) != "payload\nargs:_hook" {
		t.Fatalf("the deck binary got %q, %v; want the payload and _hook", got, err)
	}
}

// R490: Instrument names deck's own file and binary, adds no argv, and the one
// optional file leaves the variables alone when it cannot be written.
func TestQwenInstrumentNamesDecksOwnSettingsFile(t *testing.T) {
	in := LaunchInput{DeckExecutable: "/opt/deck", DeckHome: "/data", LaunchGeneration: "g1"}
	argv, env := Qwen{}.Instrument(in)
	want := map[string]string{QwenDefaultsEnv: "/data/qwen/system-defaults.json", "DECK_EXE": "/opt/deck", LaunchGenerationEnv: "g1"}
	if argv != nil || !reflect.DeepEqual(env, want) {
		t.Fatalf("Instrument = %#v, %#v; want no argv and %#v", argv, env, want)
	}
	if _, env = (Qwen{}).Instrument(LaunchInput{DeckExecutable: "/opt/deck", DeckHome: "/data"}); env[LaunchGenerationEnv] != "" || len(env) != 2 {
		t.Fatalf("Instrument without a lease = %#v, want no generation", env)
	}
	files := Qwen{}.InstrumentFiles(in)
	if len(files) != 1 || files[0].Path != want[QwenDefaultsEnv] || !files[0].Optional || files[0].DirMode != 0o700 ||
		string(files[0].Content) != string(QwenSettings()) || !slices.Equal(files[0].DropEnv, []string{QwenDefaultsEnv, "DECK_EXE"}) ||
		!strings.Contains(files[0].WithoutIt, "/clear") {
		t.Fatalf("InstrumentFiles = %#v", files)
	}
	if argv, env := (Qwen{}).Instrument(LaunchInput{}); argv != nil || env != nil || (Qwen{}).InstrumentFiles(LaunchInput{}) != nil {
		t.Fatalf("a launch with no data root was instrumented: %#v, %#v", argv, env)
	}
}

// R490: deck stays out when the variable is already set or the host has its own
// defaults file, and says why and what that costs.
func TestQwenSkipsInstrumentationThatWouldDropDefaults(t *testing.T) {
	absent := filepath.Join(t.TempDir(), "system-defaults.json")
	present := filepath.Join(t.TempDir(), "system-defaults.json")
	if err := os.WriteFile(present, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	in := LaunchInput{DeckHome: "/data"}
	lookup := func(value string, set bool) func(string) (string, bool) {
		return func(key string) (string, bool) {
			if key != QwenDefaultsEnv {
				t.Fatalf("looked up %q", key)
			}
			return value, set
		}
	}
	for name, tc := range map[string]struct {
		adapter Qwen
		value   string
		set     bool
		because string
	}{
		"nothing in the way":   {adapter: Qwen{HostDefaults: absent}},
		"set to decks file":    {adapter: Qwen{HostDefaults: absent}, value: "/data/qwen/system-defaults.json", set: true, because: "QWEN_CODE_SYSTEM_DEFAULTS_PATH is already set"},
		"variable set":         {adapter: Qwen{HostDefaults: absent}, value: "/mine.json", set: true, because: "QWEN_CODE_SYSTEM_DEFAULTS_PATH is already set"},
		"variable set, empty":  {adapter: Qwen{HostDefaults: absent}, set: true, because: "QWEN_CODE_SYSTEM_DEFAULTS_PATH is already set"},
		"host has its own one": {adapter: Qwen{HostDefaults: present}, because: present + " exists"},
	} {
		t.Run(name, func(t *testing.T) {
			note := tc.adapter.SkipInstrumentation(in, lookup(tc.value, tc.set))
			if tc.because == "" {
				if note != "" {
					t.Fatalf("note = %q, want instrumentation", note)
				}
				return
			}
			if !strings.Contains(note, tc.because) || !strings.Contains(note, "/clear") || !strings.Contains(note, "status comes from the pane") {
				t.Fatalf("note = %q, want it to say %q and what is lost", note, tc.because)
			}
		})
	}
	if got := (Qwen{}).hostDefaults(); got != "/etc/qwen-code/system-defaults.json" {
		t.Fatalf("host defaults = %q", got)
	}
}
