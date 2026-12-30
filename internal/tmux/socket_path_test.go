package tmux

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// SPEC §9.1 (R526): in a pane of a server that lies elsewhere than its name
// leads to, a deck process reaches the pane's own server, unless it was given
// another TMUX_TMPDIR on purpose.
func TestClientForReachesThePanesOwnServer(t *testing.T) {
	const absent = ""
	serverDirectory, elsewhere := socketDirectory(t), socketDirectory(t)
	// The server lies in elsewhere, and its panes have serverDirectory.
	t.Setenv("TMUX_TMPDIR", elsewhere)
	placed := privateClient(t, "own")
	launchDump(t, placed, "one", "", nil)
	if output, err := exec.Command("tmux", "-L", placed.Socket, "set-environment", "-g", "TMUX_TMPDIR", serverDirectory).CombinedOutput(); err != nil {
		t.Fatalf("set-environment: %v: %s", err, output)
	}
	path, err := exec.Command("tmux", "-L", placed.Socket, "display-message", "-p", "#{socket_path}").Output()
	if err != nil {
		t.Fatal(err)
	}
	server := strings.TrimSpace(string(path))

	for _, row := range []struct {
		name, socket, session, tmux, directory string
		reaches                                bool
	}{
		{name: "the pane's environment as the server gave it", socket: placed.Socket, session: "a-session", tmux: server, directory: serverDirectory, reaches: true},
		{name: "the server's place by name", socket: placed.Socket, session: "a-session", tmux: server, directory: elsewhere, reaches: true},
		{name: "a TMUX_TMPDIR of the process's own", socket: placed.Socket, session: "a-session", tmux: server, directory: socketDirectory(t)},
		{name: "no TMUX_TMPDIR in the process", socket: placed.Socket, session: "a-session", tmux: server, directory: absent},
		{name: "not in a deck pane", socket: placed.Socket, tmux: server, directory: serverDirectory},
		{name: "another server's name", socket: placed.Socket + "-other", session: "a-session", tmux: server, directory: serverDirectory},
		{name: "TMUX names no server", socket: placed.Socket, session: "a-session", tmux: filepath.Join(serverDirectory, placed.Socket), directory: serverDirectory},
	} {
		t.Run(row.name, func(t *testing.T) {
			t.Setenv("DECK_SESSION_ID", row.session)
			t.Setenv("TMUX", row.tmux+",1,0")
			t.Setenv("TMUX_TMPDIR", row.directory)
			client := ClientFor(row.socket, true)
			if client.Socket != row.socket || !client.Mouse {
				t.Errorf("client = %+v", client)
			}
			if got := client.ServerRunning(context.Background()); got != row.reaches {
				t.Errorf("reaches the pane's server = %v, want %v", got, row.reaches)
			}
		})
	}
}

