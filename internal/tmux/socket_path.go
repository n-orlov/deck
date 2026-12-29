package tmux

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync/atomic"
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
// gets that one. ClientFor itself runs no tmux: only the pane's server knows
// its TMUX_TMPDIR, and the first command that needs a server asks it (located).
func ClientFor(socket string, mouse bool) Client {
	client := Client{Socket: socket, Mouse: mouse}
	named, inPane := paneServerSocket()
	if !inPane || socket == "" || filepath.Base(named) != socket {
		return client
	}
	if byName, err := labelSocketPath(socket); err == nil && byName == named {
		return client
	}
	client.candidate = &paneServerCandidate{path: named}
	return client
}

// paneServerCandidate is a pane's server that has the name the Client was
// given and lies elsewhere than that name leads to. Copies of the Client share
// it, and so the answer.
type paneServerCandidate struct {
	path string
	// isOurs is whether it is the server this Client is for; nil until it
	// has answered.
	isOurs atomic.Pointer[bool]
}

// located is this Client with its server decided: the pane's own by path, or
// the one named by -L. The pane's server is asked at most until ctx ends, so a
// command and the question before it share the command's one bound. A server
// that did not answer in time decides nothing: the caller gets the error, never
// a Client for what may be the wrong server, and the next command asks again.
func (c Client) located(ctx context.Context) (Client, error) {
	candidate := c.candidate
	if candidate == nil {
		return c, nil
	}
	c.candidate = nil
	own := c
	own.socketPath = candidate.path
	isOurs := candidate.isOurs.Load()
	if isOurs == nil {
		global, err := own.globalEnvironment(ctx)
		if cutShort(err) {
			return Client{}, err
		}
		answer := err == nil && sameTemporaryDirectory(environList(global))
		isOurs = &answer
		candidate.isOurs.Store(isOurs)
	}
	if *isOurs {
		return own, nil
	}
	return c, nil
}

// cutShort reports whether a failed tmux command was ended before it answered:
// it never started because its context was over, it was killed, or its output
// did not end. A command that exited by itself, with an error or not, answered.
func cutShort(err error) bool {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return !exit.Exited()
	}
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || errors.Is(err, exec.ErrWaitDelay)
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
