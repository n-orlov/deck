package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/testexec"
)

const lostCtlConversation = "7f1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"

// lostCtlSession is one stopped row of agentKind whose conversation was used
// and has no transcript, with a stub agent and a private tmux server.
type lostCtlSession struct {
	t            *testing.T
	env          []string
	home, cwd    string
	socket, tmux string
}

func seedLostCtlSession(t *testing.T, agentKind string) lostCtlSession {
	t.Helper()
	s := lostCtlSession{t: t, env: seedCtlSessions(t, nil, nil), home: t.TempDir(), cwd: t.TempDir(), socket: "ctllost" + agentKind}
	tmuxTmp, err := os.MkdirTemp("", "dkl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmuxTmp) })
	s.tmux = tmuxTmp
	bin := t.TempDir()
	if err := testexec.WriteFile(filepath.Join(bin, agentKind), []byte("#!/bin/sh\nsleep 30\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := bin + string(os.PathListSeparator) + os.Getenv("PATH")
	t.Cleanup(func() { _ = s.tmuxCommand("kill-server").Run() })
	s.env = append(s.env, "DECK_TMUX_SOCKET="+s.socket, "TMUX_TMPDIR="+tmuxTmp, "PATH="+path, "HOME="+s.home,
		"CLAUDE_CONFIG_DIR=", "QWEN_HOME=", "QWEN_RUNTIME_DIR=")
	db := s.open()
	defer func() { _ = db.Close() }()
	now := time.Now().UnixMilli()
	if _, err := db.CreateSession(context.Background(), store.CreateSessionInput{
		ID: "id-lost", Name: "lost", CWD: s.cwd, Agent: agentKind, CapturedPath: path, ConversationID: lostCtlConversation,
		Status: "stopped", StatusSource: "tmux", StatusAt: now, CreatedAt: now, NameSource: "user", PermissionProfile: "safe",
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.MarkConversationUsed(context.Background(), "id-lost", lostCtlConversation); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s lostCtlSession) open() *store.Store {
	s.t.Helper()
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, "default")
	if err != nil {
		s.t.Fatal(err)
	}
	db, err := store.Open(settings.Paths)
	if err != nil {
		s.t.Fatal(err)
	}
	return db
}

func (s lostCtlSession) tmuxCommand(args ...string) *exec.Cmd {
	cmd := exec.Command("tmux", append([]string{"-L", s.socket}, args...)...)
	cmd.Env = append(os.Environ(), "TMUX_TMPDIR="+s.tmux)
	return cmd
}

// pane is the session's pane command line, or "" with none.
func (s lostCtlSession) pane() string {
	out, err := s.tmuxCommand("list-panes", "-t", "=deck_lost:", "-F", "#{pane_start_command}").Output()
	if err != nil {
		return ""
	}
	return string(out)
}

func (s lostCtlSession) show() string {
	s.t.Helper()
	code, stdout, stderr := runWithEnv(s.t, s.env, "-ctl", "show", "lost", "--json")
	if code != 0 {
		s.t.Fatalf("show: exit=%d %q", code, stderr)
	}
	return stdout
}

// refused runs a verb that must exit 4, name each of want and change nothing.
func (s lostCtlSession) refused(args []string, want ...string) {
	s.t.Helper()
	before := s.show()
	code, stdout, stderr := runWithEnv(s.t, s.env, args...)
	if code != 4 || stdout != "" {
		s.t.Fatalf("%v: exit=%d stdout=%q stderr=%q, want 4 and no output", args, code, stdout, stderr)
	}
	for _, text := range want {
		if !strings.Contains(stderr, text) {
			s.t.Fatalf("%v: stderr = %q, want it to hold %q", args, stderr, text)
		}
	}
	if after := s.show(); after != before || s.pane() != "" {
		s.t.Fatalf("%v changed the session:\n%s\nwas\n%s\npane %q", args, after, before, s.pane())
	}
}

// R543 line 2: `-ctl resume` of a lost conversation exits 4, changes nothing
// and names --fresh; with --fresh it starts it blank and the note says so.
func TestCtlResumeOfALostConversationNeedsFresh(t *testing.T) {
	for _, agentKind := range []string{"claude", "qwen"} {
		t.Run(agentKind, func(t *testing.T) {
			s := seedLostCtlSession(t, agentKind)
			s.refused([]string{"-ctl", "resume", "lost"}, "no longer has this conversation", "--fresh")
			s.refused([]string{"-ctl", "resume", "lost", "--json"}, "--fresh")
			code, stdout, stderr := runWithEnv(t, s.env, "-ctl", "resume", "lost", "--fresh", "--json")
			if code != 0 || !strings.Contains(stdout, `"note":"`+ctlBlankStartNote+`"`) {
				t.Fatalf("resume --fresh: exit=%d stdout=%q stderr=%q", code, stdout, stderr)
			}
			if pane := s.pane(); !strings.Contains(pane, "--session-id") || strings.Contains(pane, "--resume") {
				t.Fatalf("pane = %q, want a blank start", pane)
			}
		})
	}
}

// R543 line 2: in text output the note of a blank start is on stderr.
func TestCtlResumeFreshSaysTheBlankStartInTextOutput(t *testing.T) {
	s := seedLostCtlSession(t, "claude")
	code, stdout, stderr := runWithEnv(t, s.env, "-ctl", "resume", "lost", "--fresh")
	if code != 0 || stdout != "lost: resumed\n" || !strings.Contains(stderr, ctlBlankStartNote) {
		t.Fatalf("resume --fresh: exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

// R543 line 2: on a row that is not lost --fresh changes nothing about the
// resume.
func TestCtlResumeFreshResumesAConversationThatIsNotLost(t *testing.T) {
	s := seedLostCtlSession(t, "claude")
	transcripts := filepath.Join(s.home, ".claude", "projects", agent.ClaudeProjectDir(s.cwd))
	if err := os.MkdirAll(transcripts, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(transcripts, lostCtlConversation+".jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := runWithEnv(t, s.env, "-ctl", "resume", "lost", "--fresh", "--json")
	if code != 0 || strings.Contains(stdout, `"note"`) {
		t.Fatalf("resume --fresh: exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if pane := s.pane(); !strings.Contains(pane, "--resume") || strings.Contains(pane, "--session-id") {
		t.Fatalf("pane = %q, want the resume argv", pane)
	}
}

// R543 line 3: `-ctl send --resume` exits 4, sends nothing and names
// `-ctl resume --fresh`.
func TestCtlSendResumeOfALostConversationSendsNothing(t *testing.T) {
	s := seedLostCtlSession(t, "claude")
	s.refused([]string{"-ctl", "send", "lost", "--resume", "-m", "hello"}, "-ctl resume --fresh", "nothing was sent")
}

// R543 lines 2 and 3: a missing working directory does not hide the lost
// conversation: still exit 4, --fresh named and nothing changed.
func TestCtlLostConversationWithAMissingWorkingDirectoryIsStillRefused(t *testing.T) {
	for _, agentKind := range []string{"claude", "qwen"} {
		t.Run(agentKind, func(t *testing.T) {
			s := seedLostCtlSession(t, agentKind)
			if err := os.RemoveAll(s.cwd); err != nil {
				t.Fatal(err)
			}
			s.refused([]string{"-ctl", "resume", "lost"}, "no longer has this conversation", "--fresh")
			s.refused([]string{"-ctl", "send", "lost", "--resume", "-m", "hello"}, "-ctl resume --fresh", "nothing was sent")
		})
	}
}
