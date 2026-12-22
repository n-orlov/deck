package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// QwenDefaultsEnv names the variable that points Qwen Code at a settings file
// below the user's own settings. Its hooks merge with the user's. The variable
// replaces the host's own system defaults file, so deck sets it only when
// nobody else's defaults would be dropped.
const QwenDefaultsEnv = "QWEN_CODE_SYSTEM_DEFAULTS_PATH"

// qwenHostDefaults is the settings file Qwen Code reads when QwenDefaultsEnv
// is unset.
const qwenHostDefaults = "/etc/qwen-code/system-defaults.json"

// QwenHookEvents lists, in order, the events deck's Qwen settings subscribe
// to. PreToolUse is deliberately absent: deck only observes.
var QwenHookEvents = []string{
	"SessionStart", "UserPromptSubmit", "PermissionRequest", "Notification", "PostToolUse", "Stop", "StopFailure", "SessionEnd",
}

// QwenHookTimeoutMillis is the timeout every hook entry declares; Qwen Code
// reads it in milliseconds.
const QwenHookTimeoutMillis = 5000

// qwenHookCommand is the shell command of every hook entry. The deck binary
// arrives in the pane environment (CopilotDeckExeEnv), so the file is the same
// for every launch. It prints nothing and exits 0, whether the variable is
// unset or the hook itself fails; stdin reaches `deck _hook` untouched.
const qwenHookCommand = `[ -n "$` + CopilotDeckExeEnv + `" ] && "$` + CopilotDeckExeEnv + `" _hook >/dev/null 2>&1; exit 0`

type qwenHook struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

type qwenHookGroup struct {
	Hooks []qwenHook `json:"hooks"`
}

type qwenSettingsFile struct {
	General struct {
		EnableAutoUpdate bool `json:"enableAutoUpdate"`
	} `json:"general"`
	Hooks map[string][]qwenHookGroup `json:"hooks"`
}

// QwenSettingsPath is deck's own Qwen settings file under the resolved data
// root deckHome. It is never under Qwen's own home.
func QwenSettingsPath(deckHome string) string {
	return filepath.Join(deckHome, "qwen", "system-defaults.json")
}

// QwenSettings is the content of that file: deck's hooks and
// general.enableAutoUpdate: false, nothing else.
func QwenSettings() []byte {
	settings := qwenSettingsFile{Hooks: make(map[string][]qwenHookGroup, len(QwenHookEvents))}
	for _, event := range QwenHookEvents {
		settings.Hooks[event] = []qwenHookGroup{{Hooks: []qwenHook{{Type: "command", Command: qwenHookCommand, Timeout: QwenHookTimeoutMillis}}}}
	}
	encoded, _ := json.Marshal(settings) // strings, ints and a bool always encode
	return append(encoded, '\n')
}

// qwenWithoutHooks ends every note of a launch that goes without deck's hooks.
const qwenWithoutHooks = "status comes from the pane, and deck cannot see /clear, so the row stays on its launch conversation id"

// SkipInstrumentation keeps deck's settings file out of a launch that would
// drop somebody's defaults: the session already sets QwenDefaultsEnv (to
// anything but deck's own file), or the host has its own defaults file.
func (q Qwen) SkipInstrumentation(in LaunchInput, lookupEnv func(string) (string, bool)) string {
	reason := ""
	if value, set := lookupEnv(QwenDefaultsEnv); set && value != QwenSettingsPath(in.DeckHome) {
		reason = QwenDefaultsEnv + " is already set"
	} else if _, err := os.Stat(q.hostDefaults()); err == nil {
		reason = q.hostDefaults() + " exists"
	}
	if reason == "" {
		return ""
	}
	return "qwen launched without deck's hooks because " + reason + ": " + qwenWithoutHooks
}

func (q Qwen) hostDefaults() string {
	if q.HostDefaults != "" {
		return q.HostDefaults
	}
	return qwenHostDefaults
}

// Instrument adds no argv: it names deck's settings file in QwenDefaultsEnv
// and the deck binary its hooks run in DECK_EXE, with the launch generation
// when the launch holds one. It is pure: the file is written by the launcher
// (InstrumentFiles). A launch with no data root has nowhere to keep the file.
func (Qwen) Instrument(in LaunchInput) ([]string, map[string]string) {
	if in.DeckHome == "" {
		return nil, nil
	}
	env := map[string]string{QwenDefaultsEnv: QwenSettingsPath(in.DeckHome), CopilotDeckExeEnv: in.DeckExecutable}
	if in.LaunchGeneration != "" {
		env[LaunchGenerationEnv] = in.LaunchGeneration
	}
	return nil, env
}

// InstrumentFiles returns deck's Qwen settings file. Writing it is best
// effort: a launch that cannot install it leaves QwenDefaultsEnv alone and
// goes ahead.
func (Qwen) InstrumentFiles(in LaunchInput) []InstrumentFile {
	if in.DeckHome == "" {
		return nil
	}
	return []InstrumentFile{{
		Path: QwenSettingsPath(in.DeckHome), Content: QwenSettings(), DirMode: 0o700,
		Optional: true, DropEnv: []string{QwenDefaultsEnv, CopilotDeckExeEnv}, WithoutIt: qwenWithoutHooks,
	}}
}
