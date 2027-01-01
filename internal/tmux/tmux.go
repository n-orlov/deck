package tmux

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// MinimumMajor and MinimumMinor are the oldest supported tmux release.
const (
	MinimumMajor = 3
	MinimumMinor = 2
)

var (
	versionPattern     = regexp.MustCompile(`^tmux ([0-9]+)\.([0-9]+)`) // tmux 3.5a, tmux 3.2
	paneIDPattern      = regexp.MustCompile(`^%[0-9]+$`)
	captureLinePattern = regexp.MustCompile(`^(?:-|[-]?[0-9]+)$`)
)

// Client runs tmux exclusively against deck's configured private socket.
// Binary defaults to "tmux" and Timeout defaults to five seconds. Mouse
// mirrors config.toml's top-level tmux_mouse key (SPEC §6.5/§11.8): whether
// Bootstrap turns on tmux's own `mouse` server option on deck's private
// socket. It defaults to Go's zero value (false, i.e. tmux's own default)
// like every other Client field -- callers that want it on must set it
// explicitly from a resolved config.Settings, the same way Socket is never
// implicitly config.DefaultSocket here either.
type Client struct {
	Binary  string
	Socket  string
	Timeout time.Duration
	Mouse   bool
	// socketPath, when set, is the server's socket by path (-S) in place of
	// the name Socket gives it (-L); see socket_path.go for when they differ.
	socketPath string
	// candidate, when set, is a server by path that may be the one Socket
	// names; the first command decides (ClientFor, located).
	candidate *paneServerCandidate
	// markDirectory, when set, is the TMUX_TMPDIR a server this launch starts
	// by path gets, to be written beside its socket (markPlaced).
	markDirectory *string
}

// Version is the parsed tmux version reported by `tmux -V`.
type Version struct {
	Major int
	Minor int
	Raw   string
}

// Launch describes the one-pane tmux session deck creates for a durable row.
// Command is an argv, not a shell string; tmux receives it after a literal --.
type Launch struct {
	Slug    string
	CWD     string
	Command []string
	Env     map[string]string
}

// Session is the liveness information returned by List.
type Session struct {
	Name  string
	Panes []Pane
}

// Pane is a deliberately small set of facts that reconciliation needs from
// tmux. All fields are read from tmux format strings, never inferred locally.
type Pane struct {
	ID         string
	PID        int
	Dead       bool
	DeadStatus *int
	// Width and Height are the pane's real terminal geometry (tmux's
	// pane_width/pane_height), independent of how much of it capture-pane
	// actually returns for a given row (trailing blank lines/columns are
	// trimmed by tmux). The §11.7 crop (task 018) needs this to state the
	// real geometry ("45×22 of 120×40") rather than inferring it from
	// however much non-blank content happened to be captured.
	Width, Height int
	// WindowActivity is the pane's window_activity: the Unix time in whole
	// seconds of the window's last output. 0 when tmux reports none.
	WindowActivity int64
}

// CaptureOptions describes an explicit tmux pane range. Line positions use
// tmux's capture-pane notation: integers are relative to the top of the visible
// pane, negative integers address history, and "-" means the beginning (for
// StartLine) or end (for EndLine) of the available pane contents. Including
// escape sequences is useful for replay; crash tails should leave it false.
type CaptureOptions struct {
	StartLine              string
	EndLine                string
	IncludeEscapeSequences bool
	// PreserveTrailingBlankLines is tmux's `-N`: without it, tmux trims
	// trailing spaces from each line and the pane's own trailing blank
	// lines before returning them, which silently discards
	// background-styled blank cells (a filled row whose only content is
	// its own background colour looks, character-for-character, exactly
	// like an empty one). PRD phase3b II-18's seed capture always sets
	// this; ordinary crash-tail/preview reads normally leave it unset.
	PreserveTrailingBlankLines bool
}

func (v Version) String() string { return v.Raw }

// Supported reports whether this release meets deck's tmux contract.
func (v Version) Supported() bool {
	return v.Major > MinimumMajor || (v.Major == MinimumMajor && v.Minor >= MinimumMinor)
}

func (c Client) binary() string {
	if c.Binary == "" {
		return "tmux"
	}
	return c.Binary
}

func (c Client) timeout() time.Duration {
	if c.Timeout <= 0 {
		return 5 * time.Second
	}
	return c.Timeout
}

// command is a tmux invocation: the exec.Cmd plus the context that bounds it,
// whose CombinedOutput reads the output the way combinedOutput below does.
type command struct {
	*exec.Cmd
	ctx context.Context
}

// command decides which server the Client is for within ctx, when that is still
// open; a server that cannot be decided in time fails the command as one that
// ran out of ctx, and nothing is run.
func (c Client) command(ctx context.Context, args ...string) *command {
	client, undecided := c.located(ctx)
	flag, server := "-L", c.Socket
	if client.socketPath != "" {
		flag, server = "-S", client.socketPath
	}
	cmd := exec.CommandContext(ctx, c.binary(), append([]string{flag, server}, args...)...) //nolint:gosec // G204: the tmux binary is the Client's own configuration; the server is its socket, or the one TMUX names to this process
	// A cancelled command is not waited for: a descendant that still holds
	// its output pipe open must not keep the caller past its cancellation.
	cmd.WaitDelay = cancelledCommandGrace
	if undecided != nil {
		cmd.Err = undecided
	}
	return &command{Cmd: cmd, ctx: ctx}
}

// cancelledCommandGrace is how long a command whose context has ended may take
// to release its output pipes after it was killed. It applies only after
// cancellation, so it never lengthens a command that is still within its bound.
const cancelledCommandGrace = 20 * time.Millisecond

