package tmux

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/testexec"
)

// SPEC §9.1 (R526): a launch onto a server that is already running sends the
// server that TMUX names no command, also when both have the socket's name.

// startServerIn starts a server by name under directory as its TMUX_TMPDIR,
// killed with the test, and returns its socket's path.
func startServerIn(t *testing.T, socket, directory string, extra ...string) string {
	t.Helper()
	command := exec.Command("tmux", "-L", socket, "new-session", "-d", "-s", "deck_source", "sleep 600")
	command.Env = append(os.Environ(), append([]string{"TMUX_TMPDIR=" + directory}, extra...)...)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("start a server: %v: %s", err, output)
	}
	t.Setenv("TMUX_TMPDIR", directory)
	path, err := labelSocketPath(socket)
	if err != nil {
		t.Fatal(err)
	}
	killAtCleanup(t, path)
	return path
}

func killAtCleanup(t *testing.T, path string) {
	t.Helper()
	t.Cleanup(func() { _ = exec.Command("tmux", "-S", path, "kill-server").Run() })
}

// recordedTmux is a tmux that lists the server of every command it passes on.
func recordedTmux(t *testing.T) (binary string, servers func() []string) {
	t.Helper()
	guard, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(t.TempDir(), "record")
	binary = filepath.Join(t.TempDir(), "tmux")
	if err := testexec.WriteFile(binary, []byte("#!/bin/sh\necho \"$1 $2\" >>'"+record+"'\nexec '"+guard+"' \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return binary, func() []string {
		raw, err := os.ReadFile(record)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSpace(string(raw)), "\n")
	}
}

// inPaneOf makes this process look like a deck pane of the server at path,
// with directory as its TMUX_TMPDIR.
func inPaneOf(t *testing.T, path, directory string) {
	t.Helper()
	t.Setenv("TMUX", path+",1,0")
	t.Setenv("DECK_SESSION_ID", "source-session")
	t.Setenv("TMUX_TMPDIR", directory)
}

// inRealPaneOf is inPaneOf with the pid of the server in TMUX, as tmux sets it.
func inRealPaneOf(t *testing.T, path, directory string) {
	t.Helper()
	inPaneOf(t, path, directory)
	t.Setenv("TMUX", path+","+serverPID(t, path)+",0")
}

func serverPID(t *testing.T, path string) string {
	t.Helper()
	output, err := exec.Command("tmux", "-S", path, "display-message", "-p", "#{pid}").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(output))
}

func TestLaunchDoesNotReadSourceWhenDestinationIsAlreadyRunning(t *testing.T) {
	destinationDirectory, sourceDirectory := socketDirectory(t), socketDirectory(t)
	t.Setenv("TMUX_TMPDIR", destinationDirectory)
	destination := privateClient(t, "review-target")
	launchDump(t, destination, "existing", "", nil)
	sourcePath := startServerIn(t, destination.Socket, sourceDirectory)
	binary, servers := recordedTmux(t)
	inPaneOf(t, sourcePath, destinationDirectory)

	client := ClientFor(destination.Socket, false)
	client.Binary = binary
	launchDump(t, client, "new", "", nil)
	// The other commands of a launch leave the source server alone too.
	client.LaunchVariable(context.Background(), "HOME")
	if sessions, err := client.List(context.Background()); err != nil || len(sessions) != 2 {
		t.Errorf("the launching deck lists %d sessions (%v), want the destination's 2", len(sessions), err)
	}
	if got := servers(); slices.ContainsFunc(got, func(server string) bool { return server != "-L "+destination.Socket }) {
		t.Errorf("a launch on a running server sent commands elsewhere: %q", got)
	}
}

// A source server that never answers neither delays nor refuses a launch onto
// a running server.
func TestLaunchOnRunningServerIgnoresAStalledSource(t *testing.T) {
	destinationDirectory, sourceDirectory := socketDirectory(t), socketDirectory(t)
	t.Setenv("TMUX_TMPDIR", destinationDirectory)
	destination := privateClient(t, "target")
	launchDump(t, destination, "existing", "", nil)
	t.Setenv("TMUX_TMPDIR", sourceDirectory)
	sourcePath, err := labelSocketPath(destination.Socket)
	if err != nil {
		t.Fatal(err)
	}
	if err := prepareSocketDirectory(filepath.Dir(sourcePath)); err != nil {
		t.Fatal(err)
	}
	// It accepts into its backlog and says nothing.
	stalled, err := net.Listen("unix", sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stalled.Close() })
	inPaneOf(t, sourcePath, destinationDirectory)

	launchDump(t, ClientFor(destination.Socket, false), "new", "", nil)
}

// With no server where the name leads, a launch from a pane of a same-named
// server elsewhere starts one with that server's environment.
func TestLaunchThatStartsAServerReadsTheSameNamedSource(t *testing.T) {
	destinationDirectory, sourceDirectory := socketDirectory(t), socketDirectory(t)
	destination := privateClient(t, "target")
	sourcePath := startServerIn(t, destination.Socket, sourceDirectory, "SOURCE_ONLY_KEY=of-the-source")
	inPaneOf(t, sourcePath, destinationDirectory)
	t.Setenv("SOURCE_ONLY_KEY", "of-the-pane")

	client := ClientFor(destination.Socket, false)
	got := launchDump(t, client, "new", "", nil)
	byName, err := labelSocketPath(destination.Socket)
	if err != nil {
		t.Fatal(err)
	}
	killAtCleanup(t, byName)
	if got["SOURCE_ONLY_KEY"] != "of-the-source" {
		t.Errorf("SOURCE_ONLY_KEY in the new pane is not the source server's")
	}
}

