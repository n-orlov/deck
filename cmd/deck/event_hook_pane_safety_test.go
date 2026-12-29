package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/n-orlov/deck/internal/audit"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/notify"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/testexec"
	"github.com/n-orlov/deck/internal/tmux"
	"github.com/n-orlov/deck/internal/tui"
)

// The R534 fixture: an isolated deck root, a private tmux server and the
// directory an agent works in, which is also the test's working directory as
// it is `deck _hook`'s.
type paneHookFixture struct {
	paths    config.Paths
	db       *store.Store
	client   tmux.Client
	agentDir string
}

func newPaneHookFixture(t *testing.T) paneHookFixture {
	t.Helper()
	path := os.Getenv("PATH")
	isolateDeckEnv(t)
	t.Setenv("PATH", path)
	t.Setenv("TMUX", "")
	socket := fmt.Sprintf("priv-ph-%d-%d", os.Getpid(), time.Now().UnixNano())
	t.Setenv("DECK_TMUX_SOCKET", socket)
	f := paneHookFixture{paths: defaultPathsFor(os.Getenv("DECK_HOME")), client: tmux.Client{Socket: socket}, agentDir: t.TempDir()}
	db, err := store.Open(f.paths)
	if err != nil {
		t.Fatal(err)
	}
	f.db = db
	t.Cleanup(func() { _ = db.Close() })
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() })
	t.Chdir(f.agentDir)
	return f
}

// session adds a running Claude session whose pane runs command.
func (f paneHookFixture) session(t *testing.T, id, conversation, command string, env map[string]string) store.Session {
	t.Helper()
	row, err := f.db.CreateSession(context.Background(), store.CreateSessionInput{
		ID: id, Name: id, CWD: f.agentDir, Agent: "claude", CapturedPath: "/bin",
		Status: "running", StatusSource: "hook", StatusAt: 1000, CreatedAt: 1000,
		ConversationID: conversation, Env: env,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.client.Create(context.Background(), tmux.Launch{Slug: row.Slug, CWD: f.agentDir,
		Command: []string{"/bin/sh", "-c", command}}); err != nil {
		t.Fatal(err)
	}
	return row
}

func (f paneHookFixture) writeConfig(t *testing.T, script string, events string) {
	t.Helper()
	content := fmt.Sprintf("event_hook = %q\nevent_hook_default = true\nevent_hook_events = [%s]\n", script, events)
	if err := os.WriteFile(f.paths.ConfigFile, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f paneHookFixture) status(t *testing.T, id string) string {
	t.Helper()
	row, err := f.db.GetSession(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return row.Status
}

func (f paneHookFixture) hookRun(t *testing.T, id string) store.EventHookRun {
	t.Helper()
	run, ok, err := f.db.LastEventHookResult(context.Background(), id)
	if err != nil || !ok {
		t.Fatalf("event hook result of %s: found %v, err %v", id, ok, err)
	}
	return run
}

// healthView is what the TUI draws over the loaded settings once it has read
// the sessions.
func (f paneHookFixture) healthView(t *testing.T, settings config.Settings) string {
	t.Helper()
	var model tea.Model = tui.New(f.db, settings, "")
	batch, ok := model.Init()().(tea.BatchMsg)
	if !ok {
		t.Fatal("the TUI's Init is not a batch")
	}
	model, _ = model.Update(tea.WindowSizeMsg{Width: 200, Height: 50})
	model, _ = model.Update(batch[0]()) // the sessions load comes first
	return model.View()
}

// SPEC §10.1 (R534): a relative event_hook path is never run, though the
// agent's directory holds an executable of that name. The config loads with
// its health warning and the status is recorded.
func TestRelativeEventHookIsNotRun(t *testing.T) {
	rows := []struct {
		name, wantStatus string
		// dispatch records one offered event of row-1.
		dispatch func(t *testing.T, f paneHookFixture, settings config.Settings, row store.Session)
		// wantError reads the not-started error the offer left.
		wantError func(t *testing.T, f paneHookFixture) string
	}{
		{
			name: "attached dispatch from _hook", wantStatus: "idle",
			dispatch: func(t *testing.T, _ paneHookFixture, _ config.Settings, _ store.Session) {
				requireQuietHook(t, `{"hook_event_name":"Stop","session_id":"conv-1"}`)
			},
			wantError: func(t *testing.T, f paneHookFixture) string { return f.hookRun(t, "row-1").Error },
		},
		{
			name: "detached dispatch from _hook", wantStatus: "stopped",
			dispatch: func(t *testing.T, _ paneHookFixture, _ config.Settings, _ store.Session) {
				requireQuietHook(t, `{"hook_event_name":"SessionEnd","session_id":"conv-1","reason":"logout"}`)
			},
			// A detached spawn records on the structured log only.
			wantError: func(t *testing.T, f paneHookFixture) string {
				raw, err := os.ReadFile(filepath.Join(f.paths.LogDir, "deck.jsonl"))
				if err != nil {
					t.Fatal(err)
				}
				for _, line := range strings.Split(string(raw), "\n") {
					if strings.Contains(line, `"event":"event_hook"`) && strings.Contains(line, `"detached":true`) {
						return line
					}
				}
				t.Fatalf("no detached event_hook line in %s", raw)
				return ""
			},
		},
		{
			name: "dispatch from the TUI's event hook", wantStatus: "stopped",
			dispatch: func(t *testing.T, f paneHookFixture, settings config.Settings, row store.Session) {
				logger, err := audit.New(settings.Paths, settings.Clock)
				if err != nil {
					t.Fatal(err)
				}
				live := service.NewLiveEventHook(settings, notify.Deck{}, os.Environ())
				sessions := service.Service{Store: f.db, TMux: f.client, Audit: logger, Clock: settings.Clock, EventHook: live.Dispatcher}
				if err := sessions.Kill(context.Background(), row); err != nil {
					t.Fatal(err)
				}
			},
			wantError: func(t *testing.T, f paneHookFixture) string { return f.hookRun(t, "row-1").Error },
		},
	}
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			f := newPaneHookFixture(t)
			ran := filepath.Join(t.TempDir(), "ran")
			if err := testexec.WriteFile(filepath.Join(f.agentDir, "hook.sh"), []byte(fmt.Sprintf("#!/bin/sh\necho ran >> %q\n", ran)), 0o755); err != nil {
				t.Fatal(err)
			}
			f.writeConfig(t, "./hook.sh", `"idle", "ended", "killed"`)
			row := f.session(t, "row-1", "conv-1", "sleep 600", nil)
			settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, "")
			if err != nil || settings.EventHook != "./hook.sh" {
				t.Fatalf("event_hook = %q, err %v, want the config to load as written", settings.EventHook, err)
			}
			if view := f.healthView(t, settings); !strings.Contains(view, "Event hook WARNING") || !strings.Contains(view, "relative") {
				t.Fatalf("the health warning is missing:\n%s", view)
			}

			tc.dispatch(t, f, settings, row)

			if got := f.status(t, "row-1"); got != tc.wantStatus {
				t.Errorf("status = %q, want %q recorded", got, tc.wantStatus)
			}
			// The not-started error proves no process was spawned, so there is
			// nothing left to wait for before looking at the marker.
			if got := tc.wantError(t, f); !strings.Contains(got, "script path is relative") {
				t.Errorf("recorded = %q, want the relative path refused", got)
			}
			if raw, err := os.ReadFile(ran); !os.IsNotExist(err) {
				t.Errorf("./hook.sh of the agent's directory ran: %q (%v)", raw, err)
			}
		})
	}
}

