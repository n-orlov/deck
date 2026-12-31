package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
)

func init() {
	registerCtlVerb(ctlVerb{
		name:         "send",
		valueOptions: []string{"-m", "--timeout"},
		summary:      "type a message into a session that is ready for it (--wait, --resume, --json)",
		usage: `usage: deck [<profile>] -ctl send <session> [--wait] [--resume] [--timeout <duration>] [--json]
                               [-m MSG | -] [--] [<message>]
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
                came up during --wait. A qwen or agy pane is probed once
                before typing, and a dialog on it refuses the send the same
                way whatever the stored status
  stopped       refused (exit 4), unless --resume: send resumes the session
                through the same path as the TUI's r key, waits for idle and
                sends. A lost conversation (see resume --help) is not resumed:
                exit 4, nothing sent; -ctl resume --fresh starts it blank
--timeout <duration> (Go duration syntax, positive, default none) ends the
wait --wait or --resume starts with exit 5, and nothing is sent. A session
that stopped or errored during the wait is exit 7. A multi-line message for an
agent that cannot take a bracketed paste is exit 4. So is a message to an agent
whose input holds an unsent rename command together with other text.
On success stdout holds "<name>: sent"; with --json one object with the keys
session, id, status (the row's status when the message was sent) and bytes.
Nothing is written to stdout when nothing was sent.`,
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
	resume  bool
	timeout time.Duration // 0: none
	asJSON  bool
}

// parseCtlSendArgs reads `<session>`, the options and the message sources; an
// argument after a `--` is positional whatever it looks like.
func parseCtlSendArgs(args []string) (ctlSendArgs, error) {
	var out ctlSendArgs
	var positional []string
	timeoutText := ""
	targets := map[string]*string{"-m": &out.message, "--timeout": &timeoutText}
	switches := map[string]*bool{"--wait": &out.wait, "--resume": &out.resume, "--json": &out.asJSON}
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
}

// run applies the state rules, resumes and waits as they ask, then types.
func (s ctlSender) run(session store.Session) int {
	if err := s.checkTypeable(session); err != nil {
		return ctlFail(s.inv, ctlExitRefused, "%v", err)
	}
	plan := planCtlSend(session, s.args)
	if plan.refusal != "" {
		return ctlFail(s.inv, ctlExitRefused, "%s", plan.refusal)
	}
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
	return s.deliver(row, plan.wait)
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

// waitForIdle blocks until the session is idle, as `wait` does, ending the
// send with the wait's own codes when it is not.
func (s ctlSender) waitForIdle(session store.Session) (store.Session, int) {
	w := &ctlWaiter{settings: s.settings}
	defer w.close()
	if s.args.timeout > 0 {
		w.deadline = time.Now().Add(s.args.timeout)
	}
	row, outcome, err := w.untilTurnEnds(session)
	switch {
	case err != nil:
		return row, ctlFail(s.inv, ctlExitFailure, "%v", err)
	case outcome == "waiting":
		return row, ctlFail(s.inv, ctlExitWaiting, "session %q is waiting for an answer: nothing was sent", row.Name)
	case outcome == "stopped" || outcome == "error":
		return row, ctlFail(s.inv, ctlExitStopped, "session %q is %s: nothing was sent", row.Name, row.Status)
	case outcome == "timeout":
		return row, ctlFail(s.inv, ctlExitTimeout, "timed out waiting for session %q to be idle (status %s): nothing was sent", row.Name, row.Status)
	}
	return row, 0
}

// paneRefusal probes the pane of an agent that is probed before a send and
// ends the send when it shows a dialog, with the codes a stored `waiting`
// gets: exit 6 when the send waited for the session first, else exit 4. A pane
// that cannot be read ends it with exit 1. 0 lets the send go on.
func (s ctlSender) paneRefusal(sessions service.Service, row store.Session, waited bool) int {
	dialog, err := sessions.PaneRefusesSend(context.Background(), row)
	switch {
	case err != nil:
		return ctlFail(s.inv, ctlExitFailure, "send to %q: %v", row.Name, err)
	case !dialog:
		return 0
	case waited:
		return ctlFail(s.inv, ctlExitWaiting, "session %q is waiting for an answer: nothing was sent", row.Name)
	}
	return ctlFail(s.inv, ctlExitRefused, "%s", ctlSendWaitingRefusal(row.Name))
}

// deliver types the message and prints the result, unless the pane of an agent
// that is probed before a send shows a dialog. waited reports that the send
// waited for the session first.
func (s ctlSender) deliver(row store.Session, waited bool) int {
	db, sessions, err := openDetachedService(s.settings, newAgentRegistry())
	if err != nil {
		return ctlFail(s.inv, ctlExitFailure, "%v", err)
	}
	defer func() { _ = db.Close() }()
	if code := s.paneRefusal(sessions, row, waited); code != 0 {
		return code
	}
	if err := sessions.TypeMessage(context.Background(), row, s.message); err != nil {
		return ctlFail(s.inv, typeMessageExitCode(err), "send to %q: %v", row.Name, err)
	}
	if err := sessions.RecordCtl(context.Background(), row.ID, "send", &s.message); err != nil {
		return ctlFail(s.inv, ctlExitFailure, "message to %q was sent but its audit record failed: %v", row.Name, err)
	}
	if s.args.asJSON {
		if err := writeCtlJSON(s.inv.stdout, ctlSendView{Session: row.Name, ID: row.ID, Status: row.Status, Bytes: len(s.message)}); err != nil {
			return ctlFail(s.inv, ctlExitFailure, "%v", err)
		}
		return 0
	}
	sayf(s.inv.stdout, "%s: sent\n", row.Name)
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
