package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/tmux"
)

// ctlExitRefused is exit 4: the request is refused by the state or the nature of
// the session, or names two sessions (SPEC §3.4).
const ctlExitRefused = 4

func init() {
	registerCtlVerb(ctlVerb{
		name:         "new",
		valueOptions: []string{"--agent", "--name", "--cwd", "--permission", "--group", "-m", "--timeout"},
		summary:      "create and launch a session, optionally with a first prompt",
		usage: `usage: deck [<profile>] -ctl new [--agent KIND] [--name N] [--cwd DIR] [--permission P]
                                 [--group NAME [--group-strict]] [--wait [--timeout <duration>] [--print]] [--attach] [--json]
                                 [-m MSG | -] [--] [<message>]
Creates and launches one session in the profile through the service the TUI's
create dialog uses, prints its name and exits 0. The options are deck new's:
--agent defaults to config.toml's agent key, --cwd to the working directory and
--permission to safe. --group NAME creates the session in the manual group NAME
(matched without regard to ASCII case, as the TUI's group names are); --group
default, or an empty NAME, is the default group, which is also what no --group
means. A group that does not exist is created (stderr says created group "NAME"),
and --json then has "group_created": true (false otherwise). --group-strict
makes an unknown group exit 2 with no group and no session created. Two callers
racing to create the one name end with one group row, both in it, one of them
reporting it created. A message is delivered as the session's first prompt:
an agent that takes a prompt on its command line (claude, codex, copilot, pi, qwen, agy)
gets it there, for this launch only; a shell has it typed once its pane is
alive. The message is one source: the <message> argument, -m MSG, or stdin
(the argument -, or a stdin that is not a terminal when no other source is
given; one trailing newline is dropped). More than one source, or a message
over 64 KiB, is exit 2 and creates nothing; an empty message creates the
session with no first prompt. A message that begins with - follows a "--"
argument. The message is never stored on the session, never written to the audit
log and never sent again when the session is resumed.
--wait blocks, as wait does, until the first turn has ended: exit 0 when the
session is idle, 6 when it is waiting for an answer, 7 when it stopped or
errored. With a message, an agent's idle counts only once that message's turn
has begun and ended (an idle left by the agent's start does not end the wait). --timeout <duration> (with --wait only; Go duration syntax, positive,
default none) ends that wait with exit 5 if no turn outcome has come by then;
the name (or document, outcome timeout) is printed first. --print (with --wait only) then prints the session's reply after its
name, as read does (a shell's reply is its pane) (--json adds it as the key reply). --attach then attaches this terminal to the session (it needs a
terminal on stdin and stdout, and refuses --json). --json prints one JSON
object, the session's fields as show prints them (plus outcome with --wait),
instead of the name.
  exit 2  a usage error, such as an unknown option or kind
  exit 4  a multi-line message for an agent that cannot take one typed
  exit 5  --wait --timeout elapsed before the first turn ended
  exit 6  --wait: the session is waiting for an answer, such as claude's
          folder-trust dialog (deck does not answer the dialog: open the
          session to answer it; a folder-trust dialog of claude or agy: read
          it with -ctl prompt and name an option to -ctl answer --wait)
  exit 7  --wait: the session stopped or errored (also a typed session that did
          before its message was typed, with or without --wait)
  exit 1  the session could not be created (an unknown profile or a missing agent
          executable, for example); no session is left behind. Also --print when
          the reply cannot be read (after the name has been printed)`,
		run: runCtlNew,
	})
}

// ctlMessageLimit is the longest message `new` accepts, in bytes (SPEC §3.4).
const ctlMessageLimit = 64 << 10

// ctlNewArgs is the parsed command line of `-ctl new`.
type ctlNewArgs struct {
	create newCreateArgs
	group  string // --group's value: a manual group's name; "" or "default": none
	strict bool   // --group-strict: an unknown group is exit 2, never created
	// groupCreated is set by the run, not the command line: `new` created the group.
	groupCreated bool
	message      string // the <message> argument or -m's value
	sources      int    // how many message sources were given: argument, -m, "-"
	stdin        bool   // the "-" source was given
	wait         bool
	timeout      time.Duration // --wait's deadline; 0: none
	timeouts     int           // how many --timeout options were given
	print        bool          // --print: also print the reply once the turn has ended
	attach       bool
	asJSON       bool
}

