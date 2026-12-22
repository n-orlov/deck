package agent

import (
	"encoding/json"
	"path/filepath"
)

// AgyHookEvents lists, in order, the events deck's Antigravity hooks file
// subscribes to. PreToolUse is deliberately absent: deck only observes.
var AgyHookEvents = []string{"SessionStart", "PreInvocation", "PostToolUse", "Stop"}

// AgyHookTimeoutSec is the timeout every hook entry declares; Antigravity
// reads it in seconds.
const AgyHookTimeoutSec = 5

// agyHookCommand is the shell command of every hook entry. Antigravity runs
// hooks synchronously and reads a JSON object from each, so it prints exactly
// `{}`, which changes nothing, and exits 0 whether DECK_EXE is unset, names no
// file or the hook itself fails. The deck binary arrives in the pane
// environment, so the file is the same for every launch; stdin reaches
// `deck _hook` untouched.
const agyHookCommand = `[ -n "$` + CopilotDeckExeEnv + `" ] && "$` + CopilotDeckExeEnv + `" _hook >/dev/null 2>&1; printf '{}'; exit 0`

// agyToolEvent is the one subscribed event Antigravity takes as matcher
// groups; the others take their entries directly.
const agyToolEvent = "PostToolUse"

type agyHook struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

type agyHookGroup struct {
	Matcher string    `json:"matcher"`
	Hooks   []agyHook `json:"hooks"`
}

// AgyHooksDir is deck's own directory that every agy launch adds to its
// workspace with --add-dir, under the resolved data root deckHome. It is never
// under ~/.gemini.
func AgyHooksDir(deckHome string) string {
	return filepath.Join(deckHome, "agy")
}

// AgyHooksPath is the hooks file Antigravity reads from that directory.
func AgyHooksPath(deckHome string) string {
	return filepath.Join(AgyHooksDir(deckHome), ".agents", "hooks.json")
}

// AgyHooks is the content of that file: deck's named hook and nothing else.
func AgyHooks() []byte {
	entry := []agyHook{{Type: "command", Command: agyHookCommand, Timeout: AgyHookTimeoutSec}}
	events := make(map[string]any, len(AgyHookEvents))
	for _, event := range AgyHookEvents {
		events[event] = entry
		if event == agyToolEvent {
			events[event] = []agyHookGroup{{Matcher: "*", Hooks: entry}}
		}
	}
	encoded, _ := json.Marshal(map[string]any{"deck-status": events}) // strings and ints always encode
	return append(encoded, '\n')
}

// Instrument adds deck's hooks directory to the launch and names the deck
// binary its hooks run in DECK_EXE, with the launch generation when the launch
// holds one. It is pure: the file is written by the launcher
// (InstrumentFiles). A launch with no data root has nowhere to keep the file.
func (Agy) Instrument(in LaunchInput) ([]string, map[string]string) {
	if in.DeckHome == "" {
		return nil, nil
	}
	env := map[string]string{CopilotDeckExeEnv: in.DeckExecutable}
	if in.LaunchGeneration != "" {
		env[LaunchGenerationEnv] = in.LaunchGeneration
	}
	return []string{"--add-dir", AgyHooksDir(in.DeckHome)}, env
}

// InstrumentFiles returns deck's hooks file. It is required: only a hook can
// tell deck the conversation id agy mints, so a launch that cannot write it
// fails.
func (Agy) InstrumentFiles(in LaunchInput) []InstrumentFile {
	if in.DeckHome == "" {
		return nil
	}
	return []InstrumentFile{{Path: AgyHooksPath(in.DeckHome), Content: AgyHooks(), DirMode: 0o700}}
}