// CombinedOutput runs the command and returns its stdout and stderr together,
// as exec.Cmd.CombinedOutput does, with one difference that the grace above
// needs: exec starts its WaitDelay timer when the child exits as well as when
// the context ends, so a host that does not schedule the goroutine copying a
// finished child's output within the grace made a call that had succeeded
// within its bound fail with exec.ErrWaitDelay (and, in a reconcile pass, end
// the loop). The output here is read through a pipe the command owns and is
// waited for to the end for as long as the context lives; only a context that
// has ended starts the grace, so ErrWaitDelay means a cancelled command whose
// output pipe a descendant still held, and never anything else.
func (c *command) CombinedOutput() ([]byte, error) {
	if c.Stdout != nil || c.Stderr != nil {
		return nil, errors.New("tmux: Stdout or Stderr already set")
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer func() { _ = reader.Close() }()
	c.Stdout, c.Stderr = writer, writer
	if err := c.Start(); err != nil {
		_ = writer.Close()
		return nil, err
	}
	_ = writer.Close()
	var output bytes.Buffer
	copied := make(chan error, 1)
	go func() {
		_, copyErr := io.Copy(&output, reader)
		copied <- copyErr
	}()
	waitErr := c.Wait()
	var copyErr error
	select {
	case copyErr = <-copied:
	case <-c.ctx.Done():
		_ = reader.SetReadDeadline(time.Now().Add(cancelledCommandGrace))
		copyErr = <-copied
	}
	switch {
	case waitErr != nil:
		return output.Bytes(), waitErr
	case errors.Is(copyErr, os.ErrDeadlineExceeded):
		return output.Bytes(), exec.ErrWaitDelay
	default:
		return output.Bytes(), copyErr
	}
}

func (c Client) run(ctx context.Context, args ...string) ([]byte, error) {
	return c.runIn(ctx, nil, args...)
}

// runIn is run with the tmux client's process environment given; nil is this
// process's own. Its error never carries the arguments (runError).
func (c Client) runIn(ctx context.Context, environ []string, args ...string) ([]byte, error) {
	commandCtx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	cmd := c.command(commandCtx, args...)
	cmd.Env = environ
	output, err := cmd.CombinedOutput()
	if err != nil {
		return output, runError(c.Socket, args, err, output)
	}
	return output, nil
}

// runWithStdin is run's twin for a command that reads its payload from
// stdin instead of argv -- PRD II-36's whole point is that ONLY this
// shape (used by send.go's load-buffer streaming) has no length ceiling
// at all, unlike every argv-based command tmux accepts, which is capped
// by tmux's own ~16 KiB internal command-string limit (see send.go's
// literalChunkBytes/hexChunkArgs doc comments) long before the OS's much
// larger ARG_MAX would ever matter. This helper is deliberately generic
// (it never hardcodes a command name), so it does not itself need to be
// added to dispatch_test.go's per-file send-primitive allowlist -- only
// the call site that actually names "load-buffer" does, and that call
// site lives in send.go, which is already allowlisted.
func (c Client) runWithStdin(ctx context.Context, stdin io.Reader, args ...string) error {
	commandCtx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	cmd := c.command(commandCtx, args...)
	cmd.Stdin = stdin
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("tmux -L %s %s: %w: %s", c.Socket, strings.Join(args, " "), err, strings.TrimSpace(string(output)))
	}
	return nil
}

func sessionName(slug string) (string, error) {
	if !regexp.MustCompile(`^[a-z0-9_-]+$`).MatchString(slug) {
		return "", fmt.Errorf("invalid session slug %q; use only lowercase letters, digits, _ and -", slug)
	}
	return "deck_" + slug, nil
}

// SessionName is sessionName exported: task 061 (PRD Part II §11.9 onward)
// needs the WINDOW-scoped target -- the deck_<slug> session name -- for
// every geometry/ownership call (CaptureWindowGeometry, FitWindowToPane,
// ClaimWindowOwnership, RestoreWindowGeometry all address the window this
// names, never the pane id PreviewPane returns), and internal/tui is
// outside this package.
func SessionName(slug string) (string, error) {
	return sessionName(slug)
}

func environmentArgs(environment map[string]string) ([]string, error) {
	keys := make([]string, 0, len(environment))
	for key := range environment {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	args := make([]string, 0, len(keys)*2)
	for _, key := range keys {
		value := environment[key]
		if key == "" || strings.ContainsAny(key, "=\x00") || strings.Contains(value, "\x00") {
			return nil, fmt.Errorf("invalid environment variable %q", key)
		}
		args = append(args, key, value)
	}
	return args, nil
}

// Discover verifies that tmux is installed and that its version supports the
// server options deck needs. It intentionally does not include -L: `tmux -V`
// never connects to or creates a server.
func (c Client) Discover(ctx context.Context) (Version, error) {
	checkCtx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	output, err := exec.CommandContext(checkCtx, c.binary(), "-V").CombinedOutput() //nolint:gosec // G204: the tmux binary is the Client's own configuration, argv is the fixed -V
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			return Version{}, fmt.Errorf("tmux is required but was not found on PATH; install tmux %d.%d or newer: %w", MinimumMajor, MinimumMinor, err)
		}
		return Version{}, fmt.Errorf("run tmux -V: %w: %s", err, strings.TrimSpace(string(output)))
	}
	text := strings.TrimSpace(string(output))
	match := versionPattern.FindStringSubmatch(text)
	if match == nil {
		return Version{}, fmt.Errorf("unrecognized tmux version %q; deck requires tmux %d.%d or newer", text, MinimumMajor, MinimumMinor)
	}
	major, _ := strconv.Atoi(match[1])
	minor, _ := strconv.Atoi(match[2])
	version := Version{Major: major, Minor: minor, Raw: text}
	if !version.Supported() {
		return Version{}, fmt.Errorf("tmux %s is too old; deck requires tmux %d.%d or newer", text, MinimumMajor, MinimumMinor)
	}
	return version, nil
}

// Create makes exactly one detached tmux session named deck_<slug>, with one
// pane in CWD running Command. Environment is passed to that initial process
// and mirrored into the session for any future pane.
func (c Client) Create(ctx context.Context, launch Launch) (Session, error) {
	name, env, err := c.validateLaunch(launch)
	if err != nil {
		return Session{}, err
	}
	launcher, environ, err := c.forLaunch(ctx)
	if err != nil {
		return Session{}, err
	}
	if err := launcher.bootstrap(ctx, environ); err != nil {
		return Session{}, err
	}
	// The session's own environment table (task 501) is mirrored via
	// new-session's own -e, one flag per variable, so it lands as part of
	// this single new-session call -- atomically with session creation --
	// rather than via a separate set-environment call issued afterwards.
	// The previous code ran set-environment in a follow-up loop once
	// new-session had already returned; when Command exits essentially
	// instantly (e.g. a failing pre_launch, crash.feature:46), the
	// reconciler goroutine (reconcile.go) can observe the dead pane and
	// Kill the very same session on its next tick before that follow-up
	// loop finishes -- independent of tmux's own remain-on-exit, which
	// only decides whether the pane is retained, never whether deck's own
	// reconciler leaves the session alone. That surfaced as "no such
	// session" and aborted the whole create; see
	// docs/reports/phase3g-501-create-env-race/ for the red/green repro.
	// -e is available because deck's documented minimum tmux is 3.2 and -e
	// was added in 3.0. There is deliberately no fallback/tolerance here:
	// an -e failure still fails Create exactly as before, it just cannot
	// lose the environment-mirroring race against a concurrent reconciler
	// anymore because there is no longer a second, later call for that
	// race to have a window in.
	//
	// The session's pane facts come back from that same call too (-P -F),
	// never from a second, later list-panes: the reconciler can Kill a
	// session whose command exited instantly the moment new-session returns,
	// and a follow-up read would then fail with "no current target" and
	// abort a create that had in fact succeeded
	// (TestCreateRacesConcurrentReconcilerKill).
	args := newSessionArgs(name, env, launch)
	// From a deck pane the client's environment is the pane's, so the session
	// takes none of the update-environment variables from it (R546).
	if _, inPane := paneServerSocket(); inPane {
		args = slices.Insert(args, 1, "-E")
	}
	output, err := launcher.runIn(ctx, environ, args...)
	if err != nil {
		// Bare: the session's name holds the slug, an env value of this very
		// command (runError).
		return Session{}, err
	}
	return sessionFromPaneFacts(name, string(output))
}