// parseCtlNewArgs reads deck new's options (`--opt value` or `--opt=value`),
// --wait, --attach, --json, `-m <message>` and the one optional positional
// message (`-` meaning stdin); everything after a `--` argument is the message.
func parseCtlNewArgs(args []string) (ctlNewArgs, error) {
	var out ctlNewArgs
	targets := map[string]*string{
		"--agent": &out.create.agent, "--name": &out.create.name, "--cwd": &out.create.cwd,
		"--permission": &out.create.permission, "--group": &out.group, "-m": &out.message,
	}
	switches := map[string]*bool{"--wait": &out.wait, "--print": &out.print, "--group-strict": &out.strict, "--attach": &out.attach, "--json": &out.asJSON}
	options := true
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case options && arg == "--":
			options = false
		case !options || !strings.HasPrefix(arg, "-"):
			out.message = arg
			out.sources++
		case arg == "-":
			out.stdin = true
			out.sources++
		case switches[arg] != nil:
			*switches[arg] = true
		default:
			next, err := out.option(targets, args, i)
			if err != nil {
				return out, err
			}
			i = next
		}
	}
	return out, out.check()
}

// option stores the value option at args[i] (--timeout, -m, or one of deck
// new's) and returns the index of the last argument it used.
func (a *ctlNewArgs) option(targets map[string]*string, args []string, i int) (int, error) {
	if ctlWaitFlagIsTimeout(args[i]) {
		return a.setTimeout(args, i)
	}
	next, err := setCtlNewOption(targets, args, i)
	if err == nil && strings.HasPrefix(args[i], "-m") {
		a.sources++
	}
	return next, err
}

// setTimeout reads the --timeout at args[i] (a positive Go duration) and
// returns the index of the last argument it used.
func (a *ctlNewArgs) setTimeout(args []string, i int) (int, error) {
	text, next, err := ctlTimeoutValue(args, i)
	if err != nil {
		return next, err
	}
	if a.timeouts++; a.timeouts > 1 {
		return next, errors.New("--timeout is given twice")
	}
	a.timeout, err = parseCtlTimeout(text)
	return next, err
}

// check rejects the combinations of the parsed command line that no run could
// honour.
func (a ctlNewArgs) check() error {
	switch {
	case a.sources > 1:
		return errors.New("a message comes from one source only: the <message> argument, -m, or stdin (-)")
	case a.print && !a.wait:
		return errors.New("--print needs --wait: the reply exists once the first turn has ended")
	case a.timeouts > 0 && !a.wait:
		return errors.New("--timeout needs --wait: it bounds the wait for the first turn to end")
	case a.attach && a.asJSON:
		return errors.New("--attach and --json cannot be combined: attaching hands the terminal to the session")
	}
	return nil
}

// setCtlNewOption stores the value of the option at args[i] (after its `=`, or
// the next argument) and returns the index of the last argument it used.
func setCtlNewOption(targets map[string]*string, args []string, i int) (int, error) {
	flag, value, hasValue := strings.Cut(args[i], "=")
	target, known := targets[flag]
	switch {
	case !known:
		return i, errors.New("unknown option " + args[i])
	case !hasValue && i+1 >= len(args):
		return i, errors.New(flag + " needs a value")
	case !hasValue:
		i++
		value = args[i]
	}
	if flag == "-m" && value == "-" {
		return i, errors.New("-m - sends a literal \"-\": use the positional - for stdin")
	}
	*target = value
	return i, nil
}

// ctlIsTerminal reports whether stream is a terminal (an *os.File on one).
func ctlIsTerminal(stream any) bool {
	file, ok := stream.(*os.File)
	return ok && term.IsTerminal(file.Fd())
}

