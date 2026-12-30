package tmux

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// SPEC §9.1 (R526): the marker beside a placed server's socket describes that
// server process. It never selects a server that later takes the socket.

// placedFixture is a same-named pair: a server deck placed by path, from a
// pane of another server, and the place the launcher's own name leads to.
type placedFixture struct {
	label string
	// named is the launcher's TMUX_TMPDIR, the value the placed server's
	// marker holds; placedDirectory is where its socket was put.
	named, placedDirectory, placedPath string
	// pane is the environment of the pane the placed server was started from.
	pane map[string]string
}

// placeServer starts a server by path: from a pane of a server in named whose
// TMUX_TMPDIR differs, so that the new one lies under that of the pane.
func placeServer(t *testing.T) placedFixture {
	t.Helper()
	f := placedFixture{named: socketDirectory(t), placedDirectory: socketDirectory(t)}
	t.Setenv("TMUX_TMPDIR", f.named)
	first := privateClient(t, "first")
	pane := launchDump(t, first, "seed", "", map[string]string{"DECK_SESSION_ID": "seed"})
	f.pane, f.label = pane, privateClient(t, "target").Socket
	f.place(t)
	path, err := labelSocketPath(f.label)
	if err != nil {
		t.Fatal(err)
	}
	f.placedPath = path
	killAtCleanup(t, path)
	if !(Client{}).markedFor(context.Background(), path, f.named) {
		t.Fatalf("the server placed by path is not marked")
	}
	return f
}

// place has a deck in the pane start the server by path, and leaves this
// process outside any pane.
func (f placedFixture) place(t *testing.T) {
	t.Helper()
	t.Setenv("TMUX_TMPDIR", f.placedDirectory)
	t.Setenv("DECK_SESSION_ID", f.pane["DECK_SESSION_ID"])
	t.Setenv("TMUX", f.pane["TMUX"])
	launchDump(t, Client{Socket: f.label}, "placed", "", nil)
	t.Setenv("TMUX", "")
	t.Setenv("DECK_SESSION_ID", "")
}

func (f placedFixture) stop(t *testing.T) {
	t.Helper()
	if output, err := exec.Command("tmux", "-S", f.placedPath, "kill-server").CombinedOutput(); err != nil {
		t.Fatalf("stop the placed server: %v: %s", err, output)
	}
}

// The reviewer's probe: the placed server is replaced by a source server
// started by name, and the destination runs where the launcher's name leads.
func TestLaunchOnRunningDestinationIgnoresReplacedPlacedSource(t *testing.T) {
	f := placeServer(t)
	f.stop(t)
	sourcePath := startServerIn(t, f.label, f.placedDirectory, "REVIEW_SERVER_ROLE=source", "DECK_HOME=source-data")
	destinationPath := startServerIn(t, f.label, f.named, "REVIEW_SERVER_ROLE=destination", "DECK_HOME=destination-data")
	identity, err := exec.Command("tmux", "-S", sourcePath, "display-message", "-p", "-t", "deck_source", "#{pid},#{session_id}").Output()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX", sourcePath+","+strings.ReplaceAll(strings.TrimSpace(string(identity)), "$", ""))
	t.Setenv("DECK_SESSION_ID", "source-row")
	binary, servers := recordedTmux(t)
	client := ClientFor(f.label, false)
	client.Binary = binary
	got := launchDump(t, client, "new", "", nil)
	if got["REVIEW_SERVER_ROLE"] != "destination" {
		t.Errorf("new pane ran on %q, want destination", got["REVIEW_SERVER_ROLE"])
	}
	for _, server := range servers() {
		if server != "-L "+f.label && server != "-S "+destinationPath {
			t.Errorf("launch sent a command to another server: %q", server)
			break
		}
	}
	if got := serverEnvironmentOf(t, Client{Socket: f.label, socketPath: sourcePath})["DECK_HOME"]; got != "source-data" {
		t.Error("launch scrubbed the source server's pane variables")
	}
	if _, ok := serverEnvironmentOf(t, Client{Socket: f.label, socketPath: destinationPath})["DECK_HOME"]; ok {
		t.Error("launch left pane variables in the destination server")
	}
}

