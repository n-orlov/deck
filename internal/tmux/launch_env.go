package tmux

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// The environment of a tmux server that deck starts (SPEC §9.1). A tmux
// server keeps the environment of the client that started it, and every later
// pane inherits it, so a launch chooses that environment rather than handing
// on whatever the calling process happens to hold.

// paneVariables are the variables deck sets on a pane for that pane alone. A
// server deck starts never holds them, and a launch removes them from the
// global environment of a server that is already running. The list is closed.
var paneVariables = []string{
	"DECK_HOME", "DECK_PROFILE", "DECK_LAUNCH_GENERATION",
	"DECK_SESSION_ID", "DECK_SESSION_NAME", "DECK_SESSION_SLUG", "DECK_SESSION_CWD",
	"DECK_SESSION_AGENT", "DECK_SESSION_GROUP", "DECK_SESSION_PROFILE",
	"DECK_SESSION_CONVERSATION_ID", "DECK_SESSION_LAUNCH_KIND",
}

// ErrPaneServerUnreadable refuses a launch from a deck pane that would start a
// server while the environment of the pane's own server cannot be read. It
// carries no path, value or tmux output.
var ErrPaneServerUnreadable = errors.New("cannot read the environment of the tmux server that TMUX names, so no tmux server was started")

// forLaunch is the Client and the process environment of a launch's commands
// that can start a server, start-server and new-session. On a server that is
// already running they are this Client and this process's own environment
// without the pane variables; no other server's environment is taken.
func (c Client) forLaunch(ctx context.Context) (Client, []string, error) {
	c, err := c.located(ctx)
	if err != nil {
		return Client{}, nil, ErrPaneServerUnreadable
	}
	if c.serverExists(ctx) {
		return c, withoutPaneVariables(os.Environ()), nil
	}
	environ, err := c.newServerEnvironment(ctx)
	if err != nil {
		return Client{}, nil, err
	}
	launcher, err := c.placedForLaunch(environ)
	return launcher, environ, err
}

// serverExists reports whether this Client, whose server is decided (located),
// has one, so that a launch starts none. A server that listens and does not
// answer is one too: the launch fails on it, and reads no other server.
func (c Client) serverExists(ctx context.Context) bool {
	return c.ServerRunning(ctx) || c.listens()
}

// newServerEnvironment is the environment the server a launch starts gets. A
// deck that runs in a deck pane takes the global environment of the pane's own
// server, so nothing the pane's profile, pre_launch or agent added is handed
// on; any other deck uses its own. Both lose the pane variables.
// DECK_TMUX_SOCKET alone is the launching deck's own, or absent when it has
// none, so that a hook in a new pane finds its server. TMUX_TMPDIR is no
// exception: placedForLaunch and ClientFor deal with one that differs.
func (c Client) newServerEnvironment(ctx context.Context) ([]string, error) {
	source := os.Environ()
	if socket, inPane := paneServerSocket(); inPane {
		if socket == "" {
			return nil, ErrPaneServerUnreadable
		}
		paneServer := c
		paneServer.socketPath = socket
		global, err := paneServer.globalEnvironment(ctx)
		if err != nil {
			return nil, ErrPaneServerUnreadable
		}
		source = environList(global)
	}
	environ := withoutVariables(withoutPaneVariables(source), "DECK_TMUX_SOCKET")
	if socket := os.Getenv("DECK_TMUX_SOCKET"); socket != "" {
		environ = append(environ, "DECK_TMUX_SOCKET="+socket)
	}
	return environ, nil
}

// LaunchVariable answers one variable from the environment this client's
// server has, or, when none runs, will get when a launch starts it. A pane
// variable, a key that environment does not hold and a key of an environment
// that cannot be read are all absent, and so is every key when it cannot be
// decided in time which server is this client's.
func (c Client) LaunchVariable(ctx context.Context, key string) (string, bool) {
	if slices.Contains(paneVariables, key) {
		return "", false
	}
	c, err := c.located(ctx)
	if err != nil {
		return "", false
	}
	if global, err := c.globalEnvironment(ctx); err == nil {
		value, ok := global[key]
		return value, ok
	}
	if c.serverExists(ctx) {
		return "", false
	}
	environ, err := c.newServerEnvironment(ctx)
	if err != nil {
		return "", false
	}
	return lookupEntry(environ, key)
}

// lookupEntry answers key from a list of NAME=value entries.
func lookupEntry(environ []string, key string) (string, bool) {
	for _, entry := range environ {
		if name, value, ok := strings.Cut(entry, "="); ok && name == key {
			return value, true
		}
	}
	return "", false
}