// The question to the pane's server is part of the first command that needs a
// server: ClientFor asks nothing, a server that does not answer costs the
// command its own bound and nothing more, no other server is reached in its
// place, and one answer of a server process is enough.
func TestClientForAsksThePanesServerInsideTheCommandsBound(t *testing.T) {
	fake := fakeTmuxClient(t, `echo "$1 $3" >>"$0.sent"
[ -e "$0.answers" ] || exec sleep 10
[ "$3" = show-environment ] || exit 0
echo "TMUX_TMPDIR=\"$TMUX_TMPDIR\"; export TMUX_TMPDIR;"`)
	t.Setenv("TMUX_TMPDIR", socketDirectory(t))
	t.Setenv("DECK_SESSION_ID", "a-session")
	server := filepath.Join(socketDirectory(t), "named")
	t.Setenv("TMUX", server+",1,0")
	// The process that listens stands for the server the fake tmux reaches.
	listener, err := net.Listen("unix", server)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	if err := os.WriteFile(fake.Binary+".sent", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(fake.Binary)+":"+os.Getenv("PATH"))
	client := ClientFor("named", false)
	if got := readFakeSent(t, fake); got != "" {
		t.Fatalf("ClientFor ran tmux: %q", got)
	}

	stalled := func(what string, call func(context.Context) error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		started := time.Now()
		err := call(ctx)
		if elapsed := time.Since(started); err == nil || elapsed >= 5*time.Second {
			t.Errorf("%s on a stalled server: %v after %s, want an error at its 200ms bound", what, err, elapsed)
		}
	}
	stalled("a read", func(ctx context.Context) error { _, err := client.List(ctx); return err })
	stalled("a launch", func(ctx context.Context) error {
		err := client.Bootstrap(ctx)
		if !errors.Is(err, ErrPaneServerUnreadable) {
			t.Errorf("launch error = %v, want the refusal", err)
		}
		return err
	})
	if got := readFakeSent(t, fake); strings.Contains(got, "-L") || strings.Contains(got, "list-panes") || strings.Contains(got, "start-server") {
		t.Errorf("commands sent while the pane's server was stalled: %q", got)
	}

	for _, name := range []string{".sent", ".answers"} {
		if err := os.WriteFile(fake.Binary+name, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if _, err := client.List(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := readFakeSent(t, fake), "-S show-environment\n-S list-panes\n-S list-panes\n"; got != want {
		t.Errorf("commands sent once it answers: %q, want %q", got, want)
	}
}

// tmux makes the directory of a -L socket and refuses one others can reach;
// a launch that names the socket by path does the same.
func TestPrepareSocketDirectoryKeepsTmuxRules(t *testing.T) {
	base := t.TempDir()
	fresh := filepath.Join(base, "fresh")
	for range 2 { // made, then found
		if err := prepareSocketDirectory(fresh); err != nil {
			t.Fatal(err)
		}
	}
	if info, err := os.Stat(fresh); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("fresh directory: %v, %v", info, err)
	}
	open := filepath.Join(base, "open")
	if err := os.Mkdir(open, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o707); err != nil {
		t.Fatal(err)
	}
	file, link := filepath.Join(base, "file"), filepath.Join(base, "link")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fresh, link); err != nil {
		t.Fatal(err)
	}
	for _, directory := range []string{open, file, link, filepath.Join(base, "absent", "child")} {
		if err := prepareSocketDirectory(directory); err == nil {
			t.Errorf("prepareSocketDirectory(%s) accepted it", filepath.Base(directory))
		}
	}
}

// The path is where tmux itself puts the socket, whatever TMUX_TMPDIR is.
func TestLabelSocketPathIsWhereTmuxPutsIt(t *testing.T) {
	directory := socketDirectory(t)
	link := filepath.Join(socketDirectory(t), "link")
	if err := os.Symlink(directory, link); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{"set": directory, "a symlink": link, "empty": "", "missing": filepath.Join(directory, "missing")} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("TMUX_TMPDIR", value)
			client := privateClient(t, "path")
			launchDump(t, client, "one", "", nil)
			want, err := exec.Command("tmux", "-L", client.Socket, "display-message", "-p", "#{socket_path}").Output()
			if err != nil {
				t.Fatal(err)
			}
			if got, err := labelSocketPath(client.Socket); err != nil || got != strings.TrimSpace(string(want)) {
				t.Errorf("labelSocketPath = %q, %v; tmux uses %q", got, err, want)
			}
		})
	}
}

// socketFile names the file itself, not the link that leads there or anything
// a later file at the path can be given.
func TestSocketFileNamesTheFileThatStandsThere(t *testing.T) {
	directory := t.TempDir()
	path, link := filepath.Join(directory, "s"), filepath.Join(directory, "link")
	write := func(path string) {
		t.Helper()
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(path)
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	first := socketFile(path)
	if first == "" || socketFile(link) != first {
		t.Errorf("a link names %q, want the file's %q", socketFile(link), first)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	moved := path + "-moved"
	if err := os.Rename(path, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(moved, 0o640); err != nil {
		t.Fatal(err)
	}
	if got := socketFile(moved); got != first {
		t.Errorf("the moved file is named %q, want %q", got, first)
	}
	if got := socketFile(link); got != "" {
		t.Errorf("a link to nothing names %q", got)
	}
	if err := os.Remove(moved); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond) // more than a tick of the file system's clock
	// Most file systems give one of the next files the freed number.
	for i := range 64 {
		next := path + "-" + strconv.Itoa(i)
		write(next)
		if err := os.Chtimes(next, info.ModTime(), info.ModTime()); err != nil {
			t.Fatal(err)
		}
		if socketFile(next) == first {
			t.Fatal("a later file with the first one's times has its name")
		}
	}
}
