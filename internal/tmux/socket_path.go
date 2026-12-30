package tmux

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
)

// Where a server's socket lies (SPEC §9.1). tmux places `-L <name>` in
// <TMUX_TMPDIR, or /tmp>/tmux-<uid>/<name>, by the environment of the tmux
// client. A deck in a pane can hold a TMUX_TMPDIR of the pane's own that its
// tmux server does not have, so for a server started from there, and inside
// that server's panes, the name alone does not lead to the socket and deck
// names the path instead. Beside the socket of a server it places by path deck
// leaves a marker, so that such a server is known without asking it. The
// marker describes that one server process and the socket it was seen to
// listen on: once it has stopped, or where another socket stands, the marker
// says nothing about another server on the same path.

const temporaryDirectoryVariable = "TMUX_TMPDIR"

// placedMarkerSuffix names the marker beside the socket of a server deck
// placed by path. The marker holds the TMUX_TMPDIR that server was given,
// which process it is (serverInstance) and which file its socket is
// (socketFile).
const placedMarkerSuffix = ".deck-placed"

// placedMarkerLimit is the size of the largest marker deck reads: well above a
// marker that holds the longest path the system takes.
const placedMarkerLimit = 8 << 10

// placedServerKey and placedSocketKey begin the marker's second line, the
// server process, and its third, the socket.
const (
	placedServerKey = "SERVER="
	placedSocketKey = "SOCKET="
)

// ClientFor is the Client a deck process uses for the server on socket. It is
// the server named by -L, except in a pane of a server with that very name
// that lies elsewhere: there it is the pane's own server, as long as the
// process has the server's TMUX_TMPDIR, so that `deck -ctl` in the pane finds
// it (a hook uses HookClientFor). A process that was given another TMUX_TMPDIR
// asked for another server and gets that one. ClientFor itself runs no tmux:
// the first command that needs a server decides which of the two it is
// (located), and each later one checks that the decision still holds.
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

// HookClientFor is the Client of a hook, a process of the agent in the pane.
// Its server is the one that holds its pane, so for a same-named server that
// lies elsewhere than its name leads to that server's own answer decides, not
// the marker, the hook's TMUX_TMPDIR (a profile may set one for the pane) or a
// server that answers where the name leads. Only when the pane's server is
// gone, also when another one has taken its socket, is it the one named by -L.
func HookClientFor(socket string) Client {
	client := ClientFor(socket, false)
	if client.candidate != nil {
		client.candidate.isHooks = true
		if fields := strings.Split(os.Getenv("TMUX"), ","); len(fields) >= 3 {
			client.candidate.pid = fields[len(fields)-2]
		}
	}
	return client
}

// paneServerCandidate is a pane's server that has the name the Client was
// given and lies elsewhere than that name leads to. Copies of the Client share
// it, and so the answer.
type paneServerCandidate struct {
	path string
	// isHooks is whether the Client is a hook's (HookClientFor), and pid the
	// process that TMUX says is the server of the hook's pane.
	isHooks bool
	pid     string
	// answer is the last one a server at path gave; nil before the first.
	answer atomic.Pointer[serverAnswer]
}

// serverAnswer is whether the server process instance is the one a Client is
// for. It says nothing about another process on the same socket.
type serverAnswer struct {
	instance string
	isOurs   bool
}

// located is this Client with its server decided: the pane's own by path, or
// the one named by -L. Every command decides again, from what runs now, so a
// Client that is kept reaches the server a new one would. For a hook, and
// where neither the marker nor an answering -L server decides it
// (decidedUnasked), the pane's server is asked, once for each server process.
// All of it lasts at most until ctx ends, so a command and the question before
// it share the command's one bound. A server that did not answer in time
// decides nothing: the caller gets the error, never a Client for what may be
// the wrong server, and the next command asks again.
func (c Client) located(ctx context.Context) (Client, error) {
	candidate := c.candidate
	if candidate == nil {
		return c, nil
	}
	bounded, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	c.candidate = nil
	own := c
	own.socketPath = candidate.path
	var isOurs, decided bool
	if !candidate.isHooks {
		isOurs, decided = c.decidedUnasked(candidate.path)
	}
	if !decided {
		var err error
		if isOurs, err = candidate.asked(bounded, own); err != nil {
			return Client{}, err
		}
	}
	if isOurs {
		return own, nil
	}
	return c, nil
}