// paneServerSocket is the socket of the server TMUX names, and whether this
// process runs in a deck pane: DECK_SESSION_ID and TMUX both set and not
// empty. TMUX is "<socket path>,<server pid>,<session>".
func paneServerSocket() (string, bool) {
	socket := os.Getenv("TMUX")
	if socket == "" || os.Getenv("DECK_SESSION_ID") == "" {
		return "", false
	}
	for range 2 {
		if comma := strings.LastIndexByte(socket, ','); comma >= 0 {
			socket = socket[:comma]
		}
	}
	return socket, true
}

// globalEnvironment reads the whole global environment of this Client's
// server. It asks for the shell-quoted form (-s), the only one in which a value
// holding a newline reads back as one value, and tells tmux that the client
// speaks UTF-8, without which a non-ASCII byte is printed as `_`. It never
// starts a server.
func (c Client) globalEnvironment(ctx context.Context) (map[string]string, error) {
	commandCtx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	cmd := c.command(commandCtx, "show-environment", "-gs")
	cmd.Env = append(os.Environ(), "LC_ALL=C.UTF-8")
	output, err := cmd.CombinedOutput()
	if err != nil {
		// The output is left out: it may hold part of the environment.
		return nil, fmt.Errorf("tmux show-environment -gs: %w", err)
	}
	return parseShellEnvironment(string(output))
}

// parseShellEnvironment reads `show-environment -gs` output: one
// `NAME="value"; export NAME;` record for each variable, a value's newlines
// included as they are, and `unset NAME;` for a name marked for removal.
func parseShellEnvironment(output string) (map[string]string, error) {
	environment := map[string]string{}
	for output != "" {
		if line, rest, ok := strings.Cut(output, "\n"); ok && isUnsetRecord(line) {
			output = rest
			continue
		}
		name, quoted, ok := strings.Cut(output, `="`)
		if !ok {
			return nil, errors.New("unreadable tmux environment record")
		}
		value, rest, err := unquoteShellValue(quoted)
		if err != nil {
			return nil, err
		}
		rest, ok = strings.CutPrefix(rest, "; export "+name+";\n")
		if !ok {
			return nil, errors.New("unreadable tmux environment record")
		}
		environment[name], output = value, rest
	}
	return environment, nil
}

func isUnsetRecord(line string) bool {
	return strings.HasPrefix(line, "unset ") && strings.HasSuffix(line, ";") && !strings.Contains(line, "=")
}

// shellEscapes are the characters tmux writes as a letter after a backslash
// (3.5a does; later releases print the byte itself).
var shellEscapes = map[byte]byte{'a': '\a', 'b': '\b', 'f': '\f', 'n': '\n', 'r': '\r', 't': '\t', 'v': '\v'}

// unquoteShellValue reads a double-quoted value up to its closing quote and
// returns it with what follows the quote.
func unquoteShellValue(quoted string) (value, rest string, err error) {
	var decoded strings.Builder
	for i := 0; i < len(quoted); i++ {
		switch quoted[i] {
		case '"':
			return decoded.String(), quoted[i+1:], nil
		case '\\':
			char, width, err := unescapeShell(quoted[i+1:])
			if err != nil {
				return "", "", err
			}
			decoded.WriteByte(char)
			i += width
		default:
			decoded.WriteByte(quoted[i])
		}
	}
	return "", "", errors.New("unterminated tmux environment value")
}

// unescapeShell decodes what follows a backslash and reports how many bytes it
// used.
func unescapeShell(after string) (byte, int, error) {
	if after == "" {
		return 0, 0, errors.New("unterminated tmux environment value")
	}
	if strings.IndexByte("\\\"$`", after[0]) >= 0 {
		return after[0], 1, nil
	}
	if char, ok := shellEscapes[after[0]]; ok {
		return char, 1, nil
	}
	if len(after) >= 3 {
		if code, err := strconv.ParseUint(after[:3], 8, 8); err == nil {
			return byte(code), 3, nil
		}
	}
	return 0, 0, errors.New("unknown escape in a tmux environment value")
}

func environList(environment map[string]string) []string {
	list := make([]string, 0, len(environment))
	for name, value := range environment {
		list = append(list, name+"="+value)
	}
	sort.Strings(list)
	return list
}

func withoutPaneVariables(environ []string) []string {
	return withoutVariables(environ, paneVariables...)
}

// withoutVariables is a copy of environ without the named variables. It is
// never nil: exec reads a nil environment as this process's own.
func withoutVariables(environ []string, names ...string) []string {
	kept := make([]string, 0, len(environ))
	for _, entry := range environ {
		name, _, _ := strings.Cut(entry, "=")
		if !slices.Contains(names, name) {
			kept = append(kept, entry)
		}
	}
	return kept
}
