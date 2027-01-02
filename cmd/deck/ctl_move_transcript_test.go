package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/agent"
)

// movedTranscript writes a transcript of movedConversation where an agent of
// kind, started in cwd with its HOME at home and no override, keeps it.
func movedTranscript(t *testing.T, kind, home, cwd string) {
	t.Helper()
	var path string
	switch kind {
	case "claude":
		path = filepath.Join(home, ".claude", "projects", agent.ClaudeProjectDir(cwd), movedConversation+".jsonl")
	case "codex":
		path = filepath.Join(home, ".codex", "sessions", "2027", "01", "01", "rollout-x-"+movedConversation+".jsonl")
	case "pi":
		encoded := "--" + strings.ReplaceAll(strings.TrimPrefix(cwd, "/"), "/", "-") + "--"
		path = filepath.Join(home, ".pi", "agent", "sessions", encoded, "2027-01-01T00-00-00_"+movedConversation+".jsonl")
	case "copilot":
		path = filepath.Join(home, ".copilot", "session-state", movedConversation, "events.jsonl")
	case "qwen":
		slug := regexp.MustCompile(`[^a-zA-Z0-9]`).ReplaceAllString(cwd, "-")
		path = filepath.Join(home, ".qwen", "projects", slug, "chats", movedConversation+".jsonl")
	case "agy":
		path = filepath.Join(home, ".gemini", "antigravity-cli", "brain", movedConversation, ".system_generated", "logs", "transcript_full.jsonl")
	default:
		t.Fatalf("no transcript layout for %q", kind)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{\"type\":\"session\",\"id\":\""+movedConversation+"\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// newTranscriptMoveEnv is a moveEnv whose deck process has its HOME at an empty
// directory, which it returns, and no transcript override.
func newTranscriptMoveEnv(t *testing.T) (moveEnv, string) {
	t.Helper()
	e := newMoveEnv(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	e.env = append(e.env, "HOME="+home)
	for _, key := range []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME", "COPILOT_HOME", "QWEN_HOME", "QWEN_RUNTIME_DIR"} {
		t.Setenv(key, "")
		e.env = append(e.env, key+"=")
	}
	return e, home
}

// configEnv gives profile the [env] table of one variable.
func (e moveEnv) configEnv(profile, key, value string) {
	e.t.Helper()
	conf := e.settings(profile).Paths.ConfigFile
	if err := os.WriteFile(conf, []byte(fmt.Sprintf("[env]\n%s = %q\n", key, value)), 0o600); err != nil {
		e.t.Fatal(err)
	}
}

// movesWithUsedMark moves the session "kept", which must arrive with its
// conversation marked used, with the note when left and no stderr otherwise.
func (e moveEnv) movesWithUsedMark(left bool) {
	e.t.Helper()
	note := ""
	if left {
		note = "note: session \"kept\": profile \"work\" does not find its conversation, which a relaunch there would start without\n"
	}
	e.expect("kept: moved to profile \"work\"\n", note, "-ctl", "move", "kept", "--to-profile", "work")
	if used := e.value("work", `SELECT conversation_used FROM sessions WHERE id = 'id-kept'`); used != "1" {
		e.t.Fatalf("arrival conversation_used = %s, want 1", used)
	}
}

// R572: every agent's conversation is looked for under the HOME its pane has in
// each profile, which need not be the deck process's own.
func TestCtlMovePaneHome(t *testing.T) {
	for _, kind := range []string{"claude", "codex", "pi", "copilot", "qwen", "agy"} {
		t.Run(kind+"/old", func(t *testing.T) {
			e, _ := newTranscriptMoveEnv(t)
			profileHome, cwd := t.TempDir(), t.TempDir()
			movedTranscript(t, kind, profileHome, cwd)
			e.seedAgent("default", "kept", "", kind, cwd, movedConversation)
			e.configEnv("default", "HOME", profileHome)
			e.movesWithUsedMark(true)
		})
		t.Run(kind+"/both", func(t *testing.T) {
			e, home := newTranscriptMoveEnv(t)
			cwd := t.TempDir()
			movedTranscript(t, kind, home, cwd)
			e.seedAgent("default", "kept", "", kind, cwd, movedConversation)
			e.movesWithUsedMark(false)
		})
		t.Run(kind+"/new", func(t *testing.T) {
			e, home := newTranscriptMoveEnv(t)
			cwd := t.TempDir()
			movedTranscript(t, kind, home, cwd)
			e.seedAgent("default", "kept", "", kind, cwd, movedConversation)
			e.configEnv("work", "HOME", t.TempDir())
			e.movesWithUsedMark(true)
		})
	}
}

// R572: the session's own env travels with it and beats both profiles' [env].
func TestCtlMoveSessionHomeWins(t *testing.T) {
	e, _ := newTranscriptMoveEnv(t)
	sessionHome, cwd := t.TempDir(), t.TempDir()
	movedTranscript(t, "pi", sessionHome, cwd)
	e.seedAgent("default", "kept", "", "pi", cwd, movedConversation)
	e.exec("default", fmt.Sprintf(`UPDATE sessions SET env = '{"HOME":%q}'`, sessionHome))
	e.configEnv("default", "HOME", t.TempDir())
	e.configEnv("work", "HOME", t.TempDir())
	e.movesWithUsedMark(false)
}

// R572: a relative override is read from the session's cwd, where its pane
// starts.
func TestCtlMoveRelativeDir(t *testing.T) {
	for _, tc := range []struct{ kind, variable, value, home string }{
		{"pi", "HOME", "under", "under"},
		{"codex", "CODEX_HOME", "under/.codex", "under"},
		{"copilot", "COPILOT_HOME", "under/.copilot", "under"},
		{"qwen", "QWEN_HOME", "under/.qwen", "under"},
		{"agy", "HOME", "under", "under"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			e, _ := newTranscriptMoveEnv(t)
			cwd := t.TempDir()
			movedTranscript(t, tc.kind, filepath.Join(cwd, tc.home), cwd)
			e.seedAgent("default", "kept", "", tc.kind, cwd, movedConversation)
			e.configEnv("default", tc.variable, tc.value)
			e.movesWithUsedMark(true)
		})
	}
}
