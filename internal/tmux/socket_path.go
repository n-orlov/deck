package tmux

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

// Where a server's socket lies (SPEC §9.1). tmux places `-L <name>` in
// <TMUX_TMPDIR, or /tmp>/tmux-<uid>/<name>, by the environment of the tmux
// client. A deck in a pane can hold a TMUX_TMPDIR of the pane's own that its
// tmux server does not have, so for a server started from there, and inside
// that server's panes, the name alone does not lead to the socket and deck
// names the path instead.

const temporaryDirectoryVariable = "TMUX_TMPDIR"

// ClientFor is the Client a deck process uses for the server on socket. It is
// the server named by -L, except in a pane of a server with that very name
// that lies elsewhere: there it is the pane's own server, as long as the
// process has the server's TMUX_TMPDIR, so that a hook in the pane finds it. A
// process that was given another TMUX_TMPDIR asked for another server and
// gets that one.
func ClientFor(socket string, mouse bool) Client {
	client := Client{Socket: socket, Mouse: mouse}
	named, inPane := paneServerSocket()
	if !inPane || socket == "" || filepath.Base(named) != socket {
		return client
	}
	if byName, err := labelSocketPath(socket); err == nil && byName == named {
		return client
	}
	own := client
	own.socketPath = named
	global, err := own.globalEnvironment(context.Background())
	if err != nil || !sameTemporaryDirectory(environList(global)) {
		return client
	}
	return own
}

// placedForLaunch is this Client for a launch that starts a server with
// environ. When tmux would place the socket elsewhere under environ than
// under this process's own environment, the Client names the latter by path,
// so the launch reaches the socket every other command of this deck uses
// while the new server keeps nothing of the pane's TMUX_TMPDIR.
func (c Client) placedForLaunch(environ []string) (Client, error) {
	if c.socketPath != "" || sameTemporaryDirectory(environ) {
		return c, nil
	}
	path, err := labelSocketPath(c.Socket)
	if err != nil {
		return Client{}, err
	}
	if err := prepareSocketDirectory(filepath.Dir(path)); err != nil {
		return Client{}, err
	}
	c.socketPath = path
	return c, nil
}

// sameTemporaryDirectory reports whether environ and this process agree on
// TMUX_TMPDIR. An empty one is an absent one, as it is to tmux.
func sameTemporaryDirectory(environ []string) bool {
	theirs, _ := lookupEntry(environ, temporaryDirectoryVariable)
	return theirs == os.Getenv(temporaryDirectoryVariable)
}

// labelSocketPath is where tmux, run by this process, places `-L name`: under
// the first of TMUX_TMPDIR and /tmp that resolves.
func labelSocketPath(name string) (string, error) {
	for _, directory := range []string{os.Getenv(temporaryDirectoryVariable), "/tmp"} {
		if directory == "" {
			continue
		}
		resolved, err := filepath.EvalSymlinks(directory)
		if err != nil {
			continue
		}
		if resolved, err = filepath.Abs(resolved); err != nil {
			continue
		}
		return filepath.Join(resolved, "tmux-"+strconv.Itoa(os.Getuid()), name), nil
	}
	return "", errors.New("no directory for the tmux socket")
}

// prepareSocketDirectory makes the per-user socket directory as tmux does for
// -L (it does not for -S), and refuses one that others can reach.
func prepareSocketDirectory(directory string) error {
	if err := os.Mkdir(directory, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("create the tmux socket directory: %w", err)
	}
	info, err := os.Lstat(directory)
	if err != nil {
		return fmt.Errorf("check the tmux socket directory: %w", err)
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !info.IsDir() || !ok || int(owner.Uid) != os.Getuid() || info.Mode().Perm()&0o007 != 0 {
		return errors.New("the tmux socket directory is not a directory only this user can reach")
	}
	return nil
}