// validateLaunch checks everything Create can refuse before it touches tmux, in
// the order Create always checked it, and returns the session name and the
// environment as key/value pairs.
func (c Client) validateLaunch(launch Launch) (string, []string, error) {
	if c.Socket == "" {
		return "", nil, errors.New("tmux socket name is required")
	}
	name, err := sessionName(launch.Slug)
	if err != nil {
		return "", nil, err
	}
	if launch.CWD == "" {
		return "", nil, errors.New("session working directory is required")
	}
	if len(launch.Command) == 0 || launch.Command[0] == "" {
		return "", nil, errors.New("session command is required")
	}
	env, err := environmentArgs(launch.Env)
	if err != nil {
		return "", nil, err
	}
	return name, env, nil
}

// newSessionArgs is Create's one new-session argv: it prints the new pane's
// facts (-P -F paneFactsFormat), the session's environment is mirrored with
// -e (one flag per variable) and also passed to the initial process through
// env(1).
func newSessionArgs(name string, env []string, launch Launch) []string {
	args := []string{"new-session", "-d", "-P", "-F", paneFactsFormat, "-s", name}
	for key, value := range pairs(env) {
		args = append(args, "-e", key+"="+value)
	}
	args = append(args, "-c", launch.CWD, "--", "env")
	for key, value := range pairs(env) {
		args = append(args, key+"="+value)
	}
	args = append(args, launch.Command...)
	return args
}

// exactSessionTarget is the target-session argument that names the session name
// and no other: without the "=" tmux takes a name that no session has as the
// prefix of one that does, so deck_work would reach deck_work-2.
func exactSessionTarget(name string) string { return "=" + name }

// SetEnvironment mirrors exactly one key/value into a deck-owned tmux
// session's own environment table via `set-environment -t`. This updates
// what tmux itself remembers for the session (visible via
// `show-environment -t`, and inherited by any FUTURE pane tmux starts in
// it) -- it never reaches into an already-running pane's process, which
// keeps whatever environment it inherited when it started. Callers that
// need the change to actually take effect in the live pane must kill and
// relaunch it with the new value (task 022's `R`); this method by itself
// makes no such claim.
func (c Client) SetEnvironment(ctx context.Context, slug, key, value string) error {
	if c.Socket == "" {
		return errors.New("tmux socket name is required")
	}
	name, err := sessionName(slug)
	if err != nil {
		return err
	}
	if key == "" || strings.ContainsAny(key, "=\x00") || strings.Contains(value, "\x00") {
		return fmt.Errorf("invalid environment variable %q", key)
	}
	_, err = c.run(ctx, "set-environment", "-t", exactSessionTarget(name), key, value)
	return err
}

// SetSessionVariable is SetEnvironment for the session named exactly
// deck_<slug>, never one whose name only starts with that: a row with no tmux
// session of its own must not write into another row's. live is false, with no
// error, when there is no such session. The error never carries the value.
func (c Client) SetSessionVariable(ctx context.Context, slug, key, value string) (live bool, err error) {
	name, err := sessionName(slug)
	if err != nil {
		return false, err
	}
	target := exactSessionTarget(name)
	if _, err = c.run(ctx, setEnvironmentArgs(target, key, value)...); err == nil {
		return true, nil
	}
	// The message of a failed set has every value masked, so it says nothing
	// about the session: ask.
	if _, absent := c.run(ctx, "has-session", "-t", target); absent != nil && IsTargetAbsent(absent) {
		return false, nil
	}
	return true, err
}

// setEnvironmentArgs is the set-environment command that stores value as it is.
// An argument that ends in ";" ends tmux's command there, so such a value is
// given as a format (-F) that expands to it, "#" and the last ";" written by
// their character codes.
func setEnvironmentArgs(target, key, value string) []string {
	if !strings.HasSuffix(value, ";") {
		return []string{"set-environment", "-t", target, key, value}
	}
	format := strings.ReplaceAll(strings.TrimSuffix(value, ";"), "#", "#{a:35}") + "#{a:59}"
	return []string{"set-environment", "-F", "-t", target, key, format}
}

// SendKeys types literal text into a deck-owned session's single pane,
// exactly as a user typing at the keyboard would, followed by Enter to
// submit it as a command line. `-l` sends the text literally (no key-name
// translation, so `=`/`$`/quotes in an exported value reach the shell
// unmodified) and Enter is sent as its own key name in a second call,
// mirroring how a real keystroke sequence separates typed text from the
// key that submits it. It is used only by task 023's inject-instead path
// to run `export KEY=value` in an already-running shell session's pane --
// never to drive any coding agent's own input, and never anything but
// this one line.
//
// PRD II-30 (task 052) forbids ever dispatching BY the session name --
// this is exactly the hazard a renamed-then-reused session's impostor
// pane can silently absorb. SendKeys therefore never builds its own
// "-t" from the session name: it resolves the session's live pane id
// once (PreviewPane, the same lookup the read-only preview path already
// uses) and sends through a Dispatcher constructed on that pane id, so
// the real tmux command's target is always a verified pane id and any
// rename between resolution and send is caught as identity drift
// (ErrIdentityDrifted) rather than silently landing in an impostor.
//
// The literal payload itself goes through Dispatcher.SendLiteral (task
// 054/II-32), never a bare Send("send-keys", ...) built here -- that is
// the one place in this package permitted to assemble a literal
// send-keys argv, so this method and every later dispatch primitive stay
// on the single reviewed `-l --` code path.
func (c Client) SendKeys(ctx context.Context, slug, literal string) error {
	return c.sendLine(ctx, slug, literal)
}

// Bracketed-paste markers: a terminal app that has asked for bracketed paste
// reads what lies between them as pasted text, newlines included, instead of
// as keystrokes.
const (
	pasteStart = "\x1b[200~"
	pasteEnd   = "\x1b[201~"
)

// SendPasted types literal into a deck-owned session's single pane as one
// bracketed paste (`send-keys -l` of the text between the paste markers),
// followed by exactly one Enter that submits it. A newline in literal is part
// of the paste, never a submit. The caller has checked that the pane's agent
// reads a bracketed paste.
func (c Client) SendPasted(ctx context.Context, slug, literal string) error {
	return c.sendLine(ctx, slug, pasteStart+literal+pasteEnd)
}

