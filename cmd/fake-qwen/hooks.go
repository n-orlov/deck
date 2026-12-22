package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"time"
)

// defaultHookTimeout applies to an entry that declares no timeout.
const defaultHookTimeout = 60 * time.Second

// hookEntry is one command hook; Qwen's timeout is in milliseconds.
type hookEntry struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

type settingsFile struct {
	Hooks map[string][]struct {
		Hooks []hookEntry `json:"hooks"`
	} `json:"hooks"`
}

// hookRunner runs the hooks of the settings file named by
// QWEN_CODE_SYSTEM_DEFAULTS_PATH, in the session's cwd, with this process's own
// environment and the payload on stdin.
type hookRunner struct {
	settings string
	cwd      string
}

// entries reads the settings file at each firing. No file, an unreadable one or
// one that is not JSON registers nothing.
func (h hookRunner) entries(event string) []hookEntry {
	if h.settings == "" {
		return nil
	}
	data, err := os.ReadFile(h.settings)
	if err != nil {
		return nil
	}
	var parsed settingsFile
	if json.Unmarshal(data, &parsed) != nil {
		return nil
	}
	var commands []hookEntry
	for _, matcher := range parsed.Hooks[event] {
		for _, entry := range matcher.Hooks {
			if entry.Type == "command" && entry.Command != "" {
				commands = append(commands, entry)
			}
		}
	}
	return commands
}

// fire runs the event's entries one after another. A failing hook never fails
// the fixture: Qwen carries on after one. It returns how many ran and failed,
// and everything they printed.
func (h hookRunner) fire(event string, payload map[string]any) (ran, failed int, stdout string) {
	entries := h.entries(event)
	if len(entries) == 0 {
		return 0, 0, ""
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return 0, len(entries), ""
	}
	var out bytes.Buffer
	for _, entry := range entries {
		if h.runEntry(entry, encoded, &out) {
			ran++
		} else {
			failed++
		}
	}
	return ran, failed, out.String()
}

// runEntry runs one hook command under its timeout.
func (h hookRunner) runEntry(entry hookEntry, payload []byte, stdout *bytes.Buffer) bool {
	timeout := defaultHookTimeout
	if entry.Timeout > 0 {
		timeout = time.Duration(entry.Timeout) * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	// The program is the constant sh; the script is the hook entry of the
	// settings file this fixture was pointed at, exactly what Qwen runs.
	process := exec.CommandContext(ctx, "sh")
	process.Args = append(process.Args, "-c", entry.Command)
	process.Dir = h.cwd
	process.Stdin = bytes.NewReader(payload)
	process.Stdout = stdout
	// A hook that leaves a child holding stdout must not outlive the timeout.
	process.WaitDelay = timeout
	return process.Run() == nil
}
