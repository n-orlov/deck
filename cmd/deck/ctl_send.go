package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
)

func init() {
	registerCtlVerb(ctlVerb{
		name:         "send",
		valueOptions: []string{"-m", "--timeout"},
		summary:      "type a message into a session that is ready for it (--wait, --wait-turn, --resume, --ignore-input, --json)",
		usage: `usage: deck [<profile>] -ctl send <session> [--wait] [--wait-turn] [--resume] [--ignore-input]
                               [--timeout <duration>] [--json] [-m MSG | -] [--] [<message>]
Types the message into the session's pane, without attaching: as one bracketed
paste (so a multi-line message stays one prompt) when the agent reads one, then
one submit keystroke. The message is one source: the <message> argument, -m MSG,
or stdin (the argument -, or a stdin that is not a terminal when no other
source is given; one trailing newline is dropped). More than one source, an
empty message, or a message over 64 KiB is exit 2 and types nothing. A message
that begins with - follows a "--" argument.
The session's state decides:
  idle, error   the message is sent (a prompt typed into an errored agent
                leaves the error); a shell session whose pane is alive counts
                as idle
  running, starting
                refused (exit 4), unless --wait: send then blocks, as wait
                does, until the session is idle and sends
  waiting       always refused (exit 4: attach to answer it); exit 6 when it
                came up during --wait
  stopped       refused (exit 4), unless --resume: send resumes the session
                through the same path as the TUI's r key, waits for idle and
                sends. A lost conversation (see resume --help) is not resumed:
                exit 4, nothing sent; -ctl resume --fresh starts it blank
The pane is then read once, straight before typing:
  a dialog      nothing is typed, whatever status is stored: exit 4, or exit 6
                after a wait (every agent but shell). No option skips it
  typed text    the input line of claude, codex or copilot holds typed text:
                refused (exit 4), unless --wait: send then waits until it is
                gone, and types once the session is idle and its pane does not
                show the agent working. --ignore-input types anyway. A
                suggestion or placeholder is no typed text; an input line deck
                cannot read is sent to as before
--timeout <duration> (Go duration syntax, positive, default none) ends the
whole wait of --wait or --resume with exit 5, and nothing is sent (with
--wait-turn it also bounds the wait for the turn, below): for the
session, for its pane and for its input line, up to the first key typed. A message
has begun when its first key is handed to tmux: the timeout is checked straight
before that call, and a call to tmux that has started is never cancelled (deck
could not tell whether the text was typed). A message that has begun is typed to
its end. A session that stopped or errored
during the wait is exit 7. A multi-line message for an agent that cannot take a
bracketed paste is exit 4. So is a message to
an agent whose input holds an unsent rename command together with other text,
also with --wait or --ignore-input.
--wait-turn waits, once the message is sent, until the turn of that message has
begun and ended. Nothing from before the send counts. It ends as wait does:
  exit 0  the turn ended and the session is idle
  exit 6  the session is waiting for an answer
  exit 7  the session errored or stopped, or it is gone or launched again
  exit 5  --timeout elapsed first: the line says whether the message was sent
One --timeout covers the wait before the message and the wait for the turn. The
promise holds for a session to which nobody else submits before the turn ends.
A message that starts no turn (/clear) is waited for until --timeout. A shell
session has no turns: exit 4, nothing typed. It does not imply --wait.
On success stdout holds "<name>: sent"; with --json one object with the keys
session, id, status (the row's status when the message was sent) and bytes.
With --wait-turn "<name>: sent" is printed as soon as the message is sent,
before deck records it and whatever the exit code of the wait, and the object is
printed at the end of that wait, whatever its exit code, with the added key
outcome (idle, waiting, stopped, error or timeout). Nothing is written to stdout
when nothing was sent. The reverse does not hold: after exit 1 (deck itself
failed, also in its record of the message or in the wait for the turn) the
message may have been sent with no object printed.`,
		run: runCtlSend,
	})
}

// ctlSendArgs is the parsed command line of `-ctl send`.
type ctlSendArgs struct {
	ref     string
	message string // the <message> argument or -m's value
	sources int    // how many message sources were given: argument, -m, "-"
	stdin   bool   // the "-" source was given
	wait    bool
	// waitTurn waits for the turn of the message once it is sent.
	waitTurn bool
	resume   bool
	// ignoreInput types the message whatever the input line holds.
	ignoreInput bool
	timeout     time.Duration // 0: none
	asJSON      bool
}