// resolveCtlMessage settles the first prompt: the argument or -m text, or
// stdin's when `-` was given or, with no other source, stdin is not a terminal.
// One trailing newline of stdin's text is dropped. A message over 64 KiB is a
// usage error, found before anything is created.
func resolveCtlMessage(inv ctlInvocation, args ctlNewArgs) (string, int) {
	return readCtlMessage(inv, args.message, args.sources, args.stdin)
}

// readCtlMessage is resolveCtlMessage for a message given as text (the
// argument or -m's value), the number of sources named and whether `-` was one.
func readCtlMessage(inv ctlInvocation, text string, sources int, fromStdin bool) (string, int) {
	message := text
	if fromStdin || (sources == 0 && !ctlIsTerminal(inv.stdin)) {
		raw, err := io.ReadAll(io.LimitReader(inv.stdin, ctlMessageLimit+3))
		if err != nil {
			return "", ctlFail(inv, ctlExitFailure, "read the message from stdin: %v", err)
		}
		message = strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
	}
	if len(message) > ctlMessageLimit {
		return "", ctlFail(inv, ctlExitUsage, "the message is over the %d KiB limit", ctlMessageLimit>>10)
	}
	return message, 0
}

// checkCtlNewTerminal refuses --attach, before anything is created, when stdin
// or stdout is not a terminal.
func checkCtlNewTerminal(inv ctlInvocation, args ctlNewArgs) int {
	if args.attach && (!ctlIsTerminal(inv.stdin) || !ctlIsTerminal(inv.stdout)) {
		return ctlFail(inv, ctlExitUsage, "--attach needs a terminal on stdin and stdout")
	}
	return 0
}

func runCtlNew(inv ctlInvocation) int {
	args, err := parseCtlNewArgs(inv.args)
	if err != nil {
		return ctlFail(inv, ctlExitUsage, "%v", err)
	}
	if code := checkCtlNewTerminal(inv, args); code != 0 {
		return code
	}
	var code int
	if args.message, code = resolveCtlMessage(inv, args); code != 0 {
		return code
	}
	settings, session, code := createCtlSession(inv, &args)
	if code != 0 {
		return code
	}
	if code := recordCtlNew(inv, settings, session, args); code != 0 {
		return code
	}
	row, outcome, code := driveCtlNew(inv, settings, session, args)
	if code != 0 {
		return code
	}
	return finishCtlNew(inv, settings, args, readCtlReply(settings, args, row, outcome))
}

// ctlTurn is what `new` reports once the session is created and its first
// turn, if waited for, has ended.
type ctlTurn struct {
	row     store.Session
	outcome string
	// reply is what a plain read of the session prints (its last assistant
	// message, or a shell's pane), read for --print once the
	// turn ended idle; replied says it was read, and readErr why it was not.
	reply   string
	replied bool
	readErr error
}

// readCtlReply reads the reply --print asks for. Only a turn that ended idle
// has one to print: a waiting, stopped or errored session is reported by its
// exit code alone.
func readCtlReply(settings config.Settings, args ctlNewArgs, row store.Session, outcome string) ctlTurn {
	turn := ctlTurn{row: row, outcome: outcome}
	if args.print && outcome == "idle" {
		turn.reply, turn.readErr = readCtlDefault(settings, row)
		turn.replied = turn.readErr == nil
	}
	return turn
}

// createCtlSession creates and launches the session `new` asked for, through
// the create service. The message rides in the create input, where an argv
// adapter puts it on the launch command line.
func createCtlSession(inv ctlInvocation, args *ctlNewArgs) (config.Settings, store.Session, int) {
	settings, registry, input, code := ctlNewInput(inv, args)
	if code != 0 {
		return settings, store.Session{}, code
	}
	session, err := createDetachedSession(settings, registry, input)
	if errors.Is(err, service.ErrMultilineUntyped) || errors.Is(err, service.ErrControlCharacter) {
		return settings, session, ctlFail(inv, ctlExitRefused, "%v", err)
	}
	if err != nil {
		return settings, session, ctlFail(inv, ctlExitFailure, "%v", err)
	}
	return settings, session, 0
}

