package main

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"
)

// defaultHookTimeout applies to an entry that declares no timeout.
const defaultHookTimeout = 30 * time.Second

// hookEntry is one command hook; agy's timeout is in seconds.
type hookEntry struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

// toolGroup is how the tool events wrap their entries.
type toolGroup struct {
	Matcher string      `json:"matcher"`
	Hooks   []hookEntry `json:"hooks"`
}

// toolEvents take matcher groups; every other event takes entries directly.
var toolEvents = map[string]bool{"PreToolUse": true, "PostToolUse": true}

// hookRunner runs the hooks of <dir>/.agents/hooks.json for each added
// directory, in the session's cwd, with this process's own environment and the
// payload on stdin.
type hookRunner struct {
	dirs []string
	cwd  string
}

// entries reads the hooks files at each firing. A file maps a hook's name to
// its events. No file, an unreadable one or one that is not JSON registers
// nothing.
func (h hookRunner) entries(event, tool string) []hookEntry {
	var commands []hookEntry
	for _, dir := range h.dirs {
		var named map[string]map[string]json.RawMessage
		data, err := os.ReadFile(filepath.Join(dir, ".agents", "hooks.json")) //nolint:gosec // G304: the file agy reads in a directory its argv added
		if err != nil || json.Unmarshal(data, &named) != nil {
			continue
		}
		for _, name := range slices.Sorted(maps.Keys(named)) {
			commands = append(commands, commandEntries(event, tool, named[name][event])...)
		}
	}
	return commands
}

// commandEntries decodes one event's value in the shape the event takes and
// keeps the command entries that match tool.
func commandEntries(event, tool string, raw json.RawMessage) []hookEntry {
	var entries []hookEntry
	if toolEvents[event] {
		var groups []toolGroup
		if json.Unmarshal(raw, &groups) != nil {
			return nil
		}
		for _, group := range groups {
			if group.Matcher == "*" || group.Matcher == tool {
				entries = append(entries, group.Hooks...)
			}
		}
	} else if json.Unmarshal(raw, &entries) != nil {
		return nil
	}
	return slices.DeleteFunc(entries, func(e hookEntry) bool { return e.Type != "command" || e.Command == "" })
}

// hookResult is what one hook entry did: failed (non-zero exit or timeout), or
// printed something that is not a JSON object.
type hookResult struct {
	failed bool
	output string
}

func (r hookResult) accepted() bool {
	var object map[string]any
	return json.Unmarshal([]byte(r.output), &object) == nil && object != nil
}

// run runs one hook command to its end, under its timeout.
func (h hookRunner) run(entry hookEntry, payload []byte) hookResult {
	timeout := defaultHookTimeout
	if entry.Timeout > 0 {
		timeout = time.Duration(entry.Timeout) * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	// The program is the constant sh; the script is the hook entry of the
	// hooks file this fixture was pointed at, exactly what agy runs.
	process := exec.CommandContext(ctx, "sh")
	process.Args = append(process.Args, "-c", entry.Command)
	process.Dir = h.cwd
	process.Stdin = bytes.NewReader(payload)
	var out bytes.Buffer
	process.Stdout = &out
	// A hook that leaves a child holding stdout must not outlive the timeout.
	process.WaitDelay = timeout
	err := process.Run()
	return hookResult{failed: err != nil, output: out.String()}
}