// parseCtlSendArgs reads `<session>`, the options and the message sources; an
// argument after a `--` is positional whatever it looks like.
func parseCtlSendArgs(args []string) (ctlSendArgs, error) {
	var out ctlSendArgs
	var positional []string
	timeoutText := ""
	targets := map[string]*string{"-m": &out.message, "--timeout": &timeoutText}
	switches := map[string]*bool{
		"--wait": &out.wait, "--wait-turn": &out.waitTurn, "--resume": &out.resume, "--ignore-input": &out.ignoreInput, "--json": &out.asJSON,
	}
	options := true
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case options && arg == "--":
			options = false
		case options && arg == "-":
			out.stdin = true
			out.sources++
		case !options || !strings.HasPrefix(arg, "-"):
			positional = append(positional, arg)
		case switches[arg] != nil:
			*switches[arg] = true
		default:
			next, err := setCtlNewOption(targets, args, i)
			if err != nil {
				return out, err
			}
			out.sources += ctlMessageSources(arg)
			i = next
		}
	}
	return finishCtlSendArgs(out, positional, timeoutText)
}

// ctlMessageSources is how many message sources the option arg names: -m is one.
func ctlMessageSources(arg string) int {
	if strings.HasPrefix(arg, "-m") {
		return 1
	}
	return 0
}

// finishCtlSendArgs places the positional arguments (the session, then the
// message) and checks the --timeout text.
func finishCtlSendArgs(out ctlSendArgs, positional []string, timeoutText string) (ctlSendArgs, error) {
	if len(positional) == 0 || len(positional) > 2 {
		return out, fmt.Errorf("send takes a session (a name or #<id>) and a message, got %d arguments", len(positional))
	}
	out.ref = positional[0]
	if len(positional) == 2 {
		out.message = positional[1]
		out.sources++
	}
	if out.sources > 1 {
		return out, errors.New("a message comes from one source only: the <message> argument, -m, or stdin (-)")
	}
	if timeoutText != "" {
		var err error
		if out.timeout, err = parseCtlTimeout(timeoutText); err != nil {
			return out, err
		}
	}
	return out, nil
}

// ctlSendView is the document `send --json` prints.
type ctlSendView struct {
	Session string `json:"session"`
	ID      string `json:"id"`
	Status  string `json:"status"`
	Bytes   int    `json:"bytes"`
	// Outcome is how the sent message's turn ended; only --wait-turn has one.
	Outcome string `json:"outcome,omitempty"`
}

// ctlSendPlan is what the session's state asks `send` to do before typing.
type ctlSendPlan struct {
	resume  bool   // resume a stopped session first
	wait    bool   // wait for idle before typing
	refusal string // non-empty: the state refuses the send
}

// planCtlSend applies the `send` state rules (SPEC §3.4) to the stored row.
func planCtlSend(s store.Session, args ctlSendArgs) ctlSendPlan {
	if outcome, _ := ctlWaitOutcome(s); outcome == "idle" || s.Status == "error" {
		return ctlSendPlan{}
	}
	switch s.Status {
	case "running", "starting":
		if args.wait {
			return ctlSendPlan{wait: true}
		}
		return ctlSendPlan{refusal: fmt.Sprintf("session %q is %s: send needs it idle (--wait blocks until it is)", s.Name, s.Status)}
	case "stopped":
		if args.resume {
			return ctlSendPlan{resume: true, wait: true}
		}
		return ctlSendPlan{refusal: fmt.Sprintf("session %q is stopped: --resume resumes it first", s.Name)}
	case "waiting":
		return ctlSendPlan{refusal: ctlSendWaitingRefusal(s.Name)}
	}
	return ctlSendPlan{refusal: fmt.Sprintf("session %q has status %q: send needs it idle", s.Name, s.Status)}
}

// ctlSendWaitingRefusal is the refusal of a session that is waiting for an
// answer before any wait was made.
func ctlSendWaitingRefusal(name string) string {
	return fmt.Sprintf("session %q is waiting for an answer: send never answers it, attach instead", name)
}