// sendLine sends payload as literal text and then one Enter, through a
// Dispatcher on the session's verified pane id. It succeeds only when the pane
// had not ended when the Enter was sent. ctx bounds all that comes before the
// first key, the reads of the pane's identity included (ErrLineNotBegun); once
// that key is sent the line is finished, so it is never left half typed.
func (c Client) sendLine(ctx context.Context, slug, payload string) error {
	if c.Socket == "" {
		return errors.New("tmux socket name is required")
	}
	dispatcher, err := c.lineDispatcher(ctx, slug)
	if err != nil {
		return lineNotBegun(ctx, err)
	}
	if err := dispatcher.SendLiteral(ctx, payload); err != nil {
		err = fmt.Errorf("send keys to session %q: %w", slug, err)
		if !dispatcher.begun {
			return lineNotBegun(ctx, err)
		}
		return err
	}
	if err := dispatcher.Submit(ctx); err != nil {
		return fmt.Errorf("send Enter to session %q: %w", slug, err)
	}
	return nil
}

// lineDispatcher is a Dispatcher on the session's live pane, for one line.
func (c Client) lineDispatcher(ctx context.Context, slug string) (*Dispatcher, error) {
	pane, ok, err := c.PreviewPane(ctx, slug)
	if err != nil {
		return nil, fmt.Errorf("resolve pane for session %q: %w", slug, err)
	}
	if !ok {
		return nil, fmt.Errorf("send keys to session %q: no live pane", slug)
	}
	dispatcher, err := NewDispatcher(ctx, c, pane.ID)
	if err != nil {
		return nil, fmt.Errorf("send keys to session %q: %w", slug, err)
	}
	dispatcher.line = true
	return dispatcher, nil
}

// lineNotBegun is err, which came before a line's first key, as
// ErrLineNotBegun when ctx had ended by then.
func lineNotBegun(ctx context.Context, err error) error {
	if Ended(ctx) == nil {
		return err
	}
	return fmt.Errorf("%w: %w", ErrLineNotBegun, err)
}

// List returns only deck-owned sessions and their pane facts. A server with no
// sessions is a normal empty result. It is ONE `list-panes -a` process however
// many sessions exist: every pane line carries its session name, and the panes
// are grouped by session here, in the order tmux first reports each session.
func (c Client) List(ctx context.Context) ([]Session, error) {
	if c.Socket == "" {
		return nil, errors.New("tmux socket name is required")
	}
	list := []string{"list-panes", "-a", "-F", "#{session_name}|" + paneFactsFormat}
	output, err := c.run(ctx, list...)
	if err != nil && isServerShuttingDown(err) {
		// The server whose last pane just ended can drop a client while it
		// exits; asked again, it is gone (an empty view) or it answers.
		output, err = c.run(ctx, list...)
	}
	if err != nil {
		// A private server that was killed (or has never been bootstrapped) is
		// an empty liveness view, not a reason to start a replacement server.
		// A live server holding no session answers `list-panes -a` with "no
		// current target": it too is an empty view.
		if isEmptyServerView(err) {
			return []Session{}, nil
		}
		return nil, err
	}
	return groupPanesBySession(string(output))
}

// isServerShuttingDown reports a command the server dropped on its way out.
func isServerShuttingDown(err error) bool {
	message := err.Error()
	return strings.Contains(message, "server exited unexpectedly") || strings.Contains(message, "lost server")
}

// isEmptyServerView reports whether a failed `list-panes -a` means "no
// sessions" rather than a real failure: no server, no session, no current
// target, or a socket nobody listens on.
func isEmptyServerView(err error) bool {
	message := err.Error()
	return strings.Contains(message, "no server running") || strings.Contains(message, "no sessions") ||
		strings.Contains(message, "no current target") ||
		strings.Contains(message, "error connecting to") && strings.Contains(message, "No such file or directory")
}

// groupPanesBySession parses List's `session_name|pane facts` lines into
// deck-owned sessions, in the order tmux first reports each session.
func groupPanesBySession(output string) ([]Session, error) {
	var sessions []Session
	index := map[string]int{}
	for _, line := range strings.Split(output, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		name, facts, ok := strings.Cut(line, "|")
		if !ok {
			return nil, fmt.Errorf("parse pane facts: %q", line)
		}
		// Only the deck_<slug> names sessionName produces are deck's; any other
		// session on the socket (one made by hand, say) is not ours to report.
		if !sessionNamePattern.MatchString(name) {
			continue
		}
		pane, err := parsePaneFacts(name, facts)
		if err != nil {
			return nil, err
		}
		position, seen := index[name]
		if !seen {
			position = len(sessions)
			index[name] = position
			sessions = append(sessions, Session{Name: name})
		}
		sessions[position].Panes = append(sessions[position].Panes, pane)
	}
	return sessions, nil
}

// SeedCaptureOptions is the exact capture-pane options PRD phase3b II-18
// requires for an interactive-preview seed: the VISIBLE PANE ONLY
// (StartLine "0" through EndLine "-", i.e. no scrollback history at all),
// escape sequences preserved so the body carries its own SGR verbatim,
// and `-N` so trailing background-styled blank cells survive instead of
// being trimmed (the second mandatory negative control task 042
// demonstrates).
//
// "Visible only" is now a DELIBERATE, cost-driven choice rather than the
// only shape that exists (issue #29): this is the range the two periodic
// reseed loops use -- internal/interactive's captureLoop (TransportCapture)
// and fallbackLoop (post-pipe-displacement) -- and both of them rebuild
// the grid WHOLESALE every 200ms. A history-inclusive capture at those
// loops' cadence was measured at ~37ms and ~21MB of garbage per tick for
// a 2040-row seed against ~0.7ms for a 40-row one, i.e. roughly a fifth
// of a core at test geometry and half a core at the operator's real
// 166x66 panes; the visible-only range keeps them exactly as cheap as
// they have always been. The ONE-OFF entry seed, which is what issue #29
// is about, uses the history-inclusive variant instead -- see
// SeedCaptureOptionsWithHistory.
func SeedCaptureOptions() CaptureOptions {
	return CaptureOptions{StartLine: "0", EndLine: "-", IncludeEscapeSequences: true, PreserveTrailingBlankLines: true}
}

