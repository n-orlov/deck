package tui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/audit"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/testexec"
	"github.com/n-orlov/deck/internal/tmux"
)

const lostQuestionText = "no longer has this conversation"

// lostClient is a deck wired to the real service, with one session of
// agentName whose used conversation has no transcript and whose pane is live.
type lostClient struct {
	t      *testing.T
	m      Model
	db     *store.Store
	id     string
	slug   string
	socket string
}

func newLostClient(t *testing.T, agentName string) *lostClient {
	t.Helper()
	home, bin, ctx := t.TempDir(), t.TempDir(), context.Background()
	t.Setenv("HOME", home)
	for _, key := range []string{"CLAUDE_CONFIG_DIR", "QWEN_HOME", "QWEN_RUNTIME_DIR"} {
		t.Setenv(key, "")
	}
	if err := testexec.WriteFile(filepath.Join(bin, agentName), []byte("#!/bin/sh\nsleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	paths := config.Paths{Home: home, LogDir: filepath.Join(home, "log"), StateDB: filepath.Join(home, "state.db")}
	db, err := store.Open(paths)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	clock, err := config.NewClock("2025-01-02T03:04:05Z", "")
	if err != nil {
		t.Fatal(err)
	}
	logger, err := audit.New(paths, clock)
	if err != nil {
		t.Fatal(err)
	}
	socket := selectionTestSocket("lost" + agentName)
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() })
	registry := agent.NewRegistry()
	registry.Register(agent.NewClaude())
	registry.Register(agent.NewQwen())
	svc := service.Service{
		Store: db, TMux: tmux.Client{Socket: socket}, Audit: logger, Clock: clock,
		IDs: config.NewIDGenerator("lost-client"), Agents: registry,
		DeckExecutable: filepath.Join(home, "bin", "deck"), DeckHome: home,
	}
	created, err := svc.CreateAgent(ctx, service.AgentCreateInput{Name: "gone", CWD: t.TempDir(), Agent: agentName, PermissionProfile: "safe"})
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}
	if err := db.MarkConversationUsed(ctx, created.ID, created.ConversationID); err != nil {
		t.Fatal(err)
	}
	m := NewWithShellCreatorAttacherKillerResumerProfileSwitcherResumeModerAgentCreatorRegistryPreviewCapturerEnvSetterAndRestarter(
		db, config.Settings{}, "", nil, nil, nil, nil, svc.Resume, nil, nil, nil, registry, nil, nil, svc.Restart)
	c := &lostClient{t: t, m: m, db: db, id: created.ID, slug: created.Slug, socket: socket}
	c.update(tea.WindowSizeMsg{Width: 100, Height: 30})
	c.reload()
	return c
}

func (c *lostClient) update(msg tea.Msg) tea.Cmd {
	next, cmd := c.m.Update(msg)
	c.m = next.(Model)
	return cmd
}

func (c *lostClient) reload() {
	c.t.Helper()
	c.update(c.m.loadSessions())
	if session, ok := c.m.selectedSession(); !ok || session.ID != c.id {
		c.t.Fatalf("selection = (%+v, %v), want the session", session, ok)
	}
}

func (c *lostClient) key(key string) tea.Cmd {
	msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)}
	switch key {
	case "esc":
		msg = tea.KeyMsg{Type: tea.KeyEsc}
	case "enter":
		msg = tea.KeyMsg{Type: tea.KeyEnter}
	}
	return c.update(msg)
}

// ask presses key and delivers the service's answer, which must put the
// question and have changed nothing.
func (c *lostClient) ask(key string) {
	c.t.Helper()
	row, pane := c.row(), c.pane()
	cmd := c.key(key)
	if cmd == nil {
		c.t.Fatalf("%s issued no command (%q)", key, c.m.attachError)
	}
	c.update(cmd())
	view := c.m.View()
	if c.m.lostAsk == nil || !strings.Contains(view, lostQuestionText) || !strings.Contains(view, "A blank one will start") {
		c.t.Fatalf("after %s: no question on screen (%q):\n%s", key, c.m.attachError, view)
	}
	c.unchanged(key, row, pane)
}