// ctlGroupExit is the exit code of a failed --group resolution: a name that
// names no group under --group-strict, or one no group can hold, is a usage
// error; anything else (the store failing) is a failure.
func ctlGroupExit(err error) int {
	var usage ctlGroupUsageError
	if errors.Is(err, errCtlGroupUnknown) || errors.As(err, &usage) {
		return ctlExitUsage
	}
	return ctlExitFailure
}

// recordCtlNew writes the ctl.new event and audit line of the session just
// created; a first message is recorded as its length and hash only.
func recordCtlNew(inv ctlInvocation, settings config.Settings, session store.Session, args ctlNewArgs) int {
	db, sessions, err := openDetachedService(settings, newAgentRegistry())
	if err != nil {
		return ctlFail(inv, ctlExitFailure, "session %q was created but its audit record failed: %v", session.Name, err)
	}
	defer func() { _ = db.Close() }()
	var message *string
	if args.message != "" {
		message = &args.message
	}
	if err := sessions.RecordCtl(context.Background(), session.ID, "new", message); err != nil {
		return ctlFail(inv, ctlExitFailure, "session %q was created but its audit record failed: %v", session.Name, err)
	}
	return 0
}

// ctlNewInput resolves the profile's settings, the agent kind and the create
// service's input from the parsed command line.
func ctlNewInput(inv ctlInvocation, args *ctlNewArgs) (config.Settings, *agent.Registry, service.AgentCreateInput, int) {
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, inv.profile)
	if err != nil {
		if inv.alias != "" {
			sayln(inv.stderr, "deck configuration:", err)
			return settings, nil, service.AgentCreateInput{}, ctlExitFailure
		}
		return settings, nil, service.AgentCreateInput{}, ctlFail(inv, ctlExitFailure, "configuration: %v", err)
	}
	registry := newAgentRegistry()
	kind, err := resolveNewAgent(args.create.agent, settings.Agent, registry)
	if err != nil {
		return settings, registry, service.AgentCreateInput{}, ctlFail(inv, ctlExitUsage, "%v", err)
	}
	input, err := newCreateInput(args.create, kind, os.Getwd)
	if err != nil {
		return settings, registry, input, ctlFail(inv, ctlExitUsage, "%v", err)
	}
	input.InitialMessage = args.message
	group, err := resolveCtlGroup(settings, args.group, args.strict)
	if err != nil {
		return settings, registry, input, ctlFail(inv, ctlGroupExit(err), "%v", err)
	}
	input.GroupID, args.groupCreated = group.ID, group.Created
	if group.Created {
		sayln(inv.stderr, `created group "`+group.Name+`"`)
	}
	return settings, registry, input, 0
}

// driveCtlNew carries a created session through what `new` was asked to do
// after the create: a typed agent has its message typed once ready, and --wait
// blocks until the first turn has ended. outcome is "" when nothing was waited
// for, else the wait's outcome (idle, waiting, stopped or error). A typed
// session whose readiness wait ended any other way than idle keeps that outcome
// even without --wait: its message was not typed, and the exit code says so.
func driveCtlNew(inv ctlInvocation, settings config.Settings, session store.Session, args ctlNewArgs) (store.Session, string, int) {
	typed := args.message != "" && typesInitialMessage(session.Agent)
	if !typed && !args.wait {
		return session, "", 0
	}
	var row store.Session
	var outcome string
	var err error
	if typed {
		row, outcome, err = typeWhenIdle(settings, session, args)
	} else {
		row, outcome, err = waitCtlTurn(settings, session, args.timeout, ctlNewOwnsTurn(args, typed))
	}
	if err != nil {
		return row, outcome, ctlFail(inv, ctlExitFailure, "%v", err)
	}
	return row, ctlNewReportedOutcome(args, outcome), 0
}

// ctlNewOwnsTurn reports whether the wait must see the delivered message's
// turn begin and end: a message delivered on the launch command line starts a
// turn; a typed session (a shell) has no turns, and a create with no message
// has none either.
func ctlNewOwnsTurn(args ctlNewArgs, typed bool) bool {
	return args.wait && args.message != "" && !typed
}