func runCtlSend(inv ctlInvocation) int {
	args, err := parseCtlSendArgs(inv.args)
	if err != nil {
		return ctlFail(inv, ctlExitUsage, "%v", err)
	}
	message, code := readCtlMessage(inv, args.message, args.sources, args.stdin)
	if code != 0 {
		return code
	}
	if message == "" {
		return ctlFail(inv, ctlExitUsage, "the message is empty")
	}
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, inv.profile)
	if err != nil {
		return ctlFail(inv, ctlExitFailure, "configuration: %v", err)
	}
	db, code := openCtlStore(inv)
	if db == nil {
		return code
	}
	defer func() { _ = db.Close() }()
	session, found, err := findCtlSession(context.Background(), db, args.ref)
	if err != nil {
		return ctlFail(inv, ctlExitFailure, "%v", err)
	}
	if !found {
		return ctlFail(inv, ctlExitNotFound, "no session %q", args.ref)
	}
	sender := ctlSender{inv: inv, settings: settings, args: args, message: message}
	return sender.run(session)
}

// ctlSender is one send in progress.
type ctlSender struct {
	inv      ctlInvocation
	settings config.Settings
	args     ctlSendArgs
	message  string
	// waiter runs every wait of the send, under the one --timeout.
	waiter *ctlWaiter
	// boundary is read for --wait-turn as the message is typed.
	boundary *service.TurnBoundary
}

// run applies the state rules, resumes and waits as they ask, then types.
func (s ctlSender) run(session store.Session) int {
	if err := s.checkTypeable(session); err != nil {
		return ctlFail(s.inv, ctlExitRefused, "%v", err)
	}
	if s.args.waitTurn && session.Agent == "shell" {
		return ctlFail(s.inv, ctlExitRefused, "session %q is a shell: it has no turns to wait for: nothing was sent", session.Name)
	}
	plan := planCtlSend(session, s.args)
	if plan.refusal != "" {
		return ctlFail(s.inv, ctlExitRefused, "%s", plan.refusal)
	}
	s.waiter = &ctlWaiter{settings: s.settings}
	defer s.waiter.close()
	s.boundary = &service.TurnBoundary{}
	row := session
	if plan.resume {
		var code int
		if row, code = s.resumeSession(session); code != 0 {
			return code
		}
	}
	if plan.wait {
		var code int
		if row, code = s.waitForIdle(row); code != 0 {
			return code
		}
	}
	return s.deliver(session, row, plan.wait)
}

// checkTypeable refuses, before anything is waited for, a message the
// session's agent cannot take typed.
func (s ctlSender) checkTypeable(session store.Session) error {
	adapter, ok := newAgentRegistry().Lookup(session.Agent)
	if !ok {
		return fmt.Errorf("no adapter for agent kind %q", session.Agent)
	}
	return service.CheckTypedMessage(adapter.Capabilities(), s.message)
}

// resumeSession resumes a stopped session through the service the TUI's `r`
// key uses (launch lease included). A session another client is already
// starting, or whose pane is already up, is waited for like a resumed one.
func (s ctlSender) resumeSession(session store.Session) (store.Session, int) {
	db, sessions, err := openDetachedService(s.settings, newAgentRegistry())
	if err != nil {
		return session, ctlFail(s.inv, ctlExitFailure, "%v", err)
	}
	defer func() { _ = db.Close() }()
	row, outcome, err := sessions.Resume(context.Background(), session.ID)
	switch {
	case outcome == service.ResumeNotLeasable && err != nil:
		return row, ctlFail(s.inv, ctlExitRefused, "session %q cannot be resumed: %v%s", session.Name, err, ctlSendLostHint(err))
	case outcome == service.ResumeNotLeasable:
		return row, ctlFail(s.inv, ctlExitRefused, "session %q cannot be resumed: it is %s", session.Name, row.Status)
	case err != nil:
		return row, ctlFail(s.inv, ctlExitFailure, "resume session %q: %v", session.Name, err)
	}
	return row, 0
}

// ctlSendLostHint follows the refusal of a lost conversation with the verb
// that starts it blank (R543); any other refusal gets none.
func ctlSendLostHint(err error) string {
	if errors.Is(err, service.ErrConversationLost) {
		return "; nothing was sent: -ctl resume --fresh starts the blank one"
	}
	return ""
}

// startWait starts the send's --timeout, once: a later wait gets what is left.
func (s ctlSender) startWait() {
	if s.args.timeout > 0 && s.waiter.deadline.IsZero() {
		s.waiter.deadline = time.Now().Add(s.args.timeout)
	}
}

