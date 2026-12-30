package tmux

import (
	"context"
	"encoding/binary"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// withoutSocketDiagnostics is a kernel that does not tell the file a socket
// was bound to.
func withoutSocketDiagnostics(t *testing.T) {
	t.Helper()
	asked := boundFile
	boundFile = func(string) (uint32, bool) { return 0, false }
	t.Cleanup(func() { boundFile = asked })
}

// SPEC §9.1 (R526): without unix socket diagnostics, a stalled process's socket
// that stands where the marked server's was is not the marked server's,
// however it got there.
func TestLaunchOnRunningDestinationIgnoresAStalledSocketPutInPlace(t *testing.T) {
	// replace moves the marked server's socket away and has put place the
	// stalled process's, bound by another name, at its path.
	replace := func(t *testing.T, f placedFixture, put func(from, to string) error) {
		t.Helper()
		moved, other := f.placedPath+"-moved", f.placedPath+"-other"
		if err := os.Rename(f.placedPath, moved); err != nil {
			t.Fatal(err)
		}
		stalledServer(t, other)
		if err := put(other, f.placedPath); err != nil {
			t.Fatal(err)
		}
	}
	for _, row := range []struct {
		name string
		lose func(*testing.T, placedFixture)
	}{
		{name: "renamed into place", lose: func(t *testing.T, f placedFixture) {
			replace(t, f, os.Rename)
		}},
		{name: "renamed into place with the marked socket's times", lose: func(t *testing.T, f placedFixture) {
			marked, err := os.Lstat(f.placedPath)
			if err != nil {
				t.Fatal(err)
			}
			replace(t, f, os.Rename)
			if err := os.Chtimes(f.placedPath, marked.ModTime(), marked.ModTime()); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "linked to from the path", lose: func(t *testing.T, f placedFixture) {
			replace(t, f, os.Symlink)
		}},
		{name: "renamed over a socket the server made anew", lose: func(t *testing.T, f placedFixture) {
			recreateAndReachSocket(t, f)
			replace(t, f, os.Rename)
		}},
		{name: "renamed over a socket the server made anew that no command reached", lose: func(t *testing.T, f placedFixture) {
			recreateSocket(t, f)
			replace(t, f, os.Rename)
		}},
		{name: "bound where the socket the server made anew was", lose: func(t *testing.T, f placedFixture) {
			recreateSocket(t, f)
			moved := f.placedPath + "-moved"
			if err := os.Rename(f.placedPath, moved); err != nil {
				t.Fatal(err)
			}
			stalledServer(t, f.placedPath)
		}},
		{name: "renamed into place while the marked server is stuck too", lose: func(t *testing.T, f placedFixture) {
			recreateSocket(t, f)
			suspendServer(t, f.placedPath)
			replace(t, f, os.Rename)
		}},
	} {
		t.Run(row.name, func(t *testing.T) {
			withoutSocketDiagnostics(t)
			f := placeServer(t)
			placed := serverProcess(t, f.placedPath)
			// Before a row suspends the server, so that it is stopped only once it goes on.
			killAtCleanup(t, f.placedPath+"-moved")
			row.lose(t, f)
			destinationPath := startServerIn(t, f.label, f.named, "DECK_HOME=destination-data")
			requireLaunchOnDestination(t, f, destinationPath)
			if err := syscall.Kill(placed, 0); err != nil {
				t.Fatalf("the marked server does not run any more: %v", err)
			}
		})
	}
}

// The control: a genuinely placed server that takes no connection keeps its
// panes without diagnostics too: on the socket a connection has found it on,
// and on one it made anew that no command has reached since.
func TestPlacedServerWithAFullQueueWithoutSocketDiagnostics(t *testing.T) {
	chmod := func(t *testing.T, f placedFixture) {
		t.Helper()
		if err := os.Chmod(f.placedPath, 0o770); err != nil {
			t.Fatal(err)
		}
	}
	awayAndBack := func(t *testing.T, f placedFixture) {
		t.Helper()
		moved := f.placedPath + "-moved"
		if err := os.Rename(f.placedPath, moved); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(moved, f.placedPath); err != nil {
			t.Fatal(err)
		}
	}
	for _, row := range []struct {
		name   string
		change func(*testing.T, placedFixture)
	}{
		{name: "on its first socket", change: func(*testing.T, placedFixture) {}},
		{name: "its socket moved away and back", change: awayAndBack},
		// As tmux does while a client is attached.
		{name: "its socket's mode changed", change: chmod},
		{name: "on a socket it recreated and was reached on", change: recreateAndReachSocket},
		{name: "on a socket it recreated and no command reached", change: recreateSocket},
		{name: "on a socket it recreated twice", change: func(t *testing.T, f placedFixture) {
			recreateSocket(t, f)
			recreateSocket(t, f)
		}},
		{name: "on a recreated socket whose mode changed", change: func(t *testing.T, f placedFixture) {
			recreateSocket(t, f)
			chmod(t, f)
		}},
		{name: "on a recreated socket that moved away and back", change: func(t *testing.T, f placedFixture) {
			recreateSocket(t, f)
			awayAndBack(t, f)
		}},
		// The stalled process still listens under the same name, its queue full
		// too, but the server's own socket stands at the path again.
		{name: "on a socket it recreated over a stalled process's", change: func(t *testing.T, f placedFixture) {
			pid := serverProcess(t, f.placedPath)
			if err := os.Remove(f.placedPath); err != nil {
				t.Fatal(err)
			}
			stalledServer(t, f.placedPath)
			recreateSocketOf(t, pid, f.placedPath)
		}},
		{name: "on a socket it recreated beside a stalled process without a file", change: func(t *testing.T, f placedFixture) {
			recreateSocket(t, f)
			other := f.placedPath + "-other"
			stalledServer(t, other)
			if err := os.Remove(other); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(row.name, func(t *testing.T) {
			withoutSocketDiagnostics(t)
			f := placeServer(t)
			pid := serverProcess(t, f.placedPath)
			row.change(t, f)
			startServerIn(t, f.label, f.named)
			suspendProcess(t, pid, f.placedPath)
			inPaneOf(t, f.placedPath, f.named)
			binary, servers := recordedTmux(t)
			client := ClientFor(f.label, false)
			client.Binary, client.Timeout = binary, 200*time.Millisecond // the stuck server's command waits it out
			requireReaches(t, client, f.placedPath)
			// The record exists also when no command gets as far as it in time.
			if output, err := exec.Command(binary, "-S", f.placedPath, "-V").CombinedOutput(); err != nil {
				t.Fatalf("tmux -V: %v: %s", err, output)
			}
			launch := Launch{Slug: "new", CWD: t.TempDir(), Command: []string{"true"}}
			if _, err := client.Create(context.Background(), launch); err == nil {
				t.Error("a launch on a server that does not answer succeeded")
			}
			if sent := servers(); slices.ContainsFunc(sent, func(server string) bool { return server != "-S "+f.placedPath }) {
				t.Errorf("a launch from the placed server's pane sent commands elsewhere: %q", sent)
			}
		})
	}
}

// A socket a placed server made anew is verified though no connection has been
// taken there, also by a kernel that tells the files of sockets, and the
// marker then keeps it.
func TestKernelVerifiesARecreatedSocket(t *testing.T) {
	f := placeServer(t)
	recreateSocket(t, f)
	startServerIn(t, f.label, f.named)
	suspendServer(t, f.placedPath)
	inPaneOf(t, f.placedPath, f.named)
	requireReaches(t, ClientFor(f.label, false), f.placedPath)
	if _, file, ok := readMarker(f.placedPath, f.named); !ok || file != socketFile(f.placedPath) {
		t.Errorf("the marker names the socket %q, want %q", file, socketFile(f.placedPath))
	}
}

// Only the process that listens on the socket file at a path listens there,
// and nothing is said without the kernel's answer.
func TestListensAtTellsTheListeningProcess(t *testing.T) {
	// Started first, so that it does not inherit the listening descriptor.
	other := exec.Command("sleep", "600")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
	path := filepath.Join(socketDirectory(t), "s")
	tells := kernelTellsSocketFiles(t)
	stalledServer(t, path)
	if listensAt(os.Getpid(), path) != tells {
		t.Errorf("the listening process is told: %t, want %t", !tells, tells)
	}
	if listensAt(other.Process.Pid, path) {
		t.Error("a process that listens nowhere is told")
	}
	if err := os.Rename(path, path+"-moved"); err != nil {
		t.Fatal(err)
	}
	if listensAt(os.Getpid(), path) {
		t.Error("a process listens at a path without a file")
	}
}

// Where the kernel tells the file of a socket, neither moving that file nor
// putting another in its place misleads.
func TestListensAtFollowsTheSocketFile(t *testing.T) {
	if !kernelTellsSocketFiles(t) {
		t.Skip("this kernel has no unix socket diagnostics")
	}
	path := filepath.Join(socketDirectory(t), "s")
	stalledServer(t, path)
	moved := path + "-moved"
	if err := os.Rename(path, moved); err != nil {
		t.Fatal(err)
	}
	if !listensAt(os.Getpid(), moved) {
		t.Error("the listening process is not told once its socket is moved")
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if listensAt(os.Getpid(), path) {
		t.Error("another file at the former path is taken for the socket")
	}
}

// kernelTellsSocketFiles is whether the kernel answers for a socket that this
// process listens on.
func kernelTellsSocketFiles(t *testing.T) bool {
	t.Helper()
	listener, err := net.Listen("unix", filepath.Join(socketDirectory(t), "probe"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	for socket := range socketsOf(os.Getpid()) {
		if _, ok := listenerFile(socket); ok {
			return true
		}
	}
	return false
}

// The kernel's reply about one socket (linux/unix_diag.h), whatever this one
// supports.
func TestRepliedFileReadsTheKernelsReply(t *testing.T) {
	order := binary.NativeEndian
	reply := func(kind uint16, body ...byte) []byte {
		message := order.AppendUint32(nil, uint32(diagHeader+len(body))) //nolint:gosec // G115: a few bytes
		message = order.AppendUint16(message, kind)
		return append(append(message, make([]byte, diagHeader-len(message))...), body...)
	}
	attribute := func(kind uint16, value ...byte) []byte {
		encoded := order.AppendUint16(order.AppendUint16(nil, uint16(4+len(value))), kind) //nolint:gosec // G115: a few bytes
		encoded = append(encoded, value...)
		return append(encoded, make([]byte, (4-len(encoded)%4)%4)...)
	}
	socket := func(state byte, attributes ...[]byte) []byte {
		body := make([]byte, diagReply)
		body[0], body[2] = unix.AF_UNIX, state
		for _, encoded := range attributes {
			body = append(body, encoded...)
		}
		return body
	}
	shutdown := attribute(6, 0)
	file := attribute(diagFile, append(order.AppendUint32(nil, 483), 0, 0, 0, 1)...)
	for _, row := range []struct {
		name  string
		reply []byte
		want  uint32
		known bool
	}{
		{name: "a listening socket", reply: reply(unix.SOCK_DIAG_BY_FAMILY, socket(stateListening, file, shutdown)...), want: 483, known: true},
		{name: "the file after another attribute", reply: reply(unix.SOCK_DIAG_BY_FAMILY, socket(stateListening, shutdown, file)...), want: 483, known: true},
		{name: "a listening socket without a file", reply: reply(unix.SOCK_DIAG_BY_FAMILY, socket(stateListening, shutdown)...)},
		{name: "a connected socket", reply: reply(unix.SOCK_DIAG_BY_FAMILY, socket(1, file)...)},
		{name: "attributes that do not advance", reply: reply(unix.SOCK_DIAG_BY_FAMILY, socket(stateListening, make([]byte, 16))...)},
		{name: "a cut reply", reply: reply(unix.SOCK_DIAG_BY_FAMILY, 1, 1, stateListening, 0)},
		{name: "an error", reply: reply(unix.NLMSG_ERROR, socket(stateListening, file)...)},
		{name: "nothing"},
	} {
		t.Run(row.name, func(t *testing.T) {
			if got, known := repliedFile(row.reply); got != row.want || known != row.known {
				t.Errorf("repliedFile = %d, %t; want %d, %t", got, known, row.want, row.known)
			}
		})
	}
}
