package tmux

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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