// ctlNewReportedOutcome is the outcome `new` reports: a readiness wait that
// ended idle without --wait reports none.
func ctlNewReportedOutcome(args ctlNewArgs, outcome string) string {
	if !args.wait && outcome == "idle" {
		return ""
	}
	return outcome
}

// waitCtlTurn runs the scoped wait for session until its turn has ended.
// A positive timeout bounds it: the outcome is then "timeout" once it passes.
// ownTurn makes the wait accept an agent's idle only once the turn of the
// message delivered at launch has begun and ended (ctlWaiter.ownTurn).
func waitCtlTurn(settings config.Settings, session store.Session, timeout time.Duration, ownTurn bool) (store.Session, string, error) {
	w := newCtlWaiter(settings, timeout, ownTurn)
	defer w.close()
	return w.untilTurnEnds(session)
}

// newCtlWaiter is the waiter of a scoped wait, its deadline timeout from now
// when positive.
func newCtlWaiter(settings config.Settings, timeout time.Duration, ownTurn bool) *ctlWaiter {
	w := &ctlWaiter{settings: settings, ownTurn: ownTurn}
	if timeout > 0 {
		w.deadline = time.Now().Add(timeout)
	}
	return w
}

// typeWhenIdle waits for a typed session to be ready and types the message
// once the wait ends idle; a session that stopped or is waiting is left alone
// and reported by the wait's outcome. A pane that has ended by the time the
// message is typed was never given it, whatever the wait had just read, so the
// wait goes on until the row says how the session ended.
func typeWhenIdle(settings config.Settings, session store.Session, args ctlNewArgs) (store.Session, string, error) {
	w := newCtlWaiter(settings, args.timeout, false)
	defer w.close()
	// No pause before the first wait or the one that reads the ended pane.
	var pause time.Duration
	for attempt := 0; ; attempt++ {
		if attempt > 1 {
			pause, _ = w.pause()
		}
		time.Sleep(pause)
		row, outcome, err := w.untilTurnEnds(session)
		if err != nil || outcome != "idle" {
			return row, outcome, err
		}
		err = deliverTypedInitialMessage(settings, row, args.message)
		if !errors.Is(err, service.ErrPaneEnded) {
			return row, outcome, err
		}
		session = row
	}
}

// deliverTypedInitialMessage types message into a session whose agent takes its
// first prompt typed, now that its pane is alive and promoted.
func deliverTypedInitialMessage(settings config.Settings, row store.Session, message string) error {
	db, sessions, err := openDetachedService(settings, newAgentRegistry())
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	if err := sessions.DeliverTypedMessage(context.Background(), row, message); err != nil {
		return fmt.Errorf("deliver the message to %q: %w", row.Name, err)
	}
	return nil
}

// typesInitialMessage reports whether the agent kind takes its first prompt
// typed rather than on its command line.
func typesInitialMessage(kind string) bool {
	adapter, ok := newAgentRegistry().Lookup(kind)
	return ok && adapter.Capabilities().InitialMessage == "typed"
}

// untilTurnEnds runs the scoped reconcile until the wait ends (ctlWaitOutcome)
// and returns the row and the outcome: idle (a shell: its pane is alive),
// waiting, stopped or error, or timeout once the waiter's deadline has passed.
// The deadline bounds the whole wait, a pass in flight included: a pass that
// is still running when it passes is cancelled, and whatever it would have
// reported (a later row or a later failure) is not accepted.
func (w *ctlWaiter) untilTurnEnds(session store.Session) (store.Session, string, error) {
	ctx, cancel := w.context()
	defer cancel()
	for {
		row, err := w.pass(ctx, session.ID)
		if w.expired(ctx) {
			return session, "timeout", nil
		}
		if err != nil {
			return row, "", err
		}
		session = row
		outcome, done, err := w.turnOutcome(ctx, row)
		if w.expired(ctx) {
			return row, "timeout", nil
		}
		if err != nil {
			return row, "", err
		}
		if done {
			return w.rowAtOutcome(ctx, row, outcome)
		}
		pause, expired := w.pause()
		if expired {
			return row, "timeout", nil
		}
		time.Sleep(pause)
	}
}