// SeedCaptureOptionsWithHistory is SeedCaptureOptions widened to include
// up to historyLines rows of the pane's tmux-side scrollback ABOVE the
// visible screen ("-S -<historyLines>"), which is what issue #29 needs:
// a pane that has been running for a while before it is ever previewed
// interactively has all of its earlier output in tmux's own history and
// none of it in deck's grid, so Shift+PgUp in a freshly entered
// interactive preview reaches nothing at all. Only the ENTRY seed uses
// this range (internal/interactive.CaptureSeedWithHistory, called from
// internal/tui's enterInteractiveBody); the periodic reseed loops
// deliberately stay on SeedCaptureOptions' visible-only range for the
// cost reasons documented there.
//
// tmux CLAMPS this range gracefully rather than erroring: a pane whose
// history is shorter than historyLines returns
// min(history_size, historyLines) + pane_height rows, and a pane with no
// history at all returns exactly pane_height rows -- pinned against a
// real tmux by TestSeedCaptureOptionsWithHistoryClampsToAvailableHistory,
// which is what protects every caller here from having to pre-read
// #{history_size} and pick a range from it (a read that would race the
// capture anyway).
//
// historyLines <= 0 returns exactly SeedCaptureOptions(), so "no history"
// is expressible without a caller having to know that "0" is the
// visible-screen start line.
func SeedCaptureOptionsWithHistory(historyLines int) CaptureOptions {
	if historyLines <= 0 {
		return SeedCaptureOptions()
	}
	options := SeedCaptureOptions()
	options.StartLine = "-" + strconv.Itoa(historyLines)
	return options
}

// CapturePane returns exactly the requested range from a pane previously
// obtained from List or Create. Requiring both bounds keeps capture ownership
// explicit and allows the same primitive to serve bounded crash tails and
// escape-preserving replay.
func (c Client) CapturePane(ctx context.Context, paneID string, options CaptureOptions) ([]byte, error) {
	args, err := c.capturePaneArgs(paneID, options)
	if err != nil {
		return nil, err
	}
	output, err := c.run(ctx, args...)
	if err != nil {
		return nil, fmt.Errorf("capture pane %q: %w", paneID, err)
	}
	return output, nil
}

// capturePaneArgs validates a capture and returns its capture-pane argv.
func (c Client) capturePaneArgs(paneID string, options CaptureOptions) ([]string, error) {
	if c.Socket == "" {
		return nil, errors.New("tmux socket name is required")
	}
	if !paneIDPattern.MatchString(paneID) {
		return nil, fmt.Errorf("invalid tmux pane id %q", paneID)
	}
	if !captureLinePattern.MatchString(options.StartLine) {
		return nil, fmt.Errorf("invalid capture start line %q", options.StartLine)
	}
	if !captureLinePattern.MatchString(options.EndLine) {
		return nil, fmt.Errorf("invalid capture end line %q", options.EndLine)
	}
	args := []string{"capture-pane", "-p"}
	if options.IncludeEscapeSequences {
		args = append(args, "-e")
	}
	if options.PreserveTrailingBlankLines {
		args = append(args, "-N")
	}
	return append(args, "-S", options.StartLine, "-E", options.EndLine, "-t", paneID), nil
}

// paneSizeLinePrefix marks the size line CapturePaneSized chains after the
// capture's body.
const paneSizeLinePrefix = "deck-pane-size:"

// CapturePaneSized is CapturePane plus the pane's size as tmux reports it
// just after the capture, read by a display-message chained into the SAME
// tmux process: the output clock (R409) learns whether the pane was resized
// while it was read without spawning a second tmux (R185's per-tick spawn
// budget). The body is byte-identical to CapturePane's. Width and height are
// 0 when no size line came back, which claims nothing about the size.
func (c Client) CapturePaneSized(ctx context.Context, paneID string, options CaptureOptions) (body []byte, width, height int, err error) {
	args, err := c.capturePaneArgs(paneID, options)
	if err != nil {
		return nil, 0, 0, err
	}
	args = append(args, ";", "display-message", "-p", "-t", paneID, paneSizeLinePrefix+"#{pane_width}x#{pane_height}")
	output, err := c.run(ctx, args...)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("capture pane %q: %w", paneID, err)
	}
	body, width, height = splitPaneSizeLine(output)
	return body, width, height, nil
}

// splitPaneSizeLine splits CapturePaneSized's output into the capture's body
// and the size its last line reports. Output whose last line is not a size
// line is all body, with no size.
func splitPaneSizeLine(output []byte) (body []byte, width, height int) {
	trimmed := bytes.TrimSuffix(output, []byte("\n"))
	cut := bytes.LastIndexByte(trimmed, '\n')
	last := string(trimmed[cut+1:])
	size, ok := strings.CutPrefix(last, paneSizeLinePrefix)
	if !ok {
		return output, 0, 0
	}
	w, h, ok := strings.Cut(size, "x")
	width, wErr := strconv.Atoi(w)
	height, hErr := strconv.Atoi(h)
	if !ok || wErr != nil || hErr != nil || width <= 0 || height <= 0 {
		return output, 0, 0
	}
	return output[:cut+1], width, height
}

// PreviewCapture is one point-in-time, read-only snapshot of a session's
// live pane for the §11.6/§11.7 preview panel (SPEC requirements 21, 22).
// Live is false whenever the session currently has no live pane — stopped,
// archived, a starting row with no pane yet, or a pane tmux has already
// reaped between List and capture-pane — and Bytes is then nil; nothing
// past that point should treat an inert PreviewCapture as an error. Bytes,
// when Live, is the exact escape-preserving contents of the pane's visible
// screen only, never scrollback history. Width and Height are the pane's
// real geometry at capture time (task 018, SPEC requirement 23's "45×22 of
// 120×40" line) — independent of however many of Bytes' lines happen to be
// non-blank, since tmux trims trailing blank lines/columns from a capture.
type PreviewCapture struct {
	Live          bool
	Bytes         []byte
	Width, Height int
}

// PreviewPane resolves the live tmux pane for a deck-owned session by its
// slug, for read-only preview capture only — callers must never attach to,
// resize, or write input to the pane this returns. ok is false when no live
// pane exists; a dead pane (tmux has observed its process exit but
// reconciliation has not yet collected it) is reported the same as absent,
// since a corpse is never a legitimate preview target.
func (c Client) PreviewPane(ctx context.Context, slug string) (pane Pane, ok bool, err error) {
	name, err := sessionName(slug)
	if err != nil {
		return Pane{}, false, err
	}
	sessions, err := c.List(ctx)
	if err != nil {
		return Pane{}, false, err
	}
	for _, session := range sessions {
		if session.Name != name || len(session.Panes) == 0 {
			continue
		}
		candidate := session.Panes[0]
		if candidate.Dead {
			return Pane{}, false, nil
		}
		return candidate, true, nil
	}
	return Pane{}, false, nil
}

