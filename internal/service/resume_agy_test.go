package service

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/audit"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/testexec"
)

const (
	agyOldID = "7c1e5a90-2b3d-4c8f-9a16-4e2d8b7f0c13"
	agyNewID = "0d9f4b21-6a7e-4c35-8f02-9b5c1d3e7a48"
	agyUnset = "<unset>"
)

// agyLaunch is a test service whose "agy" writes the conversation id and the
// update switch its own process sees to dump, and exits 1 at once when the
// exit marker exists.
type agyLaunch struct {
	svc                    Service
	db                     *store.Store
	logger                 *audit.Logger
	home, dump, exitMarker string
}

// agyPlain is the argv of a plain launch of the rows these tests create, up to
// the instrumentation (see agyLaunch.plain).
var agyPlain = []string{"agy", "--settings", `{"agentMode":"","toolPermission":"request-review"}`, "--mode", "accept-edits", "--model", "m1"}

func newAgyLaunch(t *testing.T, seed string, configEnv map[string]string) agyLaunch {
	t.Helper()
	dir := t.TempDir()
	l := agyLaunch{home: isolateAgentHome(t), dump: filepath.Join(dir, "env"), exitMarker: filepath.Join(dir, "exit")}
	script := "#!/bin/sh\nprintf 'conversation=%s update=%s' \"${DECK_SESSION_CONVERSATION_ID-" + agyUnset + "}\" \"${AGY_CLI_DISABLE_AUTO_UPDATE-" + agyUnset + "}\" > '" + l.dump + ".tmp'\n" +
		"mv '" + l.dump + ".tmp' '" + l.dump + "'\n[ -e '" + l.exitMarker + "' ] && exit 1\nexec sleep 60\n"
	bin := t.TempDir()
	if err := testexec.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	l.svc, l.db, l.logger, _ = newAgentTestService(t, configEnv, seed)
	l.svc.Agents.Register(agent.NewAgy())
	return l
}

// hooksArgv is what every launch's instrumentation appends to its argv.
func (l agyLaunch) hooksArgv() []string {
	return []string{"--add-dir", agent.AgyHooksDir(l.svc.DeckHome)}
}

// plain is the whole argv of a plain launch of the rows these tests create.
func (l agyLaunch) plain() []string {
	return slices.Concat(agyPlain, l.hooksArgv())
}

// unsetUpdateSwitch removes the switch from this process's environment, which
// the test's tmux server inherits, for the length of the test.
func unsetUpdateSwitch(t *testing.T) {
	t.Helper()
	t.Setenv("AGY_CLI_DISABLE_AUTO_UPDATE", "")
	if err := os.Unsetenv("AGY_CLI_DISABLE_AUTO_UPDATE"); err != nil {
		t.Fatal(err)
	}
}

// pane is what the pane's own process saw, once it has written it.
func (l agyLaunch) pane(t *testing.T) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		content, err := os.ReadFile(l.dump)
		if err == nil {
			if err := os.Remove(l.dump); err != nil {
				t.Fatal(err)
			}
			return string(content)
		}
		if time.Now().After(deadline) {
			t.Fatalf("the fake agy never reported its environment: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (l agyLaunch) create(t *testing.T, env map[string]string) store.Session {
	t.Helper()
	created, err := l.svc.CreateAgent(context.Background(), AgentCreateInput{
		Name: "agy one", CWD: t.TempDir(), Agent: "agy", PermissionProfile: "edits",
		LaunchArgs: []string{"--model", "m1"}, Env: env,
	})
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}
	l.pane(t)
	return created
}

