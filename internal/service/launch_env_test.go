package service

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/testexec"
	"github.com/n-orlov/deck/internal/tmux"
)

// R526 (SPEC §9.1): which environment a launch gives the server it starts, and
// which one its lookups answer from.

// paneVariableNames is the PRD's closed list, spelled out here so that the
// service's launches are checked against it and not against the code's own.
var paneVariableNames = []string{
	"DECK_HOME", "DECK_PROFILE", "DECK_LAUNCH_GENERATION",
	"DECK_SESSION_ID", "DECK_SESSION_NAME", "DECK_SESSION_SLUG", "DECK_SESSION_CWD",
	"DECK_SESSION_AGENT", "DECK_SESSION_GROUP", "DECK_SESSION_PROFILE",
	"DECK_SESSION_CONVERSATION_ID", "DECK_SESSION_LAUNCH_KIND",
}

// startOtherServer starts a private server whose environment is exactly env
// (with the test's TMUX_TMPDIR) and returns its socket name and path.
func startOtherServer(t *testing.T, env ...string) (name, path string) {
	t.Helper()
	name = "priv-first-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if directory, ok := os.LookupEnv("TMUX_TMPDIR"); ok {
		env = append(env, "TMUX_TMPDIR="+directory)
	}
	cmd := exec.Command("tmux", "-L", name, "new-session", "-d", "sleep 600")
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH")}, env...)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("start the other server: %v: %s", err, output)
	}
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", name, "kill-server").Run() })
	output, err := exec.Command("tmux", "-L", name, "display-message", "-p", "#{socket_path}").Output()
	if err != nil {
		t.Fatal(err)
	}
	return name, strings.TrimSpace(string(output))
}

// enterPane gives this process what marks a deck running in a pane of the
// server at socketPath.
func enterPane(t *testing.T, socketPath string) {
	t.Helper()
	t.Setenv("DECK_SESSION_ID", "calling-pane")
	t.Setenv("TMUX", socketPath+",1,0")
}

// leavePane clears the two, whatever the test runner's own environment holds.
func leavePane(t *testing.T) {
	t.Helper()
	for _, name := range []string{"DECK_SESSION_ID", "TMUX"} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
}

