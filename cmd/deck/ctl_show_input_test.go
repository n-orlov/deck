package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

// showInput runs `-ctl show <name> --json` and the plain form, and returns the
// `input` both print.
func showInput(t *testing.T, env []string, name string) string {
	t.Helper()
	code, stdout, stderr := runWithEnv(t, env, "-ctl", "show", name, "--json")
	if code != 0 || stderr != "" {
		t.Fatalf("show %s --json: exit %d stderr %q", name, code, stderr)
	}
	object, ok := decodeOneDocument(t, stdout).(map[string]any)
	if !ok {
		t.Fatalf("show %s --json: %q is no object", name, stdout)
	}
	input, _ := object["input"].(string)
	code, stdout, stderr = runWithEnv(t, env, "-ctl", "show", name)
	if code != 0 || stderr != "" {
		t.Fatalf("show %s: exit %d stderr %q", name, code, stderr)
	}
	var plain []string
	for _, line := range strings.Split(stdout, "\n") {
		if value, found := strings.CutPrefix(line, "input:"); found {
			plain = append(plain, strings.TrimSpace(value))
		}
	}
	if len(plain) != 1 || plain[0] != input {
		t.Fatalf("show %s prints input %q, --json %q:\n%s", name, plain, input, stdout)
	}
	return input
}

// seedShowSessions seeds one row for each name -> agent kind, each with the
// given status (a row named "stopped" is stopped), on a private tmux socket.
func seedShowSessions(t *testing.T, status string, kinds map[string]string) (env []string, slugs map[string]string) {
	t.Helper()
	env, first := seedCtlWaitSession(t, "first", "shell", status)
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, "default")
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(settings.Paths)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	slugs = map[string]string{"first": first}
	now := time.Now().UnixMilli()
	for name, kind := range kinds {
		rowStatus := status
		if name == "stopped" {
			rowStatus = "stopped"
		}
		row, err := db.CreateSession(context.Background(), store.CreateSessionInput{
			ID: "id-" + name, Name: name, CWD: "/work", Agent: kind, CapturedPath: "/bin/sh",
			Status: rowStatus, StatusSource: "hook", StatusAt: now, CreatedAt: now, NameSource: "user", PermissionProfile: "safe",
		})
		if err != nil {
			t.Fatal(err)
		}
		slugs[name] = row.Slug
	}
	return env, slugs
}

func composerGolden(t *testing.T, kind, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "internal", "agent", "testdata", "composer", kind, name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// R555: `show` reads the input line from the live pane through the agent's
// adapter, styles included.
func TestCtlShowPrintsWhatTheInputHolds(t *testing.T) {
	cases := []struct{ name, kind, golden, want string }{
		{"claude-empty", "claude", "empty", "empty"},
		{"claude-suggestion", "claude", "suggestion", "empty"},
		{"claude-cursor", "claude", "suggestion-cursor", "empty"},
		{"claude-draft", "claude", "draft", "typed"},
		{"claude-shell", "claude", "shell-mode", "typed"},
		{"claude-dialog", "claude", "dialog", "unknown"},
		{"codex-empty", "codex", "empty", "empty"},
		{"codex-draft", "codex", "draft", "typed"},
		{"codex-shell", "codex", "shell-mode", "typed"},
		{"copilot-empty", "copilot", "empty", "empty"},
		{"copilot-draft", "copilot", "draft", "typed"},
		{"copilot-shell", "copilot", "shell-mode", "typed"},
	}
	kinds := map[string]string{}
	for _, tc := range cases {
		kinds[tc.name] = tc.kind
	}
	env, slugs := seedShowSessions(t, "idle", kinds)
	for _, tc := range cases {
		ctlPromptPane(t, slugs[tc.name], composerGolden(t, tc.kind, tc.golden))
		if got := showInput(t, env, tc.name); got != tc.want {
			t.Errorf("%s: input = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// R555: `input` is unknown, not empty, with no live pane, on a Claude pane with
// no composer and for every kind whose composer deck cannot read.
func TestCtlShowInputIsUnknownWhenItCannotBeRead(t *testing.T) {
	kinds := map[string]string{"stopped": "claude", "starting": "claude", "pi": "pi", "qwen": "qwen", "agy": "agy", "shell": "shell"}
	env, slugs := seedShowSessions(t, "running", kinds)
	// A stopped row, and no tmux server at all: there is no live pane.
	if got := showInput(t, env, "stopped"); got != "unknown" {
		t.Errorf("no live pane: input = %q, want unknown", got)
	}
	ctlPromptPane(t, slugs["starting"], "❯ run the tests\n\n● Starting Claude Code")
	for _, name := range []string{"pi", "qwen", "agy", "shell"} {
		ctlPromptPane(t, slugs[name], composerGolden(t, "claude", "empty"))
	}
	for _, name := range []string{"stopped", "starting", "pi", "qwen", "agy", "shell"} {
		if got := showInput(t, env, name); got != "unknown" {
			t.Errorf("%s: input = %q, want unknown", name, got)
		}
	}
}

// R555: reading the input changes nothing, and `list` does not have the key.
func TestCtlShowInputChangesNothingAndListHasNone(t *testing.T) {
	env, slugs := seedShowSessions(t, "idle", map[string]string{"held": "claude"})
	ctlPromptPane(t, slugs["held"], composerGolden(t, "claude", "draft"))
	socket := os.Getenv("DECK_TMUX_SOCKET")
	pane := func() string {
		t.Helper()
		out, err := exec.Command("tmux", "-L", socket, "capture-pane", "-p", "-e", "-t", "deck_"+slugs["held"]).Output() //nolint:gosec // a test's own private tmux socket
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	row, events, audit := ctlPromptRecords(t, "held")
	screen := pane()
	if got := showInput(t, env, "held"); got != "typed" {
		t.Fatalf("input = %q, want typed", got)
	}
	rowAfter, eventsAfter, auditAfter := ctlPromptRecords(t, "held")
	if !reflect.DeepEqual(row, rowAfter) || !reflect.DeepEqual(events, eventsAfter) || audit != auditAfter || screen != pane() {
		t.Errorf("show changed the session: row %+v -> %+v, events %d -> %d, audit %q -> %q", row, rowAfter, len(events), len(eventsAfter), audit, auditAfter)
	}
	for _, args := range [][]string{{"-ctl", "list"}, {"-ctl", "list", "--json"}} {
		code, stdout, stderr := runWithEnv(t, env, args...)
		if code != 0 || strings.Contains(stdout, `"input"`) || strings.Contains(stdout, "typed") {
			t.Errorf("%v: exit %d stderr %q stdout %q, want no input", args, code, stderr, stdout)
		}
	}
}
