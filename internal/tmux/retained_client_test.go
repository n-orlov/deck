package tmux

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/testexec"
)

// SPEC §9.1 (R526): a Client that is kept, as the TUI keeps its own, decides
// from the servers that run now. What it learned of one server process says
// nothing about another on the same socket.

// requireReaches checks which server the Client's next command is for.
func requireReaches(t *testing.T, client Client, wantPath string) {
	t.Helper()
	located, err := client.located(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := located.socketPath
	if got == "" {
		if got, err = labelSocketPath(located.Socket); err != nil {
			t.Fatal(err)
		}
	}
	if got != wantPath {
		t.Errorf("the client is for the server at %s, want %s", got, wantPath)
	}
}

func namedPath(t *testing.T, f placedFixture) string {
	t.Helper()
	t.Setenv("TMUX_TMPDIR", f.named)
	path, err := labelSocketPath(f.label)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// stopServer stops the server at path and waits until its process is gone.
func stopServer(t *testing.T, path string) {
	t.Helper()
	instance, err := serverInstance(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("tmux", "-S", path, "kill-server").CombinedOutput(); err != nil {
		t.Fatalf("stop the server: %v: %s", err, output)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, runs := runningInstance(instance); !runs {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the server does not stop")
		}
	}
}

// The kept Client used the placed server; that one stops and another server
// takes its socket while the destination runs where the name leads.
func TestRetainedClientLeavesTheReplacementOfItsPlacedServer(t *testing.T) {
	f := placeServer(t)
	inRealPaneOf(t, f.placedPath, f.named)
	binary, servers := recordedTmux(t)
	client := ClientFor(f.label, false)
	client.Binary = binary
	if names := sessionNames(t, client); !slices.Equal(names, []string{"deck_placed"}) {
		t.Fatalf("the client reaches sessions %q, want the placed server's", names)
	}
	stopServer(t, f.placedPath)
	sourcePath := startServerIn(t, f.label, f.placedDirectory, "REVIEW_SERVER_ROLE=source", "DECK_HOME=source-data")
	destinationPath := startServerIn(t, f.label, f.named, "REVIEW_SERVER_ROLE=destination", "DECK_HOME=destination-data")
	before := len(servers())

	got := launchDump(t, client, "new", "", nil)

	if got["REVIEW_SERVER_ROLE"] != "destination" {
		t.Errorf("the new pane ran on %q, want the destination", got["REVIEW_SERVER_ROLE"])
	}
	if sent := servers()[before:]; slices.ContainsFunc(sent, func(server string) bool { return server != "-L "+f.label }) {
		t.Errorf("the launch sent commands elsewhere: %q", sent)
	}
	if serverEnvironmentOf(t, Client{Socket: f.label, socketPath: sourcePath})["DECK_HOME"] != "source-data" {
		t.Error("the launch scrubbed the source server")
	}
	if _, ok := serverEnvironmentOf(t, Client{Socket: f.label, socketPath: destinationPath})["DECK_HOME"]; ok {
		t.Error("the launch left a pane variable in the destination server")
	}
}

// Whatever happens to the servers after a kept Client's first command, its
// next one goes where a new Client's would.
func TestRetainedClientFollowsTheServersThatRun(t *testing.T) {
	unmark := func(t *testing.T, f placedFixture) {
		t.Helper()
		if err := os.Remove(f.placedPath + placedMarkerSuffix); err != nil {
			t.Fatal(err)
		}
	}
	for _, row := range []struct {
		name          string
		first, change func(*testing.T, placedFixture)
		// wasOurs and isOurs are whether the pane's server is the Client's
		// before and after change.
		wasOurs, isOurs bool
	}{
		{name: "the placed server goes on", wasOurs: true, isOurs: true, change: func(*testing.T, placedFixture) {}},
		{name: "it recreates its socket", wasOurs: true, isOurs: true, change: recreateSocket},
		{name: "deck places it again", wasOurs: true, isOurs: true, change: func(t *testing.T, f placedFixture) {
			stopServer(t, f.placedPath)
			f.place(t)
		}},
		{name: "it is replaced and no destination runs", wasOurs: true, change: func(t *testing.T, f placedFixture) {
			stopServer(t, f.placedPath)
			startServerIn(t, f.label, f.placedDirectory)
		}},
		{name: "one without a marker is replaced", wasOurs: true, first: unmark, change: func(t *testing.T, f placedFixture) {
			stopServer(t, f.placedPath)
			startServerIn(t, f.label, f.placedDirectory)
		}},
		{name: "a destination starts beside one without a marker", wasOurs: true, first: unmark, change: func(t *testing.T, f placedFixture) {
			startServerIn(t, f.label, f.named)
		}},
		{name: "a plain server is replaced by a placed one", isOurs: true, first: func(t *testing.T, f placedFixture) {
			stopServer(t, f.placedPath)
			startServerIn(t, f.label, f.placedDirectory)
		}, change: func(t *testing.T, f placedFixture) {
			stopServer(t, f.placedPath)
			f.place(t)
		}},
	} {
		t.Run(row.name, func(t *testing.T) {
			f := placeServer(t)
			if row.first != nil {
				row.first(t, f)
			}
			named := namedPath(t, f)
			want := map[bool]string{true: f.placedPath, false: named}
			inRealPaneOf(t, f.placedPath, f.named)
			tmuxNamed := os.Getenv("TMUX")
			client := ClientFor(f.label, false)
			requireReaches(t, client, want[row.wasOurs])

			row.change(t, f)

			inPaneOf(t, f.placedPath, f.named)
			t.Setenv("TMUX", tmuxNamed)
			requireReaches(t, client, want[row.isOurs])
			requireReaches(t, ClientFor(f.label, false), want[row.isOurs])
		})
	}
}

// TMUX names the process of a hook's own server too: one that has taken its
// socket is not the server of the hook's pane, for a kept Client as for a new
// one.
func TestHookClientLeavesTheReplacementOfItsServer(t *testing.T) {
	f := placeServer(t)
	named := namedPath(t, f)
	inRealPaneOf(t, f.placedPath, f.named)
	tmuxNamed := os.Getenv("TMUX")
	client := HookClientFor(f.label)
	requireReaches(t, client, f.placedPath)

	stopServer(t, f.placedPath)
	startServerIn(t, f.label, f.placedDirectory)
	startServerIn(t, f.label, f.named)

	inPaneOf(t, f.placedPath, f.named)
	t.Setenv("TMUX", tmuxNamed)
	requireReaches(t, client, named)
	requireReaches(t, HookClientFor(f.label), named)
}

// stalledServer takes the socket at path as a process that accepts nothing and
// whose queue of connections is full.
func stalledServer(t *testing.T, path string) {
	t.Helper()
	descriptor, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Close(descriptor) })
	if err := syscall.Bind(descriptor, &syscall.SockaddrUnix{Name: path}); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Listen(descriptor, 0); err != nil {
		t.Fatal(err)
	}
	for range 16 {
		connection, err := net.Dial("unix", path)
		if errors.Is(err, syscall.EAGAIN) {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = connection.Close() })
	}
	t.Skip("this system does not refuse a connection to a full queue")
}