func killServer(t *testing.T, socket string) {
	t.Helper()
	_ = exec.Command("tmux", "-L", socket, "kill-server").Run()
	deadline := time.Now().Add(5 * time.Second)
	for (tmux.Client{Socket: socket}).ServerRunning(context.Background()) {
		if time.Now().After(deadline) {
			t.Fatalf("the server on %s did not stop", socket)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// recordingTMux is a tmux binary that writes down the process environment of
// start-server and new-session and then runs the real one.
func recordingTMux(t *testing.T) (binary, records string) {
	t.Helper()
	realTMux, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	records = t.TempDir()
	binary = filepath.Join(t.TempDir(), "tmux")
	script := "#!/bin/sh\ncase \"$3\" in start-server|new-session) /bin/cat /proc/$$/environ >'" + records + "'/\"$3\" ;; esac\nexec '" + realTMux + "' \"$@\"\n"
	if err := testexec.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return binary, records
}

func recordedEnvironment(t *testing.T, records, command string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(records, command))
	if err != nil {
		t.Fatalf("no %s was run: %v", command, err)
	}
	return entriesMap(strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00"))
}

func entriesMap(entries []string) map[string]string {
	environment := map[string]string{}
	for _, entry := range entries {
		if name, value, ok := strings.Cut(entry, "="); ok {
			environment[name] = value
		}
	}
	return environment
}

// differingNames names the variables got and want do not agree on. A failure
// prints the names alone: the values come from the shell that runs the tests
// and may hold a secret.
func differingNames(got, want map[string]string) []string {
	var names []string
	for name, value := range got {
		if wanted, ok := want[name]; !ok || wanted != value {
			names = append(names, name)
		}
	}
	for name := range want {
		if _, ok := got[name]; !ok {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// The two launch commands that can start a server, start-server and
// new-session, carry one environment: the caller's minus the pane variables
// outside a pane, the other server's minus them inside one.
func TestLaunchCommandsShareServerEnvironment(t *testing.T) {
	launches := []struct {
		name string
		// prepare makes what the launch needs and returns the launch.
		prepare func(t *testing.T, service Service, db *store.Store, socket string) func(Service) error
	}{
		{"agent create", func(t *testing.T, _ Service, _ *store.Store, _ string) func(Service) error {
			return func(service Service) error {
				_, err := service.CreateAgent(context.Background(), AgentCreateInput{Name: "one", CWD: t.TempDir(), Agent: "claude", PermissionProfile: "safe"})
				return err
			}
		}},
		{"shell create", func(t *testing.T, _ Service, _ *store.Store, _ string) func(Service) error {
			return func(service Service) error {
				_, err := service.CreateShell(context.Background(), ShellCreateInput{Name: "one", CWD: t.TempDir()})
				return err
			}
		}},
		{"resume", func(t *testing.T, service Service, db *store.Store, socket string) func(Service) error {
			created, err := service.CreateShell(context.Background(), ShellCreateInput{Name: "one", CWD: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			killServer(t, socket)
			stopSession(t, db, created.ID)
			return func(service Service) error {
				_, outcome, err := service.Resume(context.Background(), created.ID)
				if err == nil && outcome != ResumeStarted {
					err = errors.New("the resume did not start")
				}
				return err
			}
		}},
	}
	for _, inPane := range []bool{false, true} {
		for _, launch := range launches {
			name := "outside a pane, " + launch.name
			if inPane {
				name = "inside a pane, " + launch.name
			}
			t.Run(name, func(t *testing.T) {
				isolateAgentHome(t)
				leavePane(t)
				stubExecutableOnPath(t, "claude")
				service, db, _, socket := newAgentTestService(t, nil, "shared-env")
				service.Shell = "/bin/sh"
				run := launch.prepare(t, service, db, socket)

				for _, variable := range paneVariableNames {
					t.Setenv(variable, "of-the-calling-pane")
				}
				leavePane(t)
				t.Setenv("CALLER_ONLY", "of-the-caller")
				t.Setenv("DECK_TMUX_SOCKET", "priv-launcher-own")
				var want map[string]string
				if inPane {
					first, path := startOtherServer(t, "HOME="+os.Getenv("HOME"), "FIRST_ONLY=of-the-first-server",
						"DECK_HOME=left-over", "DECK_SESSION_ID=left-over", "DECK_TMUX_SOCKET=priv-first-own")
					shown, err := exec.Command("tmux", "-L", first, "show-environment", "-g").Output()
					if err != nil {
						t.Fatal(err)
					}
					want = entriesMap(strings.Split(strings.TrimRight(string(shown), "\n"), "\n"))
					enterPane(t, path)
					// The profile of the calling pane may set TMUX_TMPDIR too.
					directory, err := os.MkdirTemp("/tmp", "dk-")
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { _ = os.RemoveAll(directory) })
					t.Setenv("TMUX_TMPDIR", directory)
					t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() })
				} else {
					want = entriesMap(os.Environ())
				}
				for _, variable := range paneVariableNames {
					delete(want, variable)
				}
				want["DECK_TMUX_SOCKET"] = "priv-launcher-own"
				binary, records := recordingTMux(t)
				service.TMux.Binary = binary

				if err := run(service); err != nil {
					t.Fatal(err)
				}

				start := recordedEnvironment(t, records, "start-server")
				session := recordedEnvironment(t, records, "new-session")
				if names := differingNames(start, session); len(names) != 0 {
					t.Errorf("start-server and new-session carry different environments: they differ in %q", names)
				}
				if names := differingNames(start, want); len(names) != 0 {
					t.Errorf("start-server's environment is not the wanted one: it differs in %q", names)
				}
			})
		}
	}
}

// A deck in a pane whose own server cannot be read refuses to start a server,
// with one line that prints no value.
func TestLaunchRefusedWhenPaneServerIsUnreadable(t *testing.T) {
	isolateAgentHome(t)
	gone := filepath.Join(t.TempDir(), "priv-gone-socket")
	enterPane(t, gone)
	t.Setenv("A_CALLER_SECRET", "value-that-must-not-print")
	service, db, _, socket := newAgentTestService(t, nil, "unreadable")
	service.Shell = "/bin/sh"
	binary, records := recordingTMux(t)
	service.TMux.Binary = binary

	session, err := service.CreateShell(context.Background(), ShellCreateInput{Name: "one", CWD: t.TempDir()})

	if !errors.Is(err, tmux.ErrPaneServerUnreadable) {
		t.Fatalf("create = %v, want ErrPaneServerUnreadable", err)
	}
	row, getErr := db.GetSession(context.Background(), session.ID)
	if getErr != nil {
		t.Fatal(getErr)
	}
	if row.Status != "error" {
		t.Errorf("row status = %q, want error", row.Status)
	}
	for where, line := range map[string]string{"the error": err.Error(), "the row's reason": row.StatusReason} {
		if !strings.Contains(line, "cannot read the environment of the tmux server") || strings.Contains(line, "\n") {
			t.Errorf("%s = %q, want one line saying the server cannot be read", where, line)
		}
		for _, value := range []string{gone, "value-that-must-not-print", "calling-pane"} {
			if strings.Contains(line, value) {
				t.Errorf("%s prints %q: %q", where, value, line)
			}
		}
	}
	for _, command := range []string{"start-server", "new-session"} {
		if _, err := os.Stat(filepath.Join(records, command)); !os.IsNotExist(err) {
			t.Errorf("%s was run (%v)", command, err)
		}
	}
	if (tmux.Client{Socket: socket}).ServerRunning(context.Background()) {
		t.Error("a server was started")
	}
}

// Inside a pane, paneEnv and resolveTranscriptKey answer from the environment
// the server has or will get, never from the pane's own.
func TestLaunchLookupsUseServerEnvironment(t *testing.T) {
	const key = "LOOKED_UP_KEY"
	rows := []struct {
		name            string
		running, inBoth bool
		want            string
	}{
		{name: "no server yet, key in the environment it will get", inBoth: true, want: "of-the-first-server"},
		{name: "no server yet, key only in the pane's own"},
		{name: "running server, key in its environment", running: true, inBoth: true, want: "of-the-running-server"},
		{name: "running server, key only in the pane's own", running: true},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			var firstEnv []string
			if row.inBoth && !row.running {
				firstEnv = append(firstEnv, key+"=of-the-first-server")
			}
			_, path := startOtherServer(t, firstEnv...)
			service, _, _, socket := newAgentTestService(t, nil, "lookups")
			if row.running {
				var env []string
				if row.inBoth {
					env = append(env, key+"=of-the-running-server")
				}
				cmd := exec.Command("tmux", "-L", socket, "new-session", "-d", "sleep 600")
				cmd.Env = append([]string{"PATH=" + os.Getenv("PATH")}, env...)
				if directory, ok := os.LookupEnv("TMUX_TMPDIR"); ok {
					cmd.Env = append(cmd.Env, "TMUX_TMPDIR="+directory)
				}
				if output, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("start the running server: %v: %s", err, output)
				}
			}
			enterPane(t, path)
			t.Setenv(key, "of-the-calling-pane")

			value, ok := service.paneEnv(nil)(key)
			if value != row.want || ok != (row.want != "") {
				t.Errorf("paneEnv = %q, %v; want %q", value, ok, row.want)
			}
			if got := service.resolveTranscriptKey(key, store.Session{}); got != row.want {
				t.Errorf("resolveTranscriptKey = %q, want %q", got, row.want)
			}
			// The launch's own layers still come first.
			if value, _ := service.paneEnv(map[string]string{key: "of-the-launch"})(key); value != "of-the-launch" {
				t.Errorf("paneEnv over the launch env = %q", value)
			}
			if got := service.resolveTranscriptKey(key, store.Session{Env: map[string]string{key: "of-the-session"}}); got != "of-the-session" {
				t.Errorf("resolveTranscriptKey over the session env = %q", got)
			}
		})
	}
}

// CLAUDE_CONFIG_DIR set only in the calling pane does not reach the session,
// so a Claude session without a transcript is relaunched on its own id.
func TestResumeIgnoresConfigDirOfTheCallingPane(t *testing.T) {
	for _, running := range []bool{false, true} {
		name := "no server yet"
		if running {
			name = "running server"
		}
		t.Run(name, func(t *testing.T) {
			isolateAgentHome(t)
			leavePane(t)
			stubExecutableOnPath(t, "claude")
			service, db, logger, socket := newAgentTestService(t, nil, "config-dir")
			created, err := service.CreateAgent(context.Background(), AgentCreateInput{Name: "one", CWD: t.TempDir(), Agent: "claude", PermissionProfile: "safe"})
			if err != nil {
				t.Fatal(err)
			}
			if running {
				if err := service.TMux.Kill(context.Background(), created.Slug); err != nil {
					t.Fatal(err)
				}
				// The server the create started holds CLAUDE_CONFIG_DIR empty;
				// remove it, so that the running server lacks the key.
				if output, err := exec.Command("tmux", "-L", socket, "set-environment", "-gu", "CLAUDE_CONFIG_DIR").CombinedOutput(); err != nil {
					t.Fatalf("set-environment: %v: %s", err, output)
				}
			} else {
				killServer(t, socket)
			}
			stopSession(t, db, created.ID)
			_, path := startOtherServer(t, "HOME="+os.Getenv("HOME"))
			enterPane(t, path)
			t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())

			if _, outcome, err := service.Resume(context.Background(), created.ID); err != nil || outcome != ResumeStarted {
				t.Fatalf("resume = %v, %v", outcome, err)
			}

			var argv []string
			for _, record := range auditRecords(t, logger.Path()) {
				if record["event"] == "launch" {
					argv = jsonStrings(record["argv"])
				}
			}
			at := slices.Index(argv, "--session-id")
			if at < 0 || at+1 >= len(argv) || argv[at+1] != created.ConversationID || slices.Contains(argv, "--resume") {
				t.Errorf("relaunch argv = %q, want --session-id %s", argv, created.ConversationID)
			}
		})
	}
}