// asked is what the server at the candidate's path, which own reaches, answers
// to whether it is the one the Client is for. The answer is kept for the
// server process that gave it; one whose process cannot be told is asked each
// time. The process is told before it is asked: were it replaced in between,
// the answer would be kept for the process that is gone.
func (p *paneServerCandidate) asked(ctx context.Context, own Client) (bool, error) {
	instance, unknown := serverInstance(ctx, p.path)
	if known := p.answer.Load(); unknown == nil && known != nil && known.instance == instance {
		return known.isOurs, nil
	}
	ask := own.hasTemporaryDirectory
	if p.isHooks {
		ask = own.isProcess(p.pid)
	}
	isOurs, err := ask(ctx)
	if cutShort(err) {
		return false, err
	}
	// tmux exits with an error where no server answers.
	isOurs = isOurs && err == nil
	if unknown == nil {
		p.answer.Store(&serverAnswer{instance: instance, isOurs: isOurs})
	}
	return isOurs, nil
}

// hasTemporaryDirectory asks this Client's server whether its TMUX_TMPDIR is
// this process's.
func (c Client) hasTemporaryDirectory(ctx context.Context) (bool, error) {
	global, err := c.globalEnvironment(ctx)
	return err == nil && sameTemporaryDirectory(environList(global)), err
}

// isProcess is the question to this Client's server whether it is the process
// pid. An empty pid is any.
func (c Client) isProcess(pid string) func(context.Context) (bool, error) {
	return func(ctx context.Context) (bool, error) {
		output, err := c.run(ctx, "display-message", "-p", "#{pid}")
		return err == nil && (pid == "" || strings.TrimSpace(string(output)) == pid), err
	}
}

// decidedUnasked decides, where it can without a word to the server at path,
// whether that server is the one this Client is for. It is when deck marked
// that very server as placed for this process's TMUX_TMPDIR. Otherwise a
// server that answers where the name leads is the one this process asked for,
// and the other is left alone: it may be the server a launch would take an
// environment from, which a launch onto a running server never reads. Nothing
// here waits for a server to answer, so one that is stuck at path does not hold
// up a command that is not for it.
func (c Client) decidedUnasked(path string) (isOurs, decided bool) {
	if markedFor(path, os.Getenv(temporaryDirectoryVariable)) {
		return true, true
	}
	return false, c.listens()
}

// listens reports whether a server listens on this Client's socket, also one
// that does not answer.
func (c Client) listens() bool {
	path, err := c.socketPath, error(nil)
	if path == "" {
		path, err = labelSocketPath(c.Socket)
	}
	return err == nil && listening(path)
}

// placedDirectory is the first line of the marker of a server given directory
// as its TMUX_TMPDIR; an empty one is an absent one.
func placedDirectory(directory string) string {
	return temporaryDirectoryVariable + "=" + directory + "\n"
}

// placedMarker is what the marker of the server process instance, given
// directory as its TMUX_TMPDIR and seen to listen on the socket file, holds.
func placedMarker(directory, instance, file string) string {
	return placedDirectory(directory) + placedServerKey + instance + "\n" + placedSocketKey + file + "\n"
}

// readMarker is the server process and the socket file of the marker beside
// path, when it is one of a server given directory as its TMUX_TMPDIR.
func readMarker(path, directory string) (instance, file string, ok bool) {
	marker, ok := markerContent(path + placedMarkerSuffix)
	if !ok {
		return "", "", false
	}
	lines, ok := strings.CutPrefix(string(marker), placedDirectory(directory)+placedServerKey)
	instance, lines, _ = strings.Cut(lines, "\n")
	file, _ = strings.CutPrefix(strings.TrimSuffix(lines, "\n"), placedSocketKey)
	return instance, file, ok
}

// markerContent is what the marker file name holds. Only a regular file of at
// most placedMarkerLimit bytes is one; it is opened without following a link
// and without blocking, so that nothing put in its place holds up deck.
func markerContent(name string) ([]byte, bool) {
	marker, err := os.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0) //nolint:gosec // G304: beside the socket TMUX names to this process; only compared
	if err != nil {
		return nil, false
	}
	defer func() { _ = marker.Close() }()
	if info, err := marker.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, false
	}
	content, err := io.ReadAll(io.LimitReader(marker, placedMarkerLimit+1))
	return content, err == nil && len(content) <= placedMarkerLimit
}

