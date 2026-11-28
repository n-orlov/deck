package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
)

// ctlExitRefused is exit 4: the request is refused by the state or the nature of
// the session (SPEC §3.4).
const ctlExitRefused = 4

func init() {
	registerCtlVerb(ctlVerb{
		name:    "new",
		summary: "create and launch a session, optionally with a first prompt",
		usage: `usage: deck [<profile>] -ctl new [--agent KIND] [--name N] [--cwd DIR] [--permission P] [--] [<message>]
Creates and launches one session in the profile through the service the TUI's
create dialog uses, prints its name and exits 0. The options are deck new's:
--agent defaults to config.toml's agent key, --cwd to the working directory and
--permission to safe. A <message> is delivered as the session's first prompt:
an agent that takes a prompt on its command line (claude, codex, copilot, pi)
gets it there, for this launch only; a shell has it typed once its pane is
alive. A message that begins with - follows a "--" argument. The message is never stored
on the session, never written to the audit log and never sent again when the
session is resumed.
  exit 2  a usage error, such as an unknown option or kind
  exit 4  a multi-line message for an agent that cannot take one typed
  exit 1  the session could not be created (an unknown profile or a missing agent
          executable, for example); no session is left behind`,
		run: runCtlNew,
	})
}

// ctlNewArgs is the parsed command line of `-ctl new`.
type ctlNewArgs struct {
	create  newCreateArgs
	message string
}

// parseCtlNewArgs reads deck new's options (`--opt value` or `--opt=value`)
// and the one optional positional message; everything after a `--` argument is
// the message.
func parseCtlNewArgs(args []string) (ctlNewArgs, error) {
	var out ctlNewArgs
	targets := map[string]*string{"--agent": &out.create.agent, "--name": &out.create.name, "--cwd": &out.create.cwd, "--permission": &out.create.permission}
	messages, options := 0, true
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case options && arg == "--":
			options = false
		case !options || !strings.HasPrefix(arg, "-") || arg == "-":
			messages++
			out.message = arg
		default:
			next, err := setCtlNewOption(targets, args, i)
			if err != nil {
				return out, err
			}
			i = next
		}
	}
	if messages > 1 {
		return out, errors.New("new takes one message, got several arguments")
	}
	return out, nil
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
	*target = value
	return i, nil
}

func runCtlNew(inv ctlInvocation) int {
	args, err := parseCtlNewArgs(inv.args)
	if err != nil {
		return ctlFail(inv, ctlExitUsage, "%v", err)
	}
	settings, session, code := createCtlSession(inv, args)
	if code != 0 {
		return code
	}
	if code := deliverTypedInitialMessage(inv, settings, session, args.message); code != 0 {
		return code
	}
	sayln(inv.stdout, session.Name)
	return 0
}

// createCtlSession creates and launches the session `new` asked for, through
// the create service. The message rides in the create input, where an argv
// adapter puts it on the launch command line.
func createCtlSession(inv ctlInvocation, args ctlNewArgs) (config.Settings, store.Session, int) {
	settings, registry, input, code := ctlNewInput(inv, args)
	if code != 0 {
		return settings, store.Session{}, code
	}
	session, err := createDetachedSession(settings, registry, input)
	if errors.Is(err, service.ErrMultilineUntyped) {
		return settings, session, ctlFail(inv, ctlExitRefused, "%v", err)
	}
	if err != nil {
		return settings, session, ctlFail(inv, ctlExitFailure, "%v", err)
	}
	return settings, session, 0
}

// ctlNewInput resolves the profile's settings, the agent kind and the create
// service's input from the parsed command line.
func ctlNewInput(inv ctlInvocation, args ctlNewArgs) (config.Settings, *agent.Registry, service.AgentCreateInput, int) {
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, inv.profile)
	if err != nil {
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
	return settings, registry, input, 0
}

// deliverTypedInitialMessage types message into a session whose agent takes its
// first prompt typed: it waits, with no TUI, for the pane to be alive and
// promoted (a stopped or errored session ends the wait), then types it.
func deliverTypedInitialMessage(inv ctlInvocation, settings config.Settings, session store.Session, message string) int {
	if message == "" || !typesInitialMessage(session.Agent) {
		return 0
	}
	ctx := context.Background()
	w := &ctlWaiter{settings: settings}
	defer w.close()
	row, code := w.untilIdle(inv, session)
	if code != 0 {
		return code
	}
	db, sessions, err := openDetachedService(settings, newAgentRegistry())
	if err != nil {
		return ctlFail(inv, ctlExitFailure, "%v", err)
	}
	defer func() { _ = db.Close() }()
	if err := sessions.DeliverTypedMessage(ctx, row, message); err != nil {
		return ctlFail(inv, ctlExitFailure, "deliver the message to %q: %v", row.Name, err)
	}
	return 0
}

// typesInitialMessage reports whether the agent kind takes its first prompt
// typed rather than on its command line.
func typesInitialMessage(kind string) bool {
	adapter, ok := newAgentRegistry().Lookup(kind)
	return ok && adapter.Capabilities().InitialMessage == "typed"
}

// untilIdle runs the scoped reconcile until the session has reached idle (a
// shell: its pane is alive). A session that stopped or errored first is exit 7,
// one that is waiting for an answer is exit 6.
func (w *ctlWaiter) untilIdle(inv ctlInvocation, session store.Session) (store.Session, int) {
	for {
		row, err := w.pass(context.Background(), session.ID)
		if err != nil {
			return row, ctlFail(inv, ctlExitFailure, "%v", err)
		}
		outcome, done := ctlWaitOutcome(row)
		if done && outcome == "idle" {
			return row, 0
		}
		if done {
			return row, finishCtlWait(inv, row, outcome, false)
		}
		time.Sleep(w.settings.Reconcile)
	}
}