// rowAtOutcome returns the row a finished wait reports with its outcome. The
// outcome is judged from the turn's events after the pass read the row, so an
// event committed between the two (the turn's Stop, with its status write in
// the same transaction) would leave the row older than the outcome it is
// printed beside; the row is read again once the outcome is final.
func (w *ctlWaiter) rowAtOutcome(ctx context.Context, row store.Session, outcome string) (store.Session, string, error) {
	latest, err := w.watch.Service.Store.GetSession(ctx, row.ID)
	if w.expired(ctx) {
		return row, "timeout", nil
	}
	if err != nil {
		return row, "", err
	}
	return latest, outcome, nil
}

// turnOutcome is ctlWaitOutcome with the own-turn rule: an agent's `idle` row
// ends the wait only when the first turn has ended. SessionStart (Claude,
// Codex) and Copilot's sessionStart after its prompt both leave the row `idle`
// before the launch prompt's turn has run, so the row alone cannot say it. The
// turn began at its first sign (a user_prompt_submitted or probe.running event,
// or a pass of this wait finding the row running by a probe), and it has ended
// as firstTurnEnded says: a stop event, a probe's idle after a probe saw the
// turn at work, or the transcript's reply with a probe of the pane after it
// reading idle. So a turn whose hooks were missed still ends the wait on what
// the pane probe saw. Once the prompt event exists, evidence is ordered by its
// moment rather than by its commit (promptedOutcome): a hook or probe applies
// to the row when its write commits, so the row can carry a status dated
// before the turn's own evidence. Stopped always ends the wait.
func (w *ctlWaiter) turnOutcome(ctx context.Context, row store.Session) (outcome string, done bool, err error) {
	w.noteTurnSign(row)
	if w.answeredDialog(row) {
		return "", false, nil
	}
	outcome, done = ctlWaitOutcome(row)
	if !w.ownTurn || row.Agent == "shell" || outcome == "stopped" {
		return outcome, done, nil
	}
	progress, err := w.watch.Service.Store.FirstTurnProgress(ctx, row.ID, w.turnSeenAt, w.turnRanAt)
	if err != nil {
		return "", false, err
	}
	if progress.Prompted {
		return w.promptedOutcome(ctx, row, progress, outcome)
	}
	return w.rowOutcome(ctx, row, progress, outcome)
}

// answeredDialog reports a row that still shows the folder-trust wait `answer`
// has just answered: the pane that ended after `No` is not yet reconciled.
func (w *ctlWaiter) answeredDialog(row store.Session) bool {
	return row.Status == "waiting" && row.StatusReason == "folder trust" && row.StatusAt <= w.answeredAt
}

// promptedOutcome judges the row of a session whose prompt event exists. The
// turn's own outcome event (store.FirstTurnVerdict: the newest stop, stop
// failure or question after the prompt in moment order) decides unless the
// row's status is dated after it: a status dated no later than that event (a
// start-up StopFailure or a start-up probe committed after the turn's own
// Stop) does not replace it. A status dated before the prompt is a start-up
// observation that says nothing of the turn, whatever it reads: with no
// outcome event the turn has ended only on what this wait's probes saw (a
// working sample then an idle one) or the transcript's reply, and it ends
// idle. Any other status is judged as it reads (rowOutcome).
func (w *ctlWaiter) promptedOutcome(ctx context.Context, row store.Session, progress store.TurnProgress, outcome string) (string, bool, error) {
	verdict, err := w.watch.Service.Store.FirstTurnVerdict(ctx, row.ID)
	if err != nil {
		return "", false, err
	}
	switch {
	case verdict.Outcome != "" && row.StatusAt <= verdict.At:
		return verdict.Outcome, true, nil
	case startupObservation(row, progress):
		return idleIf(w.probeSawTurnSettle(progress) || w.replySettled(ctx, row))
	}
	return w.rowOutcome(ctx, row, progress, outcome)
}