// writeMarker puts the marker beside path in one step, so that a reader never
// sees a part of it.
func writeMarker(path, content string) error {
	next := path + placedMarkerSuffix + "." + strconv.Itoa(os.Getpid())
	defer func() { _ = os.Remove(next) }()
	if err := os.WriteFile(next, []byte(content), 0o600); err != nil { //nolint:gosec // G703: beside the socket deck itself placed or TMUX names to this process
		return err
	}
	return os.Rename(next, path+placedMarkerSuffix)
}

// sameSocketFile is the socket file at path if it is still the one before, and
// empty if it changed, so that nothing learned in between is said of it.
func sameSocketFile(path, before string) string {
	if socketFile(path) != before {
		return ""
	}
	return before
}

// isSocketFile reports whether the file at path is the one that socketFile
// named file; an empty name is none.
func isSocketFile(path, file string) bool {
	return file != "" && socketFile(path) == file
}

// markedFor reports whether the server that listens at path now is marked as
// placed with directory as its TMUX_TMPDIR. A marker left by a server that
// has stopped does not mark the one that took its path, which is then not
// even connected to. A connection tells which process listens. When the queue
// at path is full, so that a connection tells nothing, the marker holds for
// the very socket file it names, and for another one only when the kernel
// tells that the marked process listens on it: another process may have taken
// the path, or the place a link at the path leads to, while the marked one
// still runs. The marker then keeps the socket that process was found on, also
// one it made anew.
func markedFor(path, directory string) bool {
	marked, file, ok := readMarker(path, directory)
	pid, runs := runningInstance(marked)
	if !ok || !runs {
		return false
	}
	before := socketFile(path)
	instance, err := instanceNow(path)
	if queueMayBeFull(err) && (isSocketFile(path, file) || holdsSocketAt(pid, path)) {
		instance, err = marked, nil
	}
	if err != nil || instance != marked {
		return false
	}
	keepSocketFile(path, directory, marked, file, sameSocketFile(path, before))
	return true
}

// keepSocketFile has the marker beside path, which names the socket file, name
// now instead, on which its server was just found; an empty now is unknown.
// Not to keep it costs only this knowledge, once the server is busy.
func keepSocketFile(path, directory, instance, file, now string) {
	if now != "" && now != file {
		_ = writeMarker(path, placedMarker(directory, instance, now))
	}
}

// markPlaced writes the marker of the server this Client has just started by
// path. It waits for a server that takes no connection yet only until ctx ends,
// the bound of the invocation that started the server; when that is over
// already it tries once, without waiting. A server whose process cannot be told
// stays unmarked, and so is asked.
func (c Client) markPlaced(ctx context.Context) error {
	if c.markDirectory == nil {
		return nil
	}
	before := socketFile(c.socketPath)
	instance, err := serverInstance(ctx, c.socketPath)
	if err != nil {
		return nil
	}
	file := sameSocketFile(c.socketPath, before)
	if err := writeMarker(c.socketPath, placedMarker(*c.markDirectory, instance, file)); err != nil {
		return fmt.Errorf("mark the tmux socket: %w", err)
	}
	return nil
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
// while the new server keeps nothing of the pane's TMUX_TMPDIR. The marker
// beside that socket says so once the server runs (markPlaced); an earlier
// server's marker is removed, and a server started by name has none.
func (c Client) placedForLaunch(environ []string) (Client, error) {
	if c.socketPath != "" {
		return c, nil
	}
	path, err := labelSocketPath(c.Socket)
	if err == nil {
		_ = os.Remove(path + placedMarkerSuffix)
	}
	if sameTemporaryDirectory(environ) {
		return c, nil
	}
	if err != nil {
		return Client{}, err
	}
	if err := prepareSocketDirectory(filepath.Dir(path)); err != nil {
		return Client{}, err
	}
	directory, _ := lookupEntry(environ, temporaryDirectoryVariable)
	c.socketPath, c.markDirectory = path, &directory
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
