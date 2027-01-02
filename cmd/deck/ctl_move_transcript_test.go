package main

import (
	"fmt"
	"os"
	"os/exec"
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

// linkedCWD is a cwd that is a link to the directory code of a folder it
// returns first. The cwd's own parent is another one.
func linkedCWD(t *testing.T) (parent, cwd string) {
	t.Helper()
	parent, cwd = t.TempDir(), filepath.Join(t.TempDir(), "link")
	code := filepath.Join(parent, "code")
	if err := os.Mkdir(code, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(code, cwd); err != nil {
		t.Fatal(err)
	}
	return parent, cwd
}

// R572: a pane of a session with a linked cwd runs in the directory the link
// leads to, so a relative directory is read from there, and the agent names
// the folder of its conversations after it.
func TestCtlMoveLinkedCWD(t *testing.T) {
	for _, tc := range []struct{ kind, variable, value string }{
		{"claude", "CLAUDE_CONFIG_DIR", "../.claude"},
		{"codex", "CODEX_HOME", "../.codex"},
		{"copilot", "COPILOT_HOME", "../.copilot"},
		{"qwen", "QWEN_HOME", "../.qwen"},
		{"qwen", "QWEN_RUNTIME_DIR", "../.qwen"},
		{"pi", "HOME", ".."},
		{"agy", "HOME", ".."},
	} {
		t.Run(tc.kind+"/"+tc.variable, func(t *testing.T) {
			for _, both := range []bool{false, true} {
				e, _ := newTranscriptMoveEnv(t)
				parent, cwd := linkedCWD(t)
				movedTranscript(t, tc.kind, parent, filepath.Join(parent, "code"))
				e.seedAgent("default", "kept", "", tc.kind, cwd, movedConversation)
				e.configEnv("default", tc.variable, tc.value)
				if both {
					e.configEnv("work", tc.variable, tc.value)
				}
				e.movesWithUsedMark(!both)
			}
		})
	}
}

// R572: a ".." behind a link inside CODEX_HOME is the file system's to read, as
// it is when Codex opens the directory.
func TestCtlMoveCodexHomeBehindLink(t *testing.T) {
	e, _ := newTranscriptMoveEnv(t)
	parent, link := linkedCWD(t)
	cwd := t.TempDir()
	movedTranscript(t, "codex", parent, cwd)
	e.seedAgent("default", "kept", "", "codex", cwd, movedConversation)
	e.configEnv("default", "CODEX_HOME", link+"/../.codex")
	e.movesWithUsedMark(true)
}

// homelessServer starts a tmux server on the private socket of both profiles
// whose new panes have no HOME, and proves that they have none.
func homelessServer(t *testing.T) {
	t.Helper()
	tmux := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("tmux", append([]string{"-L", os.Getenv("DECK_TMUX_SOCKET")}, args...)...).CombinedOutput(); err != nil { //nolint:gosec // G702: fixed arguments and the private socket privateTmuxSocket names
			t.Fatalf("tmux %s: %v: %s", args[0], err, out)
		}
	}
	tmux("new-session", "-d", "-s", "keep", "exec sleep 60")
	t.Cleanup(func() { tmux("kill-server") })
	tmux("set-environment", "-gr", "HOME")
	seen := filepath.Join(t.TempDir(), "home")
	tmux("new-session", "-d", "-s", "look", "/bin/sh", "-c", `printf %s "${HOME-unset}" >"$1"; tmux wait-for -S looked`, "sh", seen)
	tmux("wait-for", "looked")
	if got, err := os.ReadFile(seen); err != nil || string(got) != "unset" {
		t.Fatalf("HOME of a pane = %q, %v, want unset", got, err)
	}
}

// accountHome makes home this user's home directory in the account database
// the deck of e asks; "" is an account without an entry.
func (e *moveEnv) accountHome(home string) {
	e.t.Helper()
	script := "#!/bin/sh\nexit 2\n"
	if home != "" {
		script = fmt.Sprintf("#!/bin/sh\n[ \"$1 $2\" = 'passwd %d' ] && echo 'u:x:%[1]d:0::%s:/bin/sh'\n", os.Getuid(), home)
	}
	dir := e.t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "getent"), []byte(script), 0o700); err != nil {
		e.t.Fatal(err)
	}
	e.env = append(e.env, "PATH="+dir+":"+os.Getenv("PATH"))
}

// R572: an agent in a pane without a HOME uses the home directory of the
// user's account, never the HOME of the deck that moves the session.
func TestCtlMoveNoPaneHome(t *testing.T) {
	for _, kind := range []string{"claude", "codex", "pi", "copilot", "qwen", "agy"} {
		for _, tc := range []struct {
			name string
			// account reports an entry whose home has the transcript.
			account bool
			// homed is the profile that has the deck's own HOME in its [env].
			homed string
			left  bool
		}{
			{"new", false, "default", true},
			{"acct", true, "default", false},
			{"old", true, "work", true},
		} {
			t.Run(kind+"/"+tc.name, func(t *testing.T) {
				e, home := newTranscriptMoveEnv(t)
				homelessServer(t)
				cwd, account := t.TempDir(), ""
				if tc.account {
					account = t.TempDir()
					movedTranscript(t, kind, account, cwd)
				}
				if tc.homed == "default" {
					movedTranscript(t, kind, home, cwd)
				}
				e.accountHome(account)
				e.seedAgent("default", "kept", "", kind, cwd, movedConversation)
				e.configEnv(tc.homed, "HOME", home)
				e.movesWithUsedMark(tc.left)
			})
		}
	}
}

// R572: an empty HOME is no HOME, and a transcript only the deck's own HOME has
// is no conversation of either profile's pane.
func TestCtlMoveEmptyPaneHome(t *testing.T) {
	e, home := newTranscriptMoveEnv(t)
	e.accountHome("")
	cwd := t.TempDir()
	movedTranscript(t, "pi", home, cwd)
	e.seedAgent("default", "kept", "", "pi", cwd, movedConversation)
	e.exec("default", `UPDATE sessions SET env = '{"HOME":""}'`)
	e.expect("kept: moved to profile \"work\"\n", "", "-ctl", "move", "kept", "--to-profile", "work")
	if used := e.value("work", `SELECT conversation_used FROM sessions WHERE id = 'id-kept'`); used != "0" {
		t.Fatalf("arrival conversation_used = %s, want 0", used)
	}
}