// A server deck placed by path stays the one its panes use, for a launch as
// for a hook, while a same-named server answers where the name leads. A
// process in such a pane with a TMUX_TMPDIR of its own gets that place.
func TestPlacedServerKeepsItsPanesBesideASameNamedServer(t *testing.T) {
	for _, row := range []struct {
		name         string
		hasDirectory bool
	}{
		{name: "the first server has a TMUX_TMPDIR", hasDirectory: true},
		{name: "the first server has none"},
	} {
		t.Run(row.name, func(t *testing.T) { placedServerKeepsItsPanes(t, row.hasDirectory) })
	}
}

func placedServerKeepsItsPanes(t *testing.T, hasDirectory bool) {
	serverDirectory := ""
	if hasDirectory {
		serverDirectory = socketDirectory(t)
	}
	t.Setenv("TMUX_TMPDIR", serverDirectory)
	first := privateClient(t, "first")
	paneDirectory := socketDirectory(t)
	pane := launchDump(t, first, "pane", "", map[string]string{"DECK_SESSION_ID": "first-row", "TMUX_TMPDIR": paneDirectory})
	t.Setenv("DECK_SESSION_ID", pane["DECK_SESSION_ID"])
	t.Setenv("TMUX", pane["TMUX"])
	t.Setenv("TMUX_TMPDIR", paneDirectory)

	second := privateClient(t, "second")
	launchDump(t, second, "placed", "", nil)
	placedPath, err := labelSocketPath(second.Socket)
	if err != nil {
		t.Fatal(err)
	}
	killAtCleanup(t, placedPath)

	// A server of the same name, where the name leads in the placed one's panes.
	decoy := exec.Command("tmux", "-L", second.Socket, "new-session", "-d", "-s", "decoy", "sleep 600")
	decoy.Env = append(withoutVariables(os.Environ(), "TMUX_TMPDIR", "TMUX"), "TMUX_TMPDIR="+serverDirectory)
	if output, err := decoy.CombinedOutput(); err != nil {
		t.Fatalf("start the same-named server: %v: %s", err, output)
	}
	t.Setenv("TMUX_TMPDIR", serverDirectory)
	decoyPath, err := labelSocketPath(second.Socket)
	if err != nil {
		t.Fatal(err)
	}
	killAtCleanup(t, decoyPath)

	inPaneOf(t, placedPath, serverDirectory)
	client := ClientFor(second.Socket, false)
	launchDump(t, client, "next", "", nil)
	if got := sessionNames(t, client); !slices.Equal(got, []string{"deck_next", "deck_placed"}) {
		t.Errorf("a pane of the placed server reaches sessions %q", got)
	}

	ownDirectory := socketDirectory(t)
	ownPath := startServerIn(t, second.Socket, ownDirectory)
	binary, servers := recordedTmux(t)
	inPaneOf(t, placedPath, ownDirectory)
	own := ClientFor(second.Socket, false)
	own.Binary = binary
	if got := sessionNames(t, own); !slices.Equal(got, []string{"deck_source"}) {
		t.Errorf("a process with a TMUX_TMPDIR of its own reaches sessions %q, want those of %s", got, filepath.Base(ownPath))
	}
	if got := servers(); !slices.Equal(got, []string{"-L " + second.Socket}) {
		t.Errorf("commands of a process with a TMUX_TMPDIR of its own: %q", got)
	}
}

// The marker of a placed server goes when one is started by name on its socket.
func TestServerStartedByNameHasNoPlacedMarker(t *testing.T) {
	t.Setenv("TMUX_TMPDIR", socketDirectory(t))
	client := privateClient(t, "named")
	path, err := labelSocketPath(client.Socket)
	if err != nil {
		t.Fatal(err)
	}
	if err := prepareSocketDirectory(filepath.Dir(path)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+placedMarkerSuffix, []byte(placedMarker("/elsewhere", "1@1", "")), 0o600); err != nil {
		t.Fatal(err)
	}
	launchDump(t, client, "one", "", nil)
	if _, err := os.Stat(path + placedMarkerSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the marker of an earlier placed server is still beside the socket: %v", err)
	}
}

func sessionNames(t *testing.T, client Client) []string {
	t.Helper()
	sessions, err := client.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, session := range sessions {
		names = append(names, session.Name)
	}
	slices.Sort(names)
	return names
}

// A hook uses the server that holds its pane, which a launch from the same
// pane leaves alone while a same-named one answers by name; once the pane's
// server is gone the hook uses the one the name leads to.
func TestHookClientUsesThePanesServerWhileItRuns(t *testing.T) {
	namedDirectory, ownDirectory := socketDirectory(t), socketDirectory(t)
	t.Setenv("TMUX_TMPDIR", namedDirectory)
	named := privateClient(t, "hook")
	launchDump(t, named, "named", "", nil)
	ownPath := startServerIn(t, named.Socket, ownDirectory)
	inRealPaneOf(t, ownPath, namedDirectory)

	if got := sessionNames(t, HookClientFor(named.Socket)); !slices.Equal(got, []string{"deck_source"}) {
		t.Errorf("a hook reaches sessions %q, want those of its pane's server", got)
	}
	if got := sessionNames(t, ClientFor(named.Socket, false)); !slices.Equal(got, []string{"deck_named"}) {
		t.Errorf("a launching deck reaches sessions %q, want those of the running destination", got)
	}
	if output, err := exec.Command("tmux", "-S", ownPath, "kill-server").CombinedOutput(); err != nil {
		t.Fatalf("kill the pane's server: %v: %s", err, output)
	}
	if got := sessionNames(t, HookClientFor(named.Socket)); !slices.Equal(got, []string{"deck_named"}) {
		t.Errorf("a hook without its pane's server reaches sessions %q", got)
	}
}