// waitForIdle blocks until the session is idle, as `wait` does, ending the
// send with the wait's own codes when it is not.
func (s ctlSender) waitForIdle(session store.Session) (store.Session, int) {
	s.startWait()
	row, outcome, err := s.waiter.untilTurnEnds(session)
	switch {
	case err != nil:
		return row, ctlFail(s.inv, ctlExitFailure, "%v", err)
	case outcome == "timeout":
		return row, ctlFail(s.inv, ctlExitTimeout, "timed out waiting for session %q to be idle (status %s): nothing was sent", row.Name, row.Status)
	case outcome != "idle":
		return row, s.endedWait(row, outcome)
	}
	return row, 0
}

// endedWait ends a send whose wait met a session that is waiting, stopped or
// errored.
func (s ctlSender) endedWait(row store.Session, outcome string) int {
	if outcome == "waiting" {
		return s.dialogRefusal(row, true)
	}
	return ctlFail(s.inv, ctlExitStopped, "session %q is %s: nothing was sent", row.Name, row.Status)
}

// dialogRefusal ends a send that met a dialog, with the codes a stored
// `waiting` gets: exit 6 when the send had waited first, else exit 4.
func (s ctlSender) dialogRefusal(row store.Session, waited bool) int {
	if waited {
		return ctlFail(s.inv, ctlExitWaiting, "session %q is waiting for an answer: nothing was sent", row.Name)
	}
	return ctlFail(s.inv, ctlExitRefused, "%s", ctlSendWaitingRefusal(row.Name))
}

// ctlSendAfterWait runs once a send has waited for the session all it will,
// before it takes the pane, and ctlSendBeforeRecord once the message is typed,
// before its audit record; tests substitute them.
var ctlSendAfterWait, ctlSendBeforeRecord = func() {}, func() {}

// ctlSendContext is the context one look at the pane types under; tests
// substitute it to meet a deadline that has passed before its timer fired.
var ctlSendContext = (*ctlWaiter).context

// ctlSendBetweenLooks runs each time a send has let the pane go to wait for
// typed text to leave the input line, with the moment the wait ends (zero:
// none); tests substitute it to change what the next look meets.
var ctlSendBetweenLooks = func(time.Time) {}

// inputTimeout ends a send whose --timeout passed while it waited for typed
// text to leave the input line.
func (s ctlSender) inputTimeout(row store.Session) int {
	return ctlFail(s.inv, ctlExitTimeout, "timed out waiting for session %q: its input line held text (status %s): nothing was sent", row.Name, row.Status)
}

// nextLook waits, the pane not held, until the input line is worth another
// look: the row is read again, and one that is running or starting is waited
// for. began is the row as the send found it: an `error` it still holds by that
// same verdict stays sendable.
func (s ctlSender) nextLook(began, row store.Session) (store.Session, int) {
	ctx, cancel := s.waiter.context()
	defer cancel()
	for {
		ctlSendBetweenLooks(s.waiter.deadline)
		pause, expired := s.waiter.pause()
		if expired {
			return row, s.inputTimeout(row)
		}
		time.Sleep(pause)
		next, err := s.waiter.pass(ctx, row.ID)
		if s.waiter.expired(ctx) {
			return row, s.inputTimeout(row)
		}
		if err != nil {
			return row, ctlFail(s.inv, ctlExitFailure, "%v", err)
		}
		row = next
		outcome, done := ctlWaitOutcome(row)
		switch {
		case !done: // running or starting
		case outcome == "idle" || sameErrorVerdict(began, row):
			return row, 0
		default:
			return row, s.endedWait(row, outcome)
		}
	}
}

// sameErrorVerdict reports that row still holds the `error` of began: the
// same status since the same moment.
func sameErrorVerdict(began, row store.Session) bool {
	return began.Status == "error" && row.Status == "error" && row.StatusAt == began.StatusAt
}

// deliver types the message and prints the result, unless the pane shows a
// dialog or typed text. With --wait it looks again until the typed text is
// gone, letting the pane go in between. began is the row as the send found it,
// and waited reports that the send waited for the session first.
func (s ctlSender) deliver(began, row store.Session, waited bool) int {
	if s.args.wait || s.args.waitTurn {
		s.startWait()
	}
	ctlSendAfterWait()
	db, sessions, err := openDetachedService(s.settings, newAgentRegistry())
	if err != nil {
		return ctlFail(s.inv, ctlExitFailure, "%v", err)
	}
	defer func() { _ = db.Close() }()
	held := false // the input held text, and the send waits for it to go
	for {
		err := s.typeOnce(sessions, row, held)
		if err == nil {
			return s.sent(sessions, row)
		}
		if !s.looksAgain(err, held) {
			return s.untyped(sessions, row, err, waited, held)
		}
		held = true
		var code int
		if row, code = s.nextLook(began, row); code != 0 {
			return code
		}
	}
}

