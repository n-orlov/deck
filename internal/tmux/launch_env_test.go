package tmux

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/testexec"
)

// R526: the environment of a tmux server deck starts (SPEC §9.1). Every test
// here runs private servers; the guard in ci/tmux-guard.sh refuses any other.

// weirdValue holds what a line-based read of a server's environment loses.
const weirdValue = "first line\nsecond says \"hi\" for $HOME and `id` at \\ the end"

// privateClient is a Client on a socket of its own, killed with the test.
func privateClient(t *testing.T, label string) Client {
	t.Helper()
	socket := "priv-env-" + label + "-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() })
	return Client{Socket: socket}
}

// launchDump creates a session whose pane runs prelude and then writes its
// environment, and returns that environment.
func launchDump(t *testing.T, client Client, slug, prelude string, env map[string]string) map[string]string {
	t.Helper()
	dump := filepath.Join(t.TempDir(), slug+".env")
	script := prelude + `env -0 >"$1.tmp" && mv "$1.tmp" "$1"; sleep 600`
	if _, err := client.Create(context.Background(), Launch{Slug: slug, CWD: t.TempDir(),
		Command: []string{"/bin/sh", "-c", script, "sh", dump}, Env: env}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		raw, err := os.ReadFile(dump)
		if err == nil {
			return environMap(strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00"))
		}
		if time.Now().After(deadline) {
			t.Fatalf("the pane of %s never wrote its environment: %v", slug, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func environMap(environ []string) map[string]string {
	environment := map[string]string{}
	for _, entry := range environ {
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

func serverEnvironmentOf(t *testing.T, client Client) map[string]string {
	t.Helper()
	environment, err := client.globalEnvironment(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return environment
}

func requireNoPaneVariables(t *testing.T, where string, environment map[string]string) {
	t.Helper()
	for _, name := range paneVariables {
		if value, ok := environment[name]; ok {
			t.Errorf("%s holds the pane variable %s=%q", where, name, value)
		}
	}
}

func TestPaneVariablesAreTheClosedList(t *testing.T) {
	want := []string{"DECK_HOME", "DECK_PROFILE", "DECK_LAUNCH_GENERATION", "DECK_SESSION_ID", "DECK_SESSION_NAME",
		"DECK_SESSION_SLUG", "DECK_SESSION_CWD", "DECK_SESSION_AGENT", "DECK_SESSION_GROUP", "DECK_SESSION_PROFILE",
		"DECK_SESSION_CONVERSATION_ID", "DECK_SESSION_LAUNCH_KIND"}
	if !reflect.DeepEqual(paneVariables, want) {
		t.Fatalf("pane variables = %q, want the twelve %q", paneVariables, want)
	}
}

// A deck outside a pane (either of DECK_SESSION_ID and TMUX unset) starts the
// server with its own environment minus the pane variables.
func TestServerStartedOutsidePaneDropsPaneVariables(t *testing.T) {
	rows := []struct{ name, sessionID, tmux string }{
		// TMUX names no server: a deck that read it would refuse the launch.
		{name: "DECK_SESSION_ID unset", tmux: "/nonexistent/priv-env-none,1,0"},
		{name: "TMUX unset", sessionID: "a-session"},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			for _, name := range paneVariables {
				t.Setenv(name, "leftover-of-a-pane")
			}
			t.Setenv("DECK_SESSION_ID", row.sessionID)
			t.Setenv("TMUX", row.tmux)
			if row.sessionID == "" {
				_ = os.Unsetenv("DECK_SESSION_ID")
			}
			if row.tmux == "" {
				_ = os.Unsetenv("TMUX")
			}
			t.Setenv("CALLER_VALUE", weirdValue)
			t.Setenv("DECK_CLOCK", "2025-01-02T03:04:05Z")
			want := environMap(os.Environ())
			for _, name := range paneVariables {
				delete(want, name)
			}

			client := privateClient(t, "outside")
			launchDump(t, client, "one", "", nil)

			got := serverEnvironmentOf(t, client)
			requireNoPaneVariables(t, "the server", got)
			// tmux itself sets PWD to the directory it was started in, and the
			// bash tmux guard in front of it sets SHLVL.
			for _, name := range []string{"PWD", "SHLVL", "_"} {
				delete(got, name)
				delete(want, name)
			}
			if names := differingNames(got, want); len(names) != 0 {
				t.Errorf("the server's environment differs from the caller's minus the pane variables in %q", names)
			}
		})
	}
}

// socketDirectory is a directory for TMUX_TMPDIR short enough for a socket.
func socketDirectory(t *testing.T) string {
	t.Helper()
	directory, err := os.MkdirTemp("/tmp", "dk-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(directory) })
	return directory
}

// A deck inside a pane of another profile starts a server with the first
// server's environment: nothing that profile, its pre_launch or its agent
// added comes with it, and a value no line-based read can carry does. That
// holds for a TMUX_TMPDIR of the profile's too, which places the new server's
// socket for the launching deck but is not the server's.
func TestServerStartedFromPaneOfOtherProfileIsClean(t *testing.T) {
	for _, row := range []struct {
		name                 string
		serverHas, paneHasIt bool
	}{
		{name: "no TMUX_TMPDIR of the pane's own", serverHas: true},
		{name: "TMUX_TMPDIR of the first server and another in the pane", serverHas: true, paneHasIt: true},
		{name: "TMUX_TMPDIR in the pane alone", paneHasIt: true},
	} {
		t.Run(row.name, func(t *testing.T) { serverFromPaneIsClean(t, row.serverHas, row.paneHasIt) })
	}
}

func serverFromPaneIsClean(t *testing.T, serverHasDirectory, paneHasDirectory bool) {
	serverDirectory := ""
	if serverHasDirectory {
		serverDirectory = socketDirectory(t)
	}
	t.Setenv("TMUX_TMPDIR", serverDirectory)
	if !serverHasDirectory {
		_ = os.Unsetenv("TMUX_TMPDIR")
	}
	first := privateClient(t, "first")
	paneEnv := map[string]string{"PROFILE_ONLY_KEY": "from-the-profile-env", "CLAUDECODE": "1"}
	if paneHasDirectory {
		paneEnv["TMUX_TMPDIR"] = socketDirectory(t)
	}
	for _, name := range paneVariables {
		paneEnv[name] = "of-the-first-pane"
	}
	pane := launchDump(t, first, "pane", "export PRE_LAUNCH_EXPORT=from-pre-launch; ", paneEnv)
	// Set after the pane started, so only the server holds it.
	if output, err := exec.Command("tmux", "-L", first.Socket, "set-environment", "-g", "FIRST_SERVER_VALUE", weirdValue).CombinedOutput(); err != nil {
		t.Fatalf("set-environment: %v: %s", err, output)
	}
	for _, name := range []string{"PRE_LAUNCH_EXPORT", "TMUX", "DECK_SESSION_ID"} {
		if pane[name] == "" {
			t.Fatalf("the first pane does not look like a pane: it has no %s", name)
		}
	}
	for name, value := range pane {
		t.Setenv(name, value)
	}

	second := privateClient(t, "second")
	got := launchDump(t, second, "clean", "", nil)
	// The launching deck reaches the server it started, by its name.
	server := serverEnvironmentOf(t, second)
	launchDump(t, second, "next", "", nil)
	if sessions, err := second.List(context.Background()); err != nil || len(sessions) != 2 {
		t.Errorf("the launching deck lists %d sessions (%v), want its 2", len(sessions), err)
	}

	for where, environment := range map[string]map[string]string{"the new server": server, "a pane of the new server": got} {
		requireNoPaneVariables(t, where, environment)
		for _, name := range []string{"PROFILE_ONLY_KEY", "CLAUDECODE", "PRE_LAUNCH_EXPORT"} {
			if value, ok := environment[name]; ok {
				t.Errorf("%s holds %s=%q of the first pane", where, name, value)
			}
		}
		if value, ok := environment["TMUX_TMPDIR"]; value != serverDirectory || ok != serverHasDirectory {
			t.Errorf("%s holds TMUX_TMPDIR=%q (present %v), want the first server's %q", where, value, ok, serverDirectory)
		}
		if environment["FIRST_SERVER_VALUE"] != weirdValue {
			t.Errorf("%s holds FIRST_SERVER_VALUE=%q, want %q byte for byte", where, environment["FIRST_SERVER_VALUE"], weirdValue)
		}
	}
}

// Every byte a value can hold reads back as it was set, whichever of the two
// escape styles this tmux release prints.
func TestGlobalEnvironmentReadsEveryByteBack(t *testing.T) {
	var every strings.Builder
	for b := 1; b < 256; b++ {
		every.WriteByte(byte(b))
	}
	value := every.String() + "é✓ $HOME ${x} $1 \\n \\001 \"; export EVERY_BYTE;\n"
	client := privateClient(t, "bytes")
	t.Setenv("EVERY_BYTE", value)
	t.Setenv("EMPTY_VALUE", "")
	t.Setenv("LC_ALL", "C")
	launchDump(t, client, "bytes", "", nil)
	for _, args := range [][]string{{"-r", "MARKED_UNSET"}, {"AFTER_UNSET", "kept"}} {
		if output, err := exec.Command("tmux", append([]string{"-L", client.Socket, "set-environment", "-g"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("set-environment %v: %v: %s", args, err, output)
		}
	}

	got := serverEnvironmentOf(t, client)

	if got["EVERY_BYTE"] != value {
		t.Errorf("EVERY_BYTE = %q, want %q", got["EVERY_BYTE"], value)
	}
	if empty, ok := got["EMPTY_VALUE"]; !ok || empty != "" {
		t.Errorf("EMPTY_VALUE = %q, present %v", empty, ok)
	}
	if _, ok := got["MARKED_UNSET"]; ok || got["AFTER_UNSET"] != "kept" {
		t.Errorf("MARKED_UNSET present %v, AFTER_UNSET = %q", ok, got["AFTER_UNSET"])
	}
}

func TestParseShellEnvironmentRefusesWhatItCannotRead(t *testing.T) {
	for _, output := range []string{
		"noise\n",
		`A="unterminated`,
		`A="a trailing backslash\`,
		`A="\q"; export A;` + "\n",
		`A="\9999"; export A;` + "\n",
		`A="v"; export B;` + "\n",
	} {
		if environment, err := parseShellEnvironment(output); err == nil {
			t.Errorf("parseShellEnvironment(%q) = %q, want an error", output, environment)
		}
	}
	got, err := parseShellEnvironment("unset A;\nB=\"\\n\\t\"; export B;\n")
	if err != nil || !reflect.DeepEqual(got, map[string]string{"B": "\n\t"}) {
		t.Errorf("parseShellEnvironment = %q, %v", got, err)
	}
}

// R526: a launch on a running server removes the pane variables from its
// global environment, removes nothing else, touches no running session and
// does not read the server that TMUX names.
func TestRunningServerLosesPaneVariablesAtLaunch(t *testing.T) {
	first := privateClient(t, "named")
	launchDump(t, first, "named", "", nil)
	firstPath, err := exec.Command("tmux", "-L", first.Socket, "display-message", "-p", "#{socket_path}").Output()
	if err != nil {
		t.Fatal(err)
	}

	running := privateClient(t, "running")
	leftover := exec.Command("tmux", "-L", running.Socket, "new-session", "-d", "-s", "deck_old", "sleep 600")
	leftover.Env = append(os.Environ(), "UNRELATED_KEY=kept")
	for _, name := range paneVariables {
		leftover.Env = append(leftover.Env, name+"=left-over")
	}
	if output, err := leftover.CombinedOutput(); err != nil {
		t.Fatalf("start the running server: %v: %s", err, output)
	}
	if output, err := exec.Command("tmux", "-L", running.Socket, "set-environment", "-t", "deck_old", "DECK_SESSION_ID", "old-row").CombinedOutput(); err != nil {
		t.Fatalf("set-environment: %v: %s", err, output)
	}
	oldSession := func() string {
		t.Helper()
		var facts []byte
		for _, args := range [][]string{{"list-panes", "-t", "deck_old", "-F", "#{pane_id} #{pane_pid} #{pane_dead}"}, {"show-environment", "-t", "deck_old"}} {
			output, err := exec.Command("tmux", append([]string{"-L", running.Socket}, args...)...).CombinedOutput()
			if err != nil {
				t.Fatalf("%v: %v: %s", args, err, output)
			}
			facts = append(facts, output...)
		}
		return string(facts)
	}
	before := oldSession()

	invocations := filepath.Join(t.TempDir(), "invocations")
	realTMux, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(t.TempDir(), "tmux")
	if err := testexec.WriteFile(wrapper, []byte("#!/bin/sh\necho \"$1 $2 $3\" >>'"+invocations+"'\nexec '"+realTMux+"' \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DECK_SESSION_ID", "calling-pane")
	t.Setenv("TMUX", strings.TrimSpace(string(firstPath))+",1,0")
	running.Binary = wrapper
	launchDump(t, running, "new", "", nil)

	got := serverEnvironmentOf(t, running)
	requireNoPaneVariables(t, "the running server", got)
	if got["UNRELATED_KEY"] != "kept" {
		t.Errorf("UNRELATED_KEY = %q, want it kept", got["UNRELATED_KEY"])
	}
	if after := oldSession(); after != before {
		t.Errorf("the running session changed:\nbefore %s\nafter  %s", before, after)
	}
	raw, err := os.ReadFile(invocations)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if slices.ContainsFunc(lines, func(line string) bool { return !strings.HasPrefix(line, "-L "+running.Socket+" ") }) {
		t.Errorf("a launch on a running server reached another server: %q", lines)
	}
}