// With no destination running, a launch from a pane of the replacement starts
// one where the name leads: the earlier server's marker does not make the
// replacement, of another TMUX_TMPDIR, the launch's server.
func TestLaunchFromPaneOfReplacementStartsTheNamedServer(t *testing.T) {
	f := placeServer(t)
	f.stop(t)
	sourcePath := startServerIn(t, f.label, f.placedDirectory, "REVIEW_SERVER_ROLE=source", "DECK_HOME=source-data")
	inPaneOf(t, sourcePath, f.named)

	client := ClientFor(f.label, false)
	if client.ServerRunning(context.Background()) {
		t.Errorf("a command reaches the replacement server")
	}
	got := launchDump(t, ClientFor(f.label, false), "new", "", nil)
	byName, err := labelSocketPath(f.label)
	if err != nil {
		t.Fatal(err)
	}
	killAtCleanup(t, byName)
	source := Client{Socket: f.label, socketPath: sourcePath}
	if names := sessionNames(t, source); !slices.Equal(names, []string{"deck_source"}) {
		t.Errorf("the replacement server holds sessions %q", names)
	}
	if serverEnvironmentOf(t, source)["DECK_HOME"] != "source-data" {
		t.Error("launch scrubbed the source server's pane variables")
	}
	if got["REVIEW_SERVER_ROLE"] != "source" {
		t.Errorf("the started server did not take its environment from the server TMUX names")
	}
}

// The marker marks a server process: a server deck places again on the socket
// is the one, and so is a server that recreates its socket (SIGUSR1), also
// beside a same-named server where the name leads.
func TestPlacedMarkerFollowsItsServerProcess(t *testing.T) {
	for _, row := range []struct {
		name   string
		change func(*testing.T, placedFixture)
		isOurs bool
	}{
		{name: "the placed server", change: func(*testing.T, placedFixture) {}, isOurs: true},
		{name: "it recreated its socket", change: recreateSocket, isOurs: true},
		{name: "replaced by a server deck placed again", change: func(t *testing.T, f placedFixture) {
			f.stop(t)
			f.place(t)
		}, isOurs: true},
		{name: "replaced by plain tmux", change: func(t *testing.T, f placedFixture) {
			f.stop(t)
			startServerIn(t, f.label, f.placedDirectory)
		}},
		{name: "a marker that names no process", change: func(t *testing.T, f placedFixture) {
			if err := os.WriteFile(f.placedPath+placedMarkerSuffix, []byte(placedDirectory(f.named)), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(row.name, func(t *testing.T) {
			f := placeServer(t)
			row.change(t, f)
			startServerIn(t, f.label, f.named, "REVIEW_SERVER_ROLE=named")
			inPaneOf(t, f.placedPath, f.named)
			binary, servers := recordedTmux(t)
			client := ClientFor(f.label, false)
			client.Binary = binary
			if !client.ServerRunning(context.Background()) {
				t.Fatal("no server answers")
			}
			want := "-L " + f.label
			if row.isOurs {
				want = "-S " + f.placedPath
			}
			if got := servers(); !slices.Equal(got, []string{want}) {
				t.Errorf("commands went to %q, want %q", got, want)
			}
		})
	}
}

// recreateSocket has the placed server, a process of this test, make its
// socket anew.
func recreateSocket(t *testing.T, f placedFixture) {
	t.Helper()
	before, err := os.Lstat(f.placedPath)
	if err != nil {
		t.Fatal(err)
	}
	output, err := exec.Command("tmux", "-S", f.placedPath, "display-message", "-p", "#{pid}").Output()
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(output)))
	if err != nil || pid <= 1 {
		t.Fatalf("server pid: %q, %v", output, err)
	}
	if err := syscall.Kill(pid, syscall.SIGUSR1); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		after, err := os.Lstat(f.placedPath)
		if err == nil && !after.ModTime().Equal(before.ModTime()) && listening(context.Background(), f.placedPath) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the server never recreated its socket: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