// startupObservation reports whether the row's status says nothing of the
// delivered turn: it is dated before the prompt event's moment, or it is a
// probe sample dated in the prompt's own millisecond. A capture is dated by
// the moment it was issued, so one issued inside the prompt's millisecond
// cannot be ordered after it: the tie goes to the turn's own scoped pair (a
// working then an idle sample after the prompt), never to the row a late
// start-up capture left behind. A hook dated in that millisecond is ordered by
// insertion instead (the turn's outcome events, FirstTurnVerdict).
func startupObservation(row store.Session, progress store.TurnProgress) bool {
	return row.StatusAt < progress.BeganAt || (row.StatusAt == progress.BeganAt && row.StatusSource == "probe")
}

// rowOutcome judges the row as it reads: idle once the first turn has ended
// (firstTurnEnded), waiting and error at once, anything else not yet.
func (w *ctlWaiter) rowOutcome(ctx context.Context, row store.Session, progress store.TurnProgress, outcome string) (string, bool, error) {
	switch outcome {
	case "idle":
		return idleIf(w.firstTurnEnded(ctx, row, progress))
	case "waiting", "error":
		return outcome, true, nil
	}
	return "", false, nil
}

// idleIf is the idle outcome when the turn has ended, and no outcome yet
// when it has not.
func idleIf(ended bool) (string, bool, error) {
	if ended {
		return "idle", true, nil
	}
	return "", false, nil
}

// noteTurnSign remembers the earliest and the latest working sample this
// wait has seen: this pass's pane probe reading the agent working, dated by
// the moment its capture was issued, and a row running by a probe, dated by
// its status_at (which a probe also stamps with that moment). Either is a sign the turn began that no event records. The latest
// is kept beside the earliest because the earliest may be a startup sample
// from before the delivered prompt, which the prompt hook then discards; the
// latest is what a working sample of the turn itself leaves. The pass's own
// sample time matters because a running verdict that repeats the row's status
// leaves its status_at at the startup sample. It also remembers the latest
// idle sample: this pass's probe reading the agent idle, or a row idle by a
// probe. A sample is evidence of its own moment, so a later write that
// replaces the row (a start-up hook or probe committing late) does not
// unmake it.
func (w *ctlWaiter) noteTurnSign(row store.Session) {
	if w.watch != nil && w.watch.VerdictAt > 0 {
		switch w.watch.Verdict {
		case "running":
			w.noteWorking(w.watch.VerdictAt)
		case "idle":
			w.idleAt = max(w.idleAt, w.watch.VerdictAt)
		}
	}
	if row.StatusSource == "probe" {
		switch row.Status {
		case "running":
			w.noteWorking(row.StatusAt)
		case "idle":
			w.idleAt = max(w.idleAt, row.StatusAt)
		}
	}
}

// noteWorking records a working sample taken at the millisecond at.
func (w *ctlWaiter) noteWorking(at int64) {
	if w.turnSeenAt == 0 || at < w.turnSeenAt {
		w.turnSeenAt = at
	}
	w.turnRanAt = max(w.turnRanAt, at)
}

// firstTurnEnded reports whether the first turn has ended: a stop event says
// so; or a probe read the agent idle after the moment a probe saw the
// agent working in that turn (each dated by when its capture was issued); or the agent's transcript holds its reply
// and a probe of the pane taken after that reply was read finds the agent idle,
// whether or not its prompt hook reached deck (a turn that ran between two
// samples, whose stop hook was missed, shows neither a stop nor a working
// probe). A probe's idle alone is not the end: the screen the agent shows
// before its turn is under way (a startup footer still in view after the
// prompt) reads idle too, and before the reply is written nothing else says
// the turn ran.
func (w *ctlWaiter) firstTurnEnded(ctx context.Context, row store.Session, progress store.TurnProgress) bool {
	return progress.Ended || w.probeSawTurnSettle(progress) || w.replySettled(ctx, row)
}