// CapturePreview is the whole read-only preview capture engine (SPEC
// requirements 21, 22): it captures exactly the selected session's visible
// screen (StartLine "0", the top of the visible pane, through EndLine "-",
// the bottom of the visible pane — deliberately excluding scrollback
// history) with escape sequences preserved, so the preview can reproduce
// colour and cursor state exactly.
//
// R185 (GH #49): the capture addresses the session by its target and costs
// ONE tmux process regardless of how many sessions exist — no List first.
// One invocation carries two tmux commands joined by tmux's own `;`
// separator: a display-message reading the pane's death and geometry,
// then the capture-pane, so the geometry and the screen describe the same
// moment. No client ever attaches, no control-mode server ever spawns,
// pipe-pane is never used, and the pane is never resized. A session with no
// live pane (a dead pane, a vanished session, an absent server) is
// reported as Live: false with a nil error, exactly as before; the next
// reconcile tick corrects the selection.
func (c Client) CapturePreview(ctx context.Context, slug string) (PreviewCapture, error) {
	return c.CaptureLive(ctx, slug, 0)
}

// CaptureLive is CapturePreview with up to history rows of scrollback above
// the visible screen in Bytes, all from the one capture; Height stays the
// pane's, so the screen is Bytes' last Height rows.
func (c Client) CaptureLive(ctx context.Context, slug string, history int) (PreviewCapture, error) {
	if c.Socket == "" {
		return PreviewCapture{}, errors.New("tmux socket name is required")
	}
	name, err := sessionName(slug)
	if err != nil {
		return PreviewCapture{}, err
	}
	// "=" makes the session match exact (tmux otherwise prefix-matches),
	// and the trailing ":" names its current window's active pane.
	target := "=" + name + ":"
	data, err := c.run(ctx,
		"display-message", "-p", "-t", target, "#{pane_dead}|#{pane_width}|#{pane_height}",
		";",
		"capture-pane", "-p", "-e", "-S", strconv.Itoa(-history), "-E", "-", "-t", target)
	if err != nil {
		if IsTargetAbsent(err) {
			return PreviewCapture{}, nil
		}
		return PreviewCapture{}, fmt.Errorf("capture preview %q: %w", name, err)
	}
	return parsePreviewCapture(name, data)
}

// parsePreviewCapture splits CapturePreview's single output into the pane
// facts line (pane_dead|width|height) and the captured screen after it.
func parsePreviewCapture(name string, data []byte) (PreviewCapture, error) {
	newline := bytes.IndexByte(data, '\n')
	if newline < 0 {
		return PreviewCapture{}, fmt.Errorf("capture preview %q: no pane facts in %q", name, data)
	}
	fields := strings.Split(string(data[:newline]), "|")
	if len(fields) != 3 {
		return PreviewCapture{}, fmt.Errorf("capture preview %q: parse pane facts %q", name, data[:newline])
	}
	if fields[0] == "1" {
		// A corpse is never a legitimate preview target.
		return PreviewCapture{}, nil
	}
	width, werr := strconv.Atoi(fields[1])
	height, herr := strconv.Atoi(fields[2])
	if werr != nil || herr != nil {
		return PreviewCapture{}, fmt.Errorf("capture preview %q: parse pane geometry %q", name, data[:newline])
	}
	return PreviewCapture{Live: true, Bytes: data[newline+1:], Width: width, Height: height}, nil
}

// Exists reports whether a tmux session named deck_<slug> is already
// running on this client's private server, so a caller can adopt an
// already-launched pane (SPEC requirement 46) instead of attempting
// `new-session` over it and misreporting tmux's own "duplicate session"
// refusal as a launch failure. An absent private server (never bootstrapped,
// or killed) is a normal "does not exist" answer, not an error; any other
// tmux failure (a socket permission problem, a corrupt server, etc.) is
// returned so a genuine, non-duplicate tmux failure still surfaces.
func (c Client) Exists(ctx context.Context, slug string) (bool, error) {
	if c.Socket == "" {
		return false, errors.New("tmux socket name is required")
	}
	name, err := sessionName(slug)
	if err != nil {
		return false, err
	}
	if _, err := c.run(ctx, "has-session", "-t", exactSessionTarget(name)); err != nil {
		if IsTargetAbsent(err) {
			return false, nil
		}
		return false, fmt.Errorf("check session %q: %w", name, err)
	}
	return true, nil
}

// HasLivePane reports whether a tmux session named deck_<slug> exists on
// this client's private server AND still has at least one pane whose own
// process has not exited. It is the liveness predicate a caller that wants
// to LAUNCH must use, and it deliberately differs from Exists: deck's
// server runs `remain-on-exit failed` (see Bootstrap), so a pane exiting
// non-zero is RETAINED as a dead pane together with its session, and
// `has-session` keeps succeeding for it forever. Reporting such a corpse as
// "already running" is exactly issue #6: requirement 46's adoption fired on
// a session with nothing left to adopt, so `r` became a silent no-op and the
// row was unrecoverable from the UI. A session that is absent, has no panes
// at all, or whose every pane is dead is therefore reported false — with an
// absent target (never bootstrapped, killed, or removed between two commands)
// a normal false rather than an error, as in Exists. Any other tmux failure is
// returned so a genuine problem still surfaces.
func (c Client) HasLivePane(ctx context.Context, slug string) (bool, error) {
	if c.Socket == "" {
		return false, errors.New("tmux socket name is required")
	}
	name, err := sessionName(slug)
	if err != nil {
		return false, err
	}
	output, err := c.run(ctx, "list-panes", "-t", exactSessionTarget(name)+":", "-F", "#{pane_dead}")
	if err != nil {
		if IsTargetAbsent(err) {
			return false, nil
		}
		return false, fmt.Errorf("check live pane for session %q: %w", name, err)
	}
	for _, field := range strings.Fields(string(output)) {
		switch field {
		case "0":
			return true, nil
		case "1":
			continue
		default:
			return false, fmt.Errorf("check live pane for session %q: unexpected pane_dead value %q", name, field)
		}
	}
	return false, nil
}

// Kill removes a deck-owned tmux session without touching a similarly named
// user session on the default tmux socket. A concurrently removed session (or
// private server) is already in the desired state and therefore succeeds.
func (c Client) Kill(ctx context.Context, slug string) error {
	name, err := sessionName(slug)
	if err != nil {
		return err
	}
	if _, err := c.run(ctx, "kill-session", "-t", exactSessionTarget(name)); err != nil {
		if IsTargetAbsent(err) {
			return nil
		}
		return fmt.Errorf("kill session %q: %w", name, err)
	}
	return nil
}

// AttachCommand returns the interactive tmux command for a deck-owned session.
// It deliberately clears TMUX: attaching from a nested tmux is unsupported,
// and leaving that variable set makes tmux attempt to switch clients instead
// of creating the required direct attachment. The caller owns its terminal
// streams; Bubble Tea uses this with tea.Exec so it can restore its UI after a
// detach.
func (c Client) AttachCommand(ctx context.Context, slug string) (*exec.Cmd, error) {
	if c.Socket == "" {
		return nil, errors.New("tmux socket name is required")
	}
	name, err := sessionName(slug)
	if err != nil {
		return nil, err
	}
	// An interactive attachment is intentionally governed by the caller's
	// context, not Client.Timeout (which only bounds noninteractive commands).
	cmd := c.command(ctx, "attach-session", "-t", exactSessionTarget(name))
	cmd.Env = withoutTMUX(os.Environ())
	return cmd.Cmd, nil
}