// looksAgain reports a pane that a waiting send looks at again: typed text,
// and after it a working agent or a pane that has just ended.
func (s ctlSender) looksAgain(err error, held bool) bool {
	if errors.Is(err, service.ErrInputTyped) {
		return s.args.wait
	}
	return held && (errors.Is(err, service.ErrAgentWorking) || errors.Is(err, service.ErrPaneEnded))
}

// untyped ends a send whose message was not typed, for the cause err. An
// unsent rename stays the cause when the time ran out on it.
func (s ctlSender) untyped(sessions service.Service, row store.Session, err error, waited, held bool) int {
	switch {
	case errors.Is(err, service.ErrDialogOnPane):
		return s.dialogRefusal(row, waited || held)
	case errors.Is(err, service.ErrInputTyped):
		return ctlFail(s.inv, ctlExitRefused, "session %q has typed text in its input line: nothing was sent (--wait waits until it is gone, --ignore-input types anyway)", row.Name)
	case errors.Is(err, service.ErrSendExpired) && !errors.Is(err, service.ErrUnsentRename):
		return s.expiredBeforeTyping(sessions, row, held)
	}
	return ctlFail(s.inv, typeMessageExitCode(err), "send to %q: %v", row.Name, err)
}

// expiredBeforeTyping ends a send whose --timeout passed before its first key.
// One that never got to judge the input line, another delivery having the pane,
// reads it now, to name typed text as what it waited for.
func (s ctlSender) expiredBeforeTyping(sessions service.Service, row store.Session, held bool) int {
	if held || !s.args.ignoreInput && sessions.ReadInput(context.Background(), row) == agent.InputTyped {
		return s.inputTimeout(row)
	}
	return ctlFail(s.inv, ctlExitTimeout, "timed out waiting to type into session %q (status %s): nothing was sent", row.Name, row.Status)
}

// typeOnce takes the pane, judges it and types the message. The send's
// --timeout, once it runs, ends all of it up to the first key.
func (s ctlSender) typeOnce(sessions service.Service, row store.Session, held bool) error {
	ctx, cancel := ctlSendContext(s.waiter)
	defer cancel()
	checks := service.SendChecks{IgnoreInput: s.args.ignoreInput, AfterTypedText: held}
	if s.args.waitTurn {
		checks.BeforeTyping = func(ctx context.Context, pane string) (err error) {
			*s.boundary, err = sessions.ReadTurnBoundary(ctx, row, pane)
			return err
		}
	}
	return sessions.TypeMessage(ctx, row, s.message, checks)
}

// saySent prints the plain line of a message that was typed; --json prints its
// object instead.
func (s ctlSender) saySent(row store.Session) {
	if !s.args.asJSON {
		sayf(s.inv.stdout, "%s: sent\n", row.Name)
	}
}

// sent records and prints a message that was typed. With --wait-turn the plain
// line is printed first: neither the record nor the turn holds it back.
func (s ctlSender) sent(sessions service.Service, row store.Session) int {
	if s.args.waitTurn {
		s.saySent(row)
	}
	ctlSendBeforeRecord()
	if err := sessions.RecordCtl(context.Background(), row.ID, "send", &s.message); err != nil {
		return ctlFail(s.inv, ctlExitFailure, "message to %q was sent but its audit record failed: %v", row.Name, err)
	}
	if s.args.waitTurn {
		return s.awaitTurn(row, *s.boundary)
	}
	s.saySent(row)
	if s.args.asJSON {
		if err := writeCtlJSON(s.inv.stdout, ctlSendView{Session: row.Name, ID: row.ID, Status: row.Status, Bytes: len(s.message)}); err != nil {
			return ctlFail(s.inv, ctlExitFailure, "%v", err)
		}
	}
	return 0
}

// typeMessageExitCode maps a TypeMessage failure to its exit code: a message
// the agent cannot take typed (multi-line without bracketed paste, holding a
// control character, or bound for an input with an unsent rename in it) is
// refused with exit 4, anything else is exit 1.
func typeMessageExitCode(err error) int {
	if errors.Is(err, service.ErrMultilineUntyped) || errors.Is(err, service.ErrControlCharacter) || errors.Is(err, service.ErrUnsentRename) {
		return ctlExitRefused
	}
	return ctlExitFailure
}