// requireQuietHook runs `deck _hook` on payload and requires success.
func requireQuietHook(t *testing.T, payload string) {
	t.Helper()
	if code, stdout, stderr := runCapture(t, payload, "_hook"); code != 0 || stdout != "" || stderr != "" {
		t.Fatalf("_hook exit = %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

// SPEC §10.1 (R534): a hook in session A's pane that records session B's death
// runs the script for B without a value of either session's env, a key both
// hold included.
func TestEventHookScrubsHookAndTargetSessionEnv(t *testing.T) {
	const (
		aSecret = "alpha-secret-5561"
		aShared = "alpha-shared-7782"
		bSecret = "bravo-secret-9903"
		bShared = "bravo-shared-1124"
	)
	values := []string{aSecret, aShared, bSecret, bShared}
	f := newPaneHookFixture(t)
	out := t.TempDir()
	script := filepath.Join(out, "hook.sh")
	// The script prints every value itself, so its captured output is redacted
	// by deck or carries them.
	body := fmt.Sprintf("#!/bin/sh\nPATH=/usr/bin:/bin\nenv > %q\ncat > %q\necho 'printed: %s'\n",
		filepath.Join(out, "env"), filepath.Join(out, "stdin"), strings.Join(values, " "))
	if err := testexec.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	f.writeConfig(t, script, `"error"`)
	f.session(t, "row-a", "conv-a", "sleep 600", map[string]string{"A_TOKEN": aSecret, "SHARED_KEY": aShared})
	// B's pane shows every value before it dies: the crash tail is the message.
	b := f.session(t, "row-b", "conv-b", "echo 'pane says "+strings.Join(values, " ")+"'; exit 9",
		map[string]string{"B_TOKEN": bSecret, "SHARED_KEY": bShared})
	waitForRetainedDeadPane(t, f.client, b.Slug)

	// The environment of a hook in A's pane, with values copied under names no
	// session holds.
	for name, value := range map[string]string{
		"DECK_SESSION_ID": "row-a", "A_TOKEN": aSecret, "SHARED_KEY": aShared,
		"A_TOKEN_COPY": aSecret, "A_SHARED_COPY": "prefix-" + aShared,
		"B_TOKEN_COPY": bSecret, "B_SHARED_COPY": bShared, "UNRELATED": "kept",
	} {
		t.Setenv(name, value)
	}
	requireQuietHook(t, `{"hook_event_name":"Stop","session_id":"conv-a"}`)

	if got := f.status(t, "row-b"); got != "error" {
		t.Fatalf("row-b status = %q, want its death recorded", got)
	}
	env, err := os.ReadFile(filepath.Join(out, "env"))
	if err != nil {
		t.Fatalf("the script did not run for row-b's death: %v", err)
	}
	payload, err := os.ReadFile(filepath.Join(out, "stdin"))
	if err != nil {
		t.Fatal(err)
	}
	run := f.hookRun(t, "row-b")
	// A failure never prints env, which holds what the test process inherited.
	for _, want := range []string{"DECK_SESSION_ID=row-b\n", "UNRELATED=kept\n", "pane says"} {
		if !strings.Contains(string(env), want) {
			t.Errorf("script env lacks %q", want)
		}
	}
	if !strings.Contains(string(payload), "pane says") || !strings.Contains(run.Output, "printed:") {
		t.Errorf("payload %q and stored output %q, want the pane's message and the script's line", payload, run.Output)
	}
	for place, text := range map[string]string{"environment": string(env), "payload": string(payload), "stored output": run.Output} {
		for _, value := range values {
			if strings.Contains(text, value) {
				t.Errorf("the script's %s carries %q", place, value)
			}
		}
	}
}