// yes answers `y` and delivers the service's answer.
func (c *lostClient) yes() {
	c.t.Helper()
	cmd := c.key("y")
	if cmd == nil {
		c.t.Fatal("y issued no command")
	}
	c.update(cmd())
	if c.m.lostAsk != nil || c.m.attachError != "" {
		c.t.Fatalf("after y: question %v, error %q", c.m.lostAsk != nil, c.m.attachError)
	}
}

func (c *lostClient) row() store.Session {
	c.t.Helper()
	session, err := c.db.GetSession(context.Background(), c.id)
	if err != nil {
		c.t.Fatal(err)
	}
	return session
}

// pane is the live pane's process id and command line, or "" with none.
func (c *lostClient) pane() string {
	out, err := exec.Command("tmux", "-L", c.socket, "list-panes", "-t", "=deck_"+c.slug+":", "-F", "#{pane_pid} #{pane_dead} #{pane_start_command}").Output()
	if err != nil {
		return ""
	}
	return string(out)
}

func (c *lostClient) unchanged(step string, row store.Session, pane string) {
	c.t.Helper()
	if after := c.row(); !reflect.DeepEqual(after, row) {
		c.t.Fatalf("%s changed the row:\n%+v\nwas\n%+v", step, after, row)
	}
	if after := c.pane(); after != pane {
		c.t.Fatalf("%s changed the pane: %q, was %q", step, after, pane)
	}
}

func (c *lostClient) wantBlank() {
	c.t.Helper()
	if pane := c.pane(); !strings.Contains(pane, "--session-id") || strings.Contains(pane, "--resume") {
		c.t.Fatalf("pane = %q, want a blank start of the same id", pane)
	}
}

// R543 line 1: `R` asks before anything happens; any answer but `y` leaves
// the live pane running and the row unchanged, and `y` starts it blank.
func TestRestartOfALostConversationAsksAndOnlyYStartsIt(t *testing.T) {
	for _, agentName := range []string{"claude", "qwen"} {
		t.Run(agentName, func(t *testing.T) {
			c := newLostClient(t, agentName)
			for _, answer := range []string{"n", "esc", "enter", "Y", "q"} {
				c.ask("R")
				row, pane := c.row(), c.pane()
				if pane == "" {
					t.Fatal("no live pane to leave running")
				}
				if cmd := c.key(answer); cmd != nil || c.m.lostAsk != nil {
					t.Fatalf("%q: command %v, question still open %v", answer, cmd != nil, c.m.lostAsk != nil)
				}
				c.unchanged(answer, row, pane)
			}
			before := c.pane()
			c.ask("R")
			c.yes()
			if c.pane() == before {
				t.Fatal("y killed no pane")
			}
			c.wantBlank()
		})
	}
}

// R543 line 1: `r` asks, and only `y` starts the blank conversation.
func TestResumeOfALostConversationAsksAndOnlyYStartsIt(t *testing.T) {
	for _, agentName := range []string{"claude", "qwen"} {
		t.Run(agentName, func(t *testing.T) {
			c := newLostClient(t, agentName)
			if err := exec.Command("tmux", "-L", c.socket, "kill-session", "-t", "=deck_"+c.slug).Run(); err != nil {
				t.Fatal(err)
			}
			if err := c.db.UpdateSessionStatus(context.Background(), store.StatusUpdateInput{SessionID: c.id, Status: "stopped", Source: "tmux", At: c.row().StatusAt + 1, EventKind: "tmux.missing"}); err != nil {
				t.Fatal(err)
			}
			c.reload()
			c.ask("r")
			row := c.row()
			if cmd := c.key("n"); cmd != nil {
				t.Fatal("n issued a command")
			}
			c.unchanged("n", row, "")
			c.ask("r")
			c.yes()
			c.wantBlank()
		})
	}
}

// R543: while another layer has the keyboard the question is not put over it,
// so none of its keys can answer it.
func TestLostRefusalIsOnlyReportedWhileAnotherLayerHasTheKeyboard(t *testing.T) {
	m := Model{filtering: true}
	next, _ := m.Update(sessionResumed{err: &service.ConversationLostError{Session: "gone"}})
	got := next.(Model)
	if got.lostAsk != nil || !strings.Contains(got.attachError, "no longer has this conversation") {
		t.Fatalf("question %v, error %q; want the refusal reported only", got.lostAsk != nil, got.attachError)
	}
}