// A marker of a server that has stopped does not make a launch onto a running
// destination wait for the process that took the socket.
func TestStaleMarkerDoesNotWaitForAStalledReplacement(t *testing.T) {
	f := placeServer(t)
	stopServer(t, f.placedPath)
	_ = os.Remove(f.placedPath)
	stalledServer(t, f.placedPath)
	startServerIn(t, f.label, f.named)
	inPaneOf(t, f.placedPath, f.named)

	started := time.Now()
	launchDump(t, ClientFor(f.label, false), "new", "", nil)
	if elapsed := time.Since(started); elapsed >= (Client{}).timeout() {
		t.Errorf("the launch took %s: it waited for the stalled process", elapsed)
	}
}

// Marking a server has the bootstrap's bound and none of its own: when that is
// over, a server that takes no connection is not waited for.
func TestMarkingAServerEndsWithTheBootstrap(t *testing.T) {
	for _, row := range []struct {
		name string
		// cancelled is a context that is over before the launch; otherwise
		// the caller's ends while tmux runs.
		cancelled bool
	}{
		{name: "a context that is over", cancelled: true},
		{name: "a context that ends in the invocation"},
	} {
		t.Run(row.name, func(t *testing.T) {
			directory := ""
			client := Client{
				Binary: sleepingTmux(t), Socket: "stalled",
				socketPath: filepath.Join(socketDirectory(t), "stalled"), markDirectory: &directory,
			}
			stalledServer(t, client.socketPath)
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			if row.cancelled {
				cancel()
			}
			started := time.Now()
			err := client.bootstrap(ctx, os.Environ())
			if elapsed := time.Since(started); err == nil || elapsed >= client.timeout() {
				t.Errorf("bootstrap = %v after %s, want an error once its context is over", err, elapsed)
			}
			if _, err := os.Stat(client.socketPath + placedMarkerSuffix); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a server that cannot be told was marked: %v", err)
			}
		})
	}
}

func sleepingTmux(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "tmux")
	if err := testexec.WriteFile(binary, []byte("#!/bin/sh\nexec sleep 30\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return binary
}

// A server that was started before its launch was cut short is marked all the
// same, so its panes reach it.
func TestServerOfALaunchCutShortIsMarked(t *testing.T) {
	directory := socketDirectory(t)
	client := privateClient(t, "cut")
	client.socketPath = filepath.Join(socketDirectory(t), client.Socket)
	client.markDirectory = &directory
	killAtCleanup(t, client.socketPath)
	guard, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	client.Binary = filepath.Join(t.TempDir(), "tmux")
	started := client.Binary + ".started"
	if err := testexec.WriteFile(client.Binary, []byte("#!/bin/sh\n'"+guard+"' \"$@\"\n: >'"+started+"'\nexec sleep 30\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for deadline := time.Now().Add(client.timeout()); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if _, err := os.Stat(started); err == nil {
				break
			}
		}
		cancel()
	}()
	if err := client.bootstrap(ctx, os.Environ()); err == nil {
		t.Fatal("the launch was not cut short")
	}
	if !markedFor(client.socketPath, directory) {
		t.Error("the started server is not marked")
	}
}