// probeSawTurnSettle reports whether a probe read the agent idle after a probe
// saw the turn at work (progress.RanAt): the latest idle sample this wait has
// seen (its own probe's, or a row idle by a probe) is dated after that moment.
// Every probe is dated by the moment its capture was issued; an idle sample
// in the working sample's own millisecond cannot be ordered after it.
func (w *ctlWaiter) probeSawTurnSettle(progress store.TurnProgress) bool {
	return progress.RanAt > 0 && w.idleAt > progress.RanAt
}

// replySettled reports whether a pass after the turn's reply was read probed
// the pane and read it idle. Until the reply is in the transcript it only
// looks; once it is, it has every later pass that may sample probe the idle
// row at once rather than at the sparse idle cadence, so a pane still at work
// (the reply was only the turn's first message) reads running and keeps the
// wait going, and a settled one ends it.
func (w *ctlWaiter) replySettled(ctx context.Context, row store.Session) bool {
	if w.replyRead {
		return w.watch.Verdict == "idle"
	}
	if _, err := w.watch.Service.LastAssistantMessage(ctx, row); err != nil {
		return false
	}
	w.replyRead, w.watch.ProbeIdle = true, true
	return false
}

// ctlNewView is the document `new --json` prints: the session as `show`
// prints it, and with --wait the outcome the wait ended with.
type ctlNewView struct {
	ctlSessionView
	Outcome string  `json:"outcome,omitempty"`
	Reply   *string `json:"reply,omitempty"`
	// GroupCreated is true when this call created the --group it named.
	GroupCreated bool `json:"group_created"`
}

// finishCtlNew prints the created session (its name, or its JSON document) and
// ends with the exit code of the wait, then attaches when asked and the
// session is fit to attach to.
func finishCtlNew(inv ctlInvocation, settings config.Settings, args ctlNewArgs, turn ctlTurn) int {
	row := turn.row
	if code := printCtlNew(inv, args, turn); code != 0 {
		return code
	}
	if turn.readErr != nil {
		return ctlFail(inv, ctlExitFailure, "session %q: its reply could not be read: %s", row.Name, ctlReadReason(turn.readErr))
	}
	if code := failCtlNewOutcome(inv, turn); code != 0 {
		return code
	}
	if !args.attach {
		return 0
	}
	client := tmux.ClientFor(settings.Socket, settings.TmuxMouse)
	if err := client.Attach(context.Background(), row.Slug); err != nil {
		return ctlFail(inv, ctlExitFailure, "%v", err)
	}
	return 0
}

// failCtlNewOutcome reports a wait that did not end idle with its exit code and
// the one line of cause on stderr; 0 when the turn ended well (or was not waited for).
func failCtlNewOutcome(inv ctlInvocation, turn ctlTurn) int {
	row := turn.row
	switch turn.outcome {
	case "waiting":
		return ctlFail(inv, ctlExitWaiting, ctlWaitingCause, row.Name)
	case "stopped", "error":
		return ctlFail(inv, ctlExitStopped, "session %q is %s", row.Name, row.Status)
	case "timeout":
		return ctlFail(inv, ctlExitTimeout, "timed out waiting for session %q (status %s)", row.Name, row.Status)
	}
	return 0
}

// printCtlNew writes the created session's name (then its reply, with --print),
// or its JSON document.
func printCtlNew(inv ctlInvocation, args ctlNewArgs, turn ctlTurn) int {
	if !args.asJSON {
		sayln(inv.stdout, agent.CleanName(turn.row.Name))
		if turn.replied {
			sayln(inv.stdout, agent.StripTerminalText(turn.reply))
		}
		return 0
	}
	view := ctlNewView{ctlSessionView: newCtlSessionView(turn.row), GroupCreated: args.groupCreated}
	if args.wait {
		view.Outcome = turn.outcome
	}
	if turn.replied {
		view.Reply = &turn.reply
	}
	if err := writeCtlJSON(inv.stdout, view); err != nil {
		return ctlFail(inv, ctlExitFailure, "%v", err)
	}
	return 0
}