// deliver stores id on the row, as the hook of a first prompt does.
func (l agyLaunch) deliver(t *testing.T, sessionID, id string) {
	t.Helper()
	if err := l.db.SetConversationID(context.Background(), sessionID, id, "hook", l.svc.Clock.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
}

// saveTranscript writes the file Antigravity keeps for a conversation it has.
func (l agyLaunch) saveTranscript(t *testing.T, id string) {
	t.Helper()
	dir := filepath.Join(l.home, ".gemini", "antigravity-cli", "brain", id, ".system_generated", "logs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "transcript_full.jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// relaunch resumes the row and returns it as stored, with the launch's argv.
func (l agyLaunch) relaunch(t *testing.T, sessionID string) (store.Session, []string) {
	t.Helper()
	_, before := lastLaunchArgv(t, l.logger.Path())
	session, outcome, err := l.svc.Resume(context.Background(), sessionID)
	if err != nil || outcome != ResumeStarted || session.Status != "starting" {
		t.Fatalf("resume = %v, %v, status %q; want a started relaunch", outcome, err, session.Status)
	}
	row, err := l.db.GetSession(context.Background(), sessionID)
	if err != nil {
		t.Fatal(err)
	}
	argv, after := lastLaunchArgv(t, l.logger.Path())
	if after != before+1 {
		t.Fatalf("launch records went from %d to %d, want one more", before, after)
	}
	if session.ConversationID != row.ConversationID && row.ConversationID != agyNewID {
		t.Fatalf("returned id %q, stored %q", session.ConversationID, row.ConversationID)
	}
	return row, argv
}

// R493: an ended agy row that never got a conversation id is relaunched by a
// plain launch, from `stopped` and from `error` alike.
func TestResumeLaunchesAnIDlessAgyRowPlainly(t *testing.T) {
	for _, status := range []string{"stopped", "error"} {
		t.Run(status, func(t *testing.T) {
			l := newAgyLaunch(t, "idless-agy-"+status, nil)
			created := l.create(t, nil)
			endSession(t, l.svc, l.db, created, status)

			row, argv := l.relaunch(t, created.ID)
			if !slices.Equal(argv, l.plain()) {
				t.Fatalf("argv = %q, want %q", argv, l.plain())
			}
			if row.ConversationID != "" || len(sessionNotes(t, l.svc, created.ID)) != 0 {
				t.Fatalf("id %q, notes %q; want neither", row.ConversationID, sessionNotes(t, l.svc, created.ID))
			}
		})
	}
}

// A conversation whose transcript exists, or whose location cannot be worked
// out, is resumed by its id.
func TestResumeNamesTheAgyConversation(t *testing.T) {
	for name, tc := range map[string]struct {
		env   map[string]string
		saved bool
	}{
		"the transcript exists":     {saved: true},
		"the location is not known": {env: map[string]string{"HOME": "relative/home"}},
	} {
		t.Run(name, func(t *testing.T) {
			l := newAgyLaunch(t, "resume-agy-"+name, nil)
			created := l.create(t, tc.env)
			l.deliver(t, created.ID, agyOldID)
			if tc.saved {
				l.saveTranscript(t, agyOldID)
			}
			endSession(t, l.svc, l.db, created, "stopped")

			row, argv := l.relaunch(t, created.ID)
			resumed := slices.Concat([]string{"agy", "--conversation=" + agyOldID}, l.plain()[1:])
			if !slices.Equal(argv, resumed) {
				t.Fatalf("argv = %q, want %q", argv, resumed)
			}
			if pane := l.pane(t); !strings.HasPrefix(pane, "conversation="+agyOldID+" ") {
				t.Fatalf("pane saw %q, want conversation %s", pane, agyOldID)
			}
			if row.ConversationID != agyOldID || len(sessionNotes(t, l.svc, created.ID)) != 0 {
				t.Fatalf("id %q, notes %q; want the id kept and no note", row.ConversationID, sessionNotes(t, l.svc, created.ID))
			}
		})
	}
}

// R493: the CLI would open an empty conversation under an unknown id without a
// word, so a conversation whose transcript is missing is not named. The
// relaunch is plain, says so, exports no conversation id, and the row forgets
// the old one, also when the new launch exits before its first prompt.
func TestResumeDoesNotNameAMissingAgyConversation(t *testing.T) {
	for name, exits := range map[string]bool{"the launch stays up": false, "the launch exits before its first prompt": true} {
		t.Run(name, func(t *testing.T) {
			l := newAgyLaunch(t, "lost-agy-"+name, nil)
			created := l.create(t, nil)
			l.deliver(t, created.ID, agyOldID)
			endSession(t, l.svc, l.db, created, "stopped")
			if exits {
				if err := os.WriteFile(l.exitMarker, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}

			row, argv := l.relaunch(t, created.ID)
			if !slices.Equal(argv, l.plain()) {
				t.Fatalf("argv = %q, want %q", argv, l.plain())
			}
			if pane := l.pane(t); !strings.HasPrefix(pane, "conversation= ") {
				t.Fatalf("pane saw %q, want an empty DECK_SESSION_CONVERSATION_ID", pane)
			}
			if row.ConversationID != "" {
				t.Fatalf("row still holds conversation id %q", row.ConversationID)
			}
			notes := sessionNotes(t, l.svc, created.ID)
			if len(notes) != 1 || !strings.Contains(notes[0], agyOldID+" was not found") {
				t.Fatalf("notes = %q, want one saying the old conversation was not found", notes)
			}
			if !exits {
				return
			}

			l.awaitEnd(t, row)
			if err := os.Remove(l.exitMarker); err != nil {
				t.Fatal(err)
			}
			again, argv := l.relaunch(t, created.ID)
			if !slices.Equal(argv, l.plain()) || again.ConversationID != "" {
				t.Fatalf("second relaunch: argv %q, id %q; want a plain launch and no id", argv, again.ConversationID)
			}
		})
	}
}

// awaitEnd waits for the row's process to be gone and lets reconcile record it.
func (l agyLaunch) awaitEnd(t *testing.T, session store.Session) {
	t.Helper()
	ctx := context.Background()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if err := l.svc.Reconcile(ctx); err != nil {
			t.Fatal(err)
		}
		row, err := l.db.GetSession(ctx, session.ID)
		if err != nil {
			t.Fatal(err)
		}
		if row.Status == "error" || row.Status == "stopped" {
			if row.ConversationID != "" {
				t.Fatalf("ended row holds conversation id %q", row.ConversationID)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the exited launch still reads %q", row.Status)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// hookedAgy is Antigravity with a hook that reports while the launch is under
// way: the launcher asks for the instrumentation before and after the pane.
type hookedAgy struct {
	agent.Agy
	report func()
}

func (a hookedAgy) Instrument(agent.LaunchInput) ([]string, map[string]string) {
	a.report()
	return nil, nil
}

// An id a hook of the new launch already delivered is kept.
func TestResumeKeepsTheAgyIDAHookDelivered(t *testing.T) {
	l := newAgyLaunch(t, "hooked-agy", nil)
	created := l.create(t, nil)
	l.deliver(t, created.ID, agyOldID)
	endSession(t, l.svc, l.db, created, "stopped")
	l.svc.Agents.Register(hookedAgy{report: func() { l.deliver(t, created.ID, agyNewID) }})

	row, argv := l.relaunch(t, created.ID)
	if !slices.Equal(argv, agyPlain) {
		t.Fatalf("argv = %q, want %q", argv, agyPlain)
	}
	if row.ConversationID != agyNewID {
		t.Fatalf("row holds conversation id %q, want the hook's %s", row.ConversationID, agyNewID)
	}
}

// R493: every launch and relaunch switches the CLI's self-update off, unless
// the session's environment already sets the switch.
func TestAgyLaunchesSwitchTheUpdateOffUnlessTheSessionSetsIt(t *testing.T) {
	own := map[string]string{"AGY_CLI_DISABLE_AUTO_UPDATE": "0"}
	for name, tc := range map[string]struct {
		sessionEnv, configEnv map[string]string
		inherited, want       string
	}{
		"not set":           {want: "1"},
		"set on session":    {sessionEnv: own, want: "0"},
		"set in config":     {configEnv: own, want: "0"},
		"inherited by tmux": {inherited: "0", want: "0"},
	} {
		t.Run(name, func(t *testing.T) {
			unsetUpdateSwitch(t)
			if tc.inherited != "" {
				t.Setenv("AGY_CLI_DISABLE_AUTO_UPDATE", tc.inherited)
			}
			l := newAgyLaunch(t, "update-agy-"+name, tc.configEnv)
			created, err := l.svc.CreateAgent(context.Background(), AgentCreateInput{
				Name: "agy one", CWD: t.TempDir(), Agent: "agy", PermissionProfile: "edits", Env: tc.sessionEnv,
			})
			if err != nil {
				t.Fatalf("create agent: %v", err)
			}
			if pane := l.pane(t); !strings.HasSuffix(pane, " update="+tc.want) {
				t.Fatalf("launch: pane saw %q, want update=%s", pane, tc.want)
			}
			l.deliver(t, created.ID, agyOldID)
			l.saveTranscript(t, agyOldID)
			endSession(t, l.svc, l.db, created, "stopped")
			l.relaunch(t, created.ID)
			if pane := l.pane(t); !strings.HasSuffix(pane, " update="+tc.want) {
				t.Fatalf("resume: pane saw %q, want update=%s", pane, tc.want)
			}
		})
	}
}
