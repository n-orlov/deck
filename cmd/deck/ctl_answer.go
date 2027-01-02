package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
)

func init() {
	registerCtlVerb(ctlVerb{
		name:         "answer",
		valueOptions: []string{"--timeout"},
		summary:      "answer a session's folder-trust dialog (--wait, --json)",
		usage: `usage: deck [<profile>] -ctl answer <session> [--wait [--timeout <duration>]] [--json] [--] <option>
Answers the folder-trust dialog of a claude (the "Trust this ...?" wording) or
agy session. Read it first with -ctl prompt, and accept only a folder your task
covers; otherwise ask the user. <option> is the whole label of one option now on
the screen, such as "Yes, I trust this folder" or "No, exit": one argument,
compared exactly. There is no shorthand, no default and no --force, and deck
never answers a dialog on its own.
answer moves the cursor with arrow keys, reads the pane again, and presses Enter
only when the cursor is on that option and the rest of the dialog, its folder
path included, has not changed; then it waits up to 5s for the dialog to go (a
pane that ended counts as gone). An accepted session becomes starting.
--wait then blocks and exits as -ctl wait does. When the session was created
with a first message that no turn has answered yet, it ends only once that
message's turn has ended: use answer --wait for this, not a later wait.
--timeout <duration> (Go duration syntax, positive, default none) bounds that
wait and needs --wait.
On success stdout holds "<name>: answered" (with --wait, the line wait prints);
with --json one object with the keys session, id, option and status, and with
--wait outcome.
  exit 0  answered (with --wait: the session reached idle)
  exit 2  a usage error, or an option that is not on the screen (the ones that
          are get listed)
  exit 3  no such session
  exit 4  no folder-trust dialog: none, another kind of dialog, another agent
          kind, or a stopped session
  exit 5  --wait --timeout elapsed
  exit 6  --wait: the session is waiting for an answer again
  exit 7  --wait: the session stopped or errored
  exit 1  the pane could not be read, the cursor did not reach the option, or
          the dialog or pane changed (no Enter was pressed); or the dialog was
          still shown after Enter` + ctlAddressUsage,
		run: runCtlAnswer,
	})
}

// ctlAnswerArgs is the parsed command line of `-ctl answer`.
type ctlAnswerArgs struct {
	ref         string
	option      string
	wait        bool
	haveTimeout bool          // --timeout was given, whatever its value
	timeout     time.Duration // 0: none
	asJSON      bool
}

// parseCtlAnswerArgs reads `<session>`, the options and `<option>`; an
// argument after a `--` is positional whatever it looks like.
func parseCtlAnswerArgs(args []string) (ctlAnswerArgs, error) {
	var out ctlAnswerArgs
	var positional []string
	switches := map[string]*bool{"--wait": &out.wait, "--json": &out.asJSON}
	options := true
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case options && arg == "--":
			options = false
		case !options || !strings.HasPrefix(arg, "-"):
			positional = append(positional, arg)
		case switches[arg] != nil:
			*switches[arg] = true
		case ctlWaitFlagIsTimeout(arg):
			next, err := out.setTimeout(args, i)
			if err != nil {
				return out, err
			}
			i = next
		default:
			return out, errors.New("unknown option " + arg)
		}
	}
	return finishCtlAnswerArgs(out, positional)
}

// setTimeout reads the --timeout at args[i] (a positive Go duration, so an
// empty value is an error, not an absent option) and returns the index of the
// last argument it used.
func (a *ctlAnswerArgs) setTimeout(args []string, i int) (int, error) {
	text, next, err := ctlTimeoutValue(args, i)
	if err != nil {
		return next, err
	}
	if a.haveTimeout {
		return next, errors.New("--timeout is given twice")
	}
	a.haveTimeout = true
	a.timeout, err = parseCtlTimeout(text)
	return next, err
}

// finishCtlAnswerArgs places the session and the option and refuses a
// --timeout that has no wait to bound.
func finishCtlAnswerArgs(out ctlAnswerArgs, positional []string) (ctlAnswerArgs, error) {
	if len(positional) != 2 {
		return out, fmt.Errorf("answer takes a session (a name or #<id>) and an option label, got %d arguments", len(positional))
	}
	out.ref, out.option = positional[0], positional[1]
	if out.haveTimeout && !out.wait {
		return out, errors.New("--timeout needs --wait: it bounds the wait that follows the answer")
	}
	return out, nil
}

// ctlAnswerView is the document `answer --json` prints.
type ctlAnswerView struct {
	Session string `json:"session"`
	ID      string `json:"id"`
	Option  string `json:"option"`
	Status  string `json:"status"`
	Outcome string `json:"outcome,omitempty"`
}