// Attach connects the caller's terminal directly to a deck-owned session.
// Detaching returns nil.
func (c Client) Attach(ctx context.Context, slug string) error {
	cmd, err := c.AttachCommand(ctx, slug)
	if err != nil {
		return err
	}
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("attach session %q: %w", slug, err)
	}
	return nil
}

func withoutTMUX(environment []string) []string {
	result := make([]string, 0, len(environment))
	for _, item := range environment {
		if !strings.HasPrefix(item, "TMUX=") {
			result = append(result, item)
		}
	}
	return result
}

func sessionDisappeared(err error) bool {
	if err == nil {
		return false
	}
	message := err.Error()
	return strings.Contains(message, "can't find session") ||
		strings.Contains(message, "can't find window") ||
		strings.Contains(message, "no such session")
}

// IsTargetAbsent reports that an operation lost a race with removal of its
// target session, pane, or private server. Callers use it to make unleased
// collection idempotent without hiding unrelated tmux command failures.
//
// "can't find pane" covers a pane that vanished between a pane list and a
// later capture-pane against the pane id that list returned (GH #36): the
// pane id is server-global, so a session/window teardown that removed it
// concurrently is reported by tmux against the pane, not the session, and is
// exactly as much a removal race as "can't find session"/"can't find window"
// already are.
func IsTargetAbsent(err error) bool {
	if sessionDisappeared(err) {
		return true
	}
	message := err.Error()
	return strings.Contains(message, "can't find pane") ||
		strings.Contains(message, "no server running") ||
		strings.Contains(message, "no sessions") ||
		strings.Contains(message, "no current target") ||
		strings.Contains(message, "error connecting to") && strings.Contains(message, "No such file or directory")
}

// sessionFromPaneFacts parses the paneFactsFormat lines new-session -P
// printed for the session Create just made. List does not use it: it reads
// every pane in one process, each line prefixed with its session name.
func sessionFromPaneFacts(name, output string) (Session, error) {
	session := Session{Name: name}
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		if line == "" {
			continue
		}
		pane, err := parsePaneFacts(name, line)
		if err != nil {
			return Session{}, err
		}
		session.Panes = append(session.Panes, pane)
	}
	return session, nil
}

// paneFactsFormat is the per-pane field list List reads; parsePaneFacts is its
// only reader. It must carry no free-text tmux field (pane_current_path,
// pane_current_command, pane_title, ...): List splits ONE `list-panes -a` read
// on newline and `|`, and tmux prints such fields raw, so a directory named
// with a newline and a fake line could forge a dead pane for another deck
// session. Every field here is a number or a %-prefixed pane id (window_activity is epoch seconds).
const paneFactsFormat = "#{pane_id}|#{pane_pid}|#{pane_dead}|#{pane_dead_status}|#{pane_dead_signal}|#{pane_width}|#{pane_height}|#{window_activity}"

// sessionNamePattern is the shape of every name sessionName produces.
var sessionNamePattern = regexp.MustCompile(`^deck_[a-z0-9_-]+$`)

func parsePaneFacts(name, line string) (Pane, error) {
	fields := strings.Split(line, "|")
	if (len(fields) != 7 && len(fields) != 8) || !paneIDPattern.MatchString(fields[0]) {
		return Pane{}, fmt.Errorf("parse pane facts for session %q: %q", name, line)
	}
	dead := fields[2] == "1"
	pid, err := parsePanePID(fields[1], dead)
	if err != nil {
		return Pane{}, fmt.Errorf("parse pane PID for session %q: %w", name, err)
	}
	width, err := strconv.Atoi(fields[5])
	if err != nil {
		return Pane{}, fmt.Errorf("parse pane width for session %q: %w", name, err)
	}
	height, err := strconv.Atoi(fields[6])
	if err != nil {
		return Pane{}, fmt.Errorf("parse pane height for session %q: %w", name, err)
	}
	activity, err := parseWindowActivity(name, fields)
	if err != nil {
		return Pane{}, err
	}
	pane := Pane{ID: fields[0], PID: pid, Dead: dead, Width: width, Height: height, WindowActivity: activity}
	pane.DeadStatus, err = parseDeadStatus(name, fields[3], fields[4])
	if err != nil {
		return Pane{}, err
	}
	return pane, nil
}

// parsePanePID reads #{pane_pid}. tmux 3.8 prints it empty for a dead pane,
// older versions the old number; empty is accepted for a dead pane only and
// reads 0, which names no process.
func parsePanePID(field string, dead bool) (int, error) {
	if field == "" && dead {
		return 0, nil
	}
	return strconv.Atoi(field)
}

// parseWindowActivity reads the optional eighth pane fact; a fixture
// predating window_activity sends seven.
func parseWindowActivity(name string, fields []string) (int64, error) {
	if len(fields) != 8 || fields[7] == "" {
		return 0, nil
	}
	activity, err := strconv.ParseInt(fields[7], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse pane window activity for session %q: %w", name, err)
	}
	return activity, nil
}

// parseDeadStatus reads a pane's exit status from its pane_dead_status and
// pane_dead_signal fields: a nil status when neither is set.
func parseDeadStatus(name, statusField, signalField string) (*int, error) {
	if statusField != "" {
		status, err := strconv.Atoi(statusField)
		if err != nil {
			return nil, fmt.Errorf("parse pane exit status for session %q: %w", name, err)
		}
		return &status, nil
	}
	if signalField != "" {
		// tmux reports signal deaths separately from ordinary exit status.
		// Preserve the conventional shell status (128 + signal) so SIGKILL
		// remains a nonzero crash observation instead of an unclassified corpse.
		signal, err := strconv.Atoi(signalField)
		if err != nil {
			return nil, fmt.Errorf("parse pane death signal for session %q: %w", name, err)
		}
		status := 128 + signal
		return &status, nil
	}
	return nil, nil
}

func pairs(values []string) func(func(string, string) bool) {
	return func(yield func(string, string) bool) {
		for index := 0; index < len(values); index += 2 {
			if !yield(values[index], values[index+1]) {
				return
			}
		}
	}
}

