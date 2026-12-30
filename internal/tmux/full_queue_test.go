package tmux

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// SPEC §9.1 (R526): a server that takes no connection. It decides nothing for
// a launch that is not for it, and is not taken for another one.

// requireLaunchOnDestination launches from a pane of the placed server and checks
// that the running destination takes the pane and is scrubbed.
func requireLaunchOnDestination(t *testing.T, f placedFixture, destinationPath string) {
	t.Helper()
	inPaneOf(t, f.placedPath, f.named)
	binary, servers := recordedTmux(t)
	client := ClientFor(f.label, false)
	client.Binary = binary
	launch := Launch{Slug: "new", CWD: t.TempDir(), Command: []string{"/bin/sh", "-c", "sleep 600"}}
	started := time.Now()
	if _, err := client.Create(context.Background(), launch); err != nil {
		t.Fatalf("a launch onto a running server: %v", err)
	}
	if elapsed := time.Since(started); elapsed >= client.timeout() {
		t.Errorf("the launch took %s: it waited for the other server", elapsed)
	}
	if sent := servers(); slices.ContainsFunc(sent, func(server string) bool { return server != "-L "+f.label }) {
		t.Errorf("the launch sent commands elsewhere: %q", sent)
	}
	destination := Client{Socket: f.label, socketPath: destinationPath}
	if names := sessionNames(t, destination); !slices.Equal(names, []string{"deck_new", "deck_source"}) {
		t.Errorf("the destination holds sessions %q", names)
	}
	if _, ok := serverEnvironmentOf(t, destination)["DECK_HOME"]; ok {
		t.Error("the launch left a pane variable in the destination server")
	}
}

// The marked server still runs, but another process that takes no connection
// has its socket: the marker does not describe that one.
func TestLaunchOnRunningDestinationIgnoresAStalledSocketOfTheLiveMarkedServer(t *testing.T) {
	for _, row := range []struct {
		name string
		// lose makes the placed server, which goes on running, lose its socket.
		lose func(*testing.T, placedFixture)
	}{
		{name: "its socket was moved", lose: func(t *testing.T, f placedFixture) {
			moved := f.placedPath + "-moved"
			if err := os.Rename(f.placedPath, moved); err != nil {
				t.Fatal(err)
			}
			killAtCleanup(t, moved)
		}},
		{name: "it had recreated its socket, which was moved", lose: func(t *testing.T, f placedFixture) {
			recreateSocket(t, f)
			moved := f.placedPath + "-moved"
			if err := os.Rename(f.placedPath, moved); err != nil {
				t.Fatal(err)
			}
			killAtCleanup(t, moved)
		}},
	} {
		t.Run(row.name, func(t *testing.T) {
			f := placeServer(t)
			placed := serverProcess(t, f.placedPath)
			row.lose(t, f)
			stalledServer(t, f.placedPath)
			destinationPath := startServerIn(t, f.label, f.named, "DECK_HOME=destination-data")
			requireLaunchOnDestination(t, f, destinationPath)
			if err := syscall.Kill(placed, 0); err != nil {
				t.Fatalf("the marked server does not run any more: %v", err)
			}
		})
	}
}

func serverProcess(t *testing.T, path string) int {
	t.Helper()
	pid, err := strconv.Atoi(serverPID(t, path))
	if err != nil || pid <= 1 {
		t.Fatalf("server pid: %d, %v", pid, err)
	}
	return pid
}

// suspendServer stops the tmux server at path, one this test started, and fills
// its queue of connections. It goes on when the test ends.
func suspendServer(t *testing.T, path string) {
	t.Helper()
	pid := serverProcess(t, path)
	if err := syscall.Kill(pid, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGCONT) })
	for range 1 << 13 {
		connection, err := net.Dial("unix", path)
		if errors.Is(err, syscall.EAGAIN) {
			return
		}
		if errors.Is(err, syscall.ECONNREFUSED) {
			t.Skip("this system does not tell a full queue from no server")
		}
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = connection.Close() })
	}
	t.Fatal("the queue of the suspended server never fills")
}

// A placed server too busy to take a connection is still the one of its panes,
// though a same-named one answers where the name leads.
func TestPlacedServerWithAFullQueueKeepsItsPanes(t *testing.T) {
	for _, row := range []struct {
		name   string
		change func(*testing.T, placedFixture)
	}{
		{name: "on its first socket", change: func(*testing.T, placedFixture) {}},
		{name: "on a socket it recreated", change: recreateSocket},
	} {
		t.Run(row.name, func(t *testing.T) {
			f := placeServer(t)
			row.change(t, f)
			startServerIn(t, f.label, f.named)
			suspendServer(t, f.placedPath)
			inPaneOf(t, f.placedPath, f.named)
			requireReaches(t, ClientFor(f.label, false), f.placedPath)
		})
	}
}

// A destination that listens and does not answer is a running server: a launch
// fails on it without a word to the server TMUX names, and its environment is
// no other server's.
func TestLaunchOnASuspendedDestinationReadsNoOtherServer(t *testing.T) {
	for _, row := range []struct{ name, source string }{
		{name: "same-named source"},
		{name: "source of another name", source: "other"},
	} {
		t.Run(row.name, func(t *testing.T) {
			named, own := socketDirectory(t), socketDirectory(t)
			label := privateClient(t, "target").Socket
			sourceLabel := label
			if row.source != "" {
				sourceLabel = privateClient(t, row.source).Socket
			}
			sourcePath := startServerIn(t, sourceLabel, own, "SOURCE_ONLY_KEY=of-the-source")
			destinationPath := startServerIn(t, label, named)
			suspendServer(t, destinationPath)
			inPaneOf(t, sourcePath, named)
			binary, servers := recordedTmux(t)
			client := ClientFor(label, false)
			client.Binary = binary
			client.Timeout = 500 * time.Millisecond // each command waits it out
			// The record exists also when no command gets as far as it in time.
			if output, err := exec.Command(binary, "-L", label, "-V").CombinedOutput(); err != nil {
				t.Fatalf("tmux -V: %v: %s", err, output)
			}

			_, err := client.Create(context.Background(), Launch{Slug: "new", CWD: t.TempDir(), Command: []string{"true"}})
			if err == nil || errors.Is(err, ErrPaneServerUnreadable) {
				t.Errorf("the launch ended with %v, want the destination's own failure", err)
			}
			if _, ok := client.LaunchVariable(context.Background(), "SOURCE_ONLY_KEY"); ok {
				t.Error("a variable of the running destination was answered from another server")
			}
			if sent := servers(); slices.ContainsFunc(sent, func(server string) bool { return server != "-L "+label }) {
				t.Errorf("commands went to another server: %q", sent)
			}
		})
	}
}

// Only the process that listens on the very file at a path listens there.
func TestListensAtTellsTheListeningProcess(t *testing.T) {
	// Started first, so that it does not inherit the listening descriptor.
	other := exec.Command("sleep", "600")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
	path := filepath.Join(socketDirectory(t), "s")
	stalledServer(t, path)
	if !listensAt(os.Getpid(), path) {
		t.Error("the listening process is not told")
	}
	if listensAt(other.Process.Pid, path) {
		t.Error("a process that listens nowhere is told")
	}
	moved := path + "-moved"
	if err := os.Rename(path, moved); err != nil {
		t.Fatal(err)
	}
	if !listensAt(os.Getpid(), moved) {
		t.Error("the listening process is not told once its socket is moved")
	}
	if listensAt(os.Getpid(), path) {
		t.Error("a process listens at a path without a file")
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if listensAt(os.Getpid(), path) {
		t.Error("another file at the former path is taken for the socket")
	}
}