func runCtlAnswer(inv ctlInvocation) int {
	args, err := parseCtlAnswerArgs(inv.args)
	if err != nil {
		return ctlFail(inv, ctlExitUsage, "%v", err)
	}
	target, code := resolveCtlSession(inv, args.ref)
	if code != 0 {
		return code
	}
	inv, settings, session := target.inv, target.settings, target.session
	if code := checkCtlAnswerable(inv, session); code != 0 {
		return code
	}
	db, sessions, err := openDetachedService(settings, newAgentRegistry())
	if err != nil {
		return ctlFail(inv, ctlExitFailure, "%v", err)
	}
	defer func() { _ = db.Close() }()
	row, code := answerCtlDialog(inv, sessions, session, args.option)
	if code != 0 {
		return code
	}
	if args.wait {
		return waitCtlAnswer(inv, settings, db, row, args)
	}
	return printCtlAnswer(inv, row, args)
}

// checkCtlAnswerable refuses, before the pane is read, a session that can
// have no dialog to answer.
func checkCtlAnswerable(inv ctlInvocation, session store.Session) int {
	adapter, ok := newAgentRegistry().Lookup(session.Agent)
	if !ok || !agent.ReadsTrustDialog(adapter) {
		return ctlFail(inv, ctlExitRefused, "session %q runs %s: answer answers the folder-trust dialog of claude and agy only", session.Name, session.Agent)
	}
	if session.Status == "stopped" {
		return ctlFail(inv, ctlExitRefused, "session %q is stopped: it shows no dialog", session.Name)
	}
	return 0
}

// answerCtlDialog presses the named option of the session's folder-trust
// dialog, records it, waits for the dialog to go and moves an accepted row on.
// It returns the row as it then is.
func answerCtlDialog(inv ctlInvocation, sessions service.Service, session store.Session, option string) (store.Session, int) {
	ctx := context.Background()
	prompt, err := sessions.OpenTrustPrompt(ctx, session)
	if err == nil {
		err = prompt.Choose(ctx, option)
	}
	if err != nil {
		return session, ctlFail(inv, ctlAnswerExitCode(err), "session %q: %s", session.Name, ctlReadReason(err))
	}
	if err := sessions.RecordCtl(ctx, session.ID, "answer", &option); err != nil {
		return session, ctlFail(inv, ctlExitFailure, "session %q was answered but its audit record failed: %v", session.Name, err)
	}
	if err := prompt.Dismissed(ctx); err != nil {
		return session, ctlFail(inv, ctlExitFailure, "session %q was answered: %v", session.Name, err)
	}
	if strings.HasPrefix(option, "Yes, ") {
		if err := sessions.ResumeTrustedLaunch(ctx, session.ID); err != nil {
			return session, ctlFail(inv, ctlExitFailure, "session %q was answered: %v", session.Name, err)
		}
	}
	row, err := sessions.Store.GetSession(ctx, session.ID)
	if err != nil {
		return session, ctlFail(inv, ctlExitFailure, "session %q was answered: %v", session.Name, err)
	}
	return row, 0
}

// ctlAnswerExitCode maps a refusal or failure before Enter to its exit code.
func ctlAnswerExitCode(err error) int {
	var unknown *service.UnknownOptionError
	switch {
	case errors.As(err, &unknown):
		return ctlExitUsage
	case errors.Is(err, service.ErrNoLivePane), errors.Is(err, service.ErrNoTrustDialog):
		return ctlExitRefused
	}
	return ctlExitFailure
}

// printCtlAnswer writes the result of an answer that waited for nothing.
func printCtlAnswer(inv ctlInvocation, row store.Session, args ctlAnswerArgs) int {
	if !args.asJSON {
		sayf(inv.stdout, "%s: answered\n", row.Name)
		return 0
	}
	if err := writeCtlJSON(inv.stdout, ctlAnswerView{Session: row.Name, ID: row.ID, Option: args.option, Status: row.Status}); err != nil {
		return ctlFail(inv, ctlExitFailure, "%v", err)
	}
	return 0
}

// waitCtlAnswer is `answer --wait`: the wait `-ctl wait` does, or, while the
// first message the session was created with has had no turn, the wait `new
// --wait` does. The dialog just answered does not end it.
func waitCtlAnswer(inv ctlInvocation, settings config.Settings, db *store.Store, row store.Session, args ctlAnswerArgs) int {
	ownTurn, err := db.FirstMessagePending(context.Background(), row.ID)
	if err != nil {
		return ctlFail(inv, ctlExitFailure, "session %q was answered: %v", row.Name, err)
	}
	w := &ctlWaiter{settings: settings, ownTurn: ownTurn, answeredAt: settings.Clock.Now().UnixMilli()}
	defer w.close()
	if args.timeout > 0 {
		w.deadline = time.Now().Add(args.timeout)
	}
	row, outcome, err := w.untilTurnEnds(row)
	if err != nil {
		return ctlFail(inv, ctlExitFailure, "%v", err)
	}
	var document any
	if args.asJSON {
		document = ctlAnswerView{Session: row.Name, ID: row.ID, Option: args.option, Status: row.Status, Outcome: outcome}
	}
	return endCtlWait(inv, row, outcome, document)
}