// historyLimit is the scrollback depth (in lines) deck sets on its own tmux
// server via Bootstrap, replacing tmux's own default of 2000. SPEC.md:177
// (II-15/requirement 15) requires an explicit, non-default value because
// §11.9's interactive mode narrows the window, and output produced while
// narrow consumes history rows roughly 2.7x faster than at full width --
// rows evicted past the limit never return (measured: 23 of 40 logical
// lines destroyed at history-limit 100 where an unnarrowed control lost
// none). 10000 is comfortably larger than that failure mode's regime while
// staying far short of the per-line memory cost becoming a real budget
// concern; it is not itself a spike-measured number, and that is recorded
// in docs/reports/phase3b.md.
const historyLimit = 10000

// Bootstrap creates deck's private server if necessary and configures every
// contract option in one tmux client invocation. Passing -L on the sole command
// is deliberate: deck must never initialize or alter the user's default server.
func (c Client) Bootstrap(ctx context.Context) error {
	if c.Socket == "" {
		return errors.New("tmux socket name is required")
	}
	launcher, environ, err := c.forLaunch(ctx)
	if err != nil {
		return err
	}
	return launcher.bootstrap(ctx, environ)
}

// bootstrap is Bootstrap with the environment a server it starts gets. In the
// same invocation it removes the pane variables from the server's global
// environment, which only a server that was already running can hold.
func (c Client) bootstrap(ctx context.Context, environ []string) error {
	bootstrapCtx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	// mouse is set in this same single invocation, on deck's own -L socket
	// only, alongside the other server options -- never touching the user's
	// default socket or ~/.tmux.conf (c.command always names deck's server).
	mouseState := "off"
	if c.Mouse {
		mouseState = "on"
	}
	// history-limit is set here, in this same single invocation, alongside
	// exit-empty/remain-on-exit/window-size/mouse -- and nowhere else (grep
	// for "history-limit" in internal/tmux proves it). A pane's history-limit
	// is fixed at the moment the pane is created, so this must land before
	// Create's new-session call; Bootstrap is always invoked from Create
	// before that new-session, which satisfies the ordering requirement.
	args := []string{
		"start-server", ";",
		"set-option", "-s", "exit-empty", "off", ";",
		"set-option", "-g", "remain-on-exit", "failed", ";",
		"set-option", "-g", "window-size", "latest", ";",
		"set-option", "-g", "mouse", mouseState, ";",
		"set-option", "-g", "history-limit", strconv.Itoa(historyLimit), ";",
		"set-window-option", "-g", "aggressive-resize", "on",
	}
	for _, name := range paneVariables {
		args = append(args, ";", "set-environment", "-gu", name)
	}
	cmd := c.command(bootstrapCtx, args...)
	cmd.Env = environ
	output, err := cmd.CombinedOutput()
	// A server started by path is marked also when the rest of the invocation
	// failed or was cut short: it runs, and its panes must reach it. The marker
	// has no time of its own beyond the invocation's.
	var unmarked error
	if cmd.Process != nil {
		unmarked = c.markPlaced(bootstrapCtx)
	}
	if err != nil {
		return fmt.Errorf("bootstrap tmux server on socket %q: %w: %s", c.Socket, err, strings.TrimSpace(string(output)))
	}
	return unmarked
}

// AttachSample is one look at a session while a full attach holds it (R321):
// the active pane's geometry, whether it is in a mode (copy mode: a scroll)
// and its scroll position, tmux's prefix keys, the attached client's key
// table, and the pane's visible screen. It is read by deck's full-attach
// engagement watcher, which never writes anything to tmux.
type AttachSample struct {
	Width, Height  int
	InMode         bool
	ScrollPosition string
	// Prefix and Prefix2 are the prefix and prefix2 options ("C-b", "None").
	Prefix, Prefix2 string
	// ClientFound reports whether the client with the requested pid is still
	// attached to the session; ClientKeyTable is its current key table.
	ClientFound    bool
	ClientKeyTable string
	Screen         []byte
}

// attachSampleSeparator divides AttachSample's client listing from the
// captured screen in one tmux invocation.
const attachSampleSeparator = "::deck-attach-sample-end-of-clients::"

// AttachSample reads one AttachSample for deck_<slug> in a single tmux
// invocation (display-message x2, list-clients, a separator, capture-pane), so
// the facts and the screen describe the same moment. clientPID names the
// attach client deck spawned.
func (c Client) AttachSample(ctx context.Context, slug string, clientPID int) (AttachSample, error) {
	if c.Socket == "" {
		return AttachSample{}, errors.New("tmux socket name is required")
	}
	name, err := sessionName(slug)
	if err != nil {
		return AttachSample{}, err
	}
	target := "=" + name + ":"
	data, err := c.run(ctx,
		"display-message", "-p", "-t", target, "#{pane_width}|#{pane_height}|#{pane_in_mode}|#{scroll_position}",
		";",
		"display-message", "-p", "-t", target, "#{prefix} #{prefix2}",
		";",
		"list-clients", "-t", "="+name, "-F", "#{client_pid}|#{client_key_table}",
		";",
		"display-message", "-p", attachSampleSeparator,
		";",
		"capture-pane", "-p", "-t", target)
	if err != nil {
		return AttachSample{}, fmt.Errorf("attach sample %q: %w", name, err)
	}
	return parseAttachSample(name, data, clientPID)
}

// findAttachClient scans list-clients lines ("pid|key table") for the attach
// client's pid; the last matching line wins.
func findAttachClient(lines []string, clientPID int) (found bool, table string) {
	for _, line := range lines {
		pidText, keyTable, ok := strings.Cut(line, "|")
		if !ok {
			continue
		}
		pid, perr := strconv.Atoi(pidText)
		if perr != nil || pid != clientPID {
			continue
		}
		found, table = true, keyTable
	}
	return found, table
}

func parseAttachSample(name string, data []byte, clientPID int) (AttachSample, error) {
	head, screen, ok := bytes.Cut(data, []byte(attachSampleSeparator+"\n"))
	if !ok {
		return AttachSample{}, fmt.Errorf("attach sample %q: no separator", name)
	}
	lines := strings.Split(strings.TrimRight(string(head), "\n"), "\n")
	facts := strings.Split(lines[0], "|")
	if len(facts) != 4 {
		return AttachSample{}, fmt.Errorf("attach sample %q: parse pane facts %q", name, lines[0])
	}
	width, werr := strconv.Atoi(facts[0])
	height, herr := strconv.Atoi(facts[1])
	if werr != nil || herr != nil {
		return AttachSample{}, fmt.Errorf("attach sample %q: parse pane geometry %q", name, lines[0])
	}
	sample := AttachSample{Width: width, Height: height, InMode: facts[2] == "1", ScrollPosition: facts[3], Screen: screen}
	if len(lines) < 2 {
		return AttachSample{}, fmt.Errorf("attach sample %q: no prefix keys", name)
	}
	sample.Prefix, sample.Prefix2, _ = strings.Cut(lines[1], " ")
	sample.ClientFound, sample.ClientKeyTable = findAttachClient(lines[2:], clientPID)
	return sample, nil
}
