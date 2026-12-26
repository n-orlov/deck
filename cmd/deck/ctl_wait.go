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

// Exit codes a wait ends with (SPEC §3.4), besides 0-3.
const (
	ctlExitTimeout = 5
	ctlExitWaiting = 6
	ctlExitStopped = 7
)

func init() {
	registerCtlVerb(ctlVerb{
		name:         "wait",
		valueOptions: []string{"--timeout"},
		summary:      "block until a session's turn ends (--timeout <duration>, --json)",
		usage: `usage: deck [<profile>] -ctl wait <session> [--timeout <duration>] [--json]
Blocks until the session's turn has ended, with no TUI needed. The status is
read from the state database; while it waits, wait runs the liveness reconcile
and pane probe the TUI runs, for this one session only, capturing its pane no
more often than capture_min_interval.
  exit 0  the session reached idle (a shell session: its pane is alive)
  exit 6  the session is waiting for an answer (deck does not answer the dialog:
          open the session to answer it; a folder-trust dialog of claude or
          agy: read it with -ctl prompt and name an option to -ctl answer)
  exit 7  the session stopped or errored
  exit 5  --timeout (Go duration syntax, default none) elapsed first
--json prints one JSON object with the keys session, id, status and outcome
(idle, waiting, stopped, error or timeout) for every exit that ends the wait.
A session that matches nothing is exit 3. wait writes no event.`,
		run: runCtlWait,
	})
}

// ctlWaitingCause is the exit 6 line of `wait` and `new --wait`: the dialog is
// the user's to answer (SPEC §3.4).
const ctlWaitingCause = "session %q is waiting for an answer: deck does not answer the dialog: open the session to answer it" +
	" (a folder-trust dialog of claude or agy: read it with -ctl prompt and name an option to -ctl answer)"

// ctlWaitView is the document `wait --json` prints.
type ctlWaitView struct {
	Session string `json:"session"`
	ID      string `json:"id"`
	Status  string `json:"status"`
	Outcome string `json:"outcome"`
}

// ctlWaitArgs is a wait's parsed command line.
type ctlWaitArgs struct {
	ref     string
	timeout time.Duration // 0: none
	asJSON  bool
}

// parseCtlWaitArgs reads `<session> [--timeout <d>] [--json]`; a problem is
// printed as a usage error and ok is false.
func parseCtlWaitArgs(inv ctlInvocation) (parsed ctlWaitArgs, ok bool) {
	parsed, err := scanCtlWaitArgs(inv.args)
	if err != nil {
		ctlFail(inv, ctlExitUsage, "%v", err)
		return ctlWaitArgs{}, false
	}
	return parsed, true
}

func scanCtlWaitArgs(args []string) (parsed ctlWaitArgs, err error) {
	var positional []string
	timeoutText, haveTimeout := "", false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--json":
			parsed.asJSON = true
		case ctlWaitFlagIsTimeout(arg):
			if haveTimeout {
				return parsed, errors.New("--timeout is given twice")
			}
			haveTimeout = true
			if timeoutText, i, err = ctlTimeoutValue(args, i); err != nil {
				return parsed, err
			}
		case strings.HasPrefix(arg, "-") && arg != "-":
			return parsed, fmt.Errorf("unknown option %s", arg)
		default:
			positional = append(positional, arg)
		}
	}
	return finishCtlWaitArgs(parsed, positional, haveTimeout, timeoutText)
}

// finishCtlWaitArgs checks the one session and the --timeout text the scan
// collected.
func finishCtlWaitArgs(parsed ctlWaitArgs, positional []string, haveTimeout bool, timeoutText string) (ctlWaitArgs, error) {
	if len(positional) != 1 {
		return parsed, fmt.Errorf("wait takes exactly one session (a name or #<id>), got %d arguments", len(positional))
	}
	parsed.ref = positional[0]
	var err error
	if haveTimeout {
		parsed.timeout, err = parseCtlTimeout(timeoutText)
	}
	return parsed, err
}

// ctlWaitFlagIsTimeout reports whether arg is the --timeout option, in either
// of its two spellings.
func ctlWaitFlagIsTimeout(arg string) bool {
	return arg == "--timeout" || strings.HasPrefix(arg, "--timeout=")
}

// ctlTimeoutValue is the duration text of the --timeout at args[i]: after the
// `=`, or the next argument (whose index is returned).
func ctlTimeoutValue(args []string, i int) (text string, next int, err error) {
	if value, found := strings.CutPrefix(args[i], "--timeout="); found {
		return value, i, nil
	}
	if i+1 >= len(args) {
		return "", i, errors.New("--timeout needs a duration such as 30s or 5m")
	}
	return args[i+1], i + 1, nil
}

func parseCtlTimeout(text string) (time.Duration, error) {
	d, err := time.ParseDuration(text)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("--timeout %q is not a positive duration such as 30s or 5m", text)
	}
	return d, nil
}

// ctlWaitOutcome says whether the row ends the wait, and how. A shell has no
// turns and no agent signal (its probe always declines, SPEC §7), so it never
// holds the `idle` status: it has reached idle when its pane is alive and the
// row is promoted to `running` (PRD #138's definition, SPEC §3.4).
func ctlWaitOutcome(s store.Session) (outcome string, done bool) {
	switch s.Status {
	case "idle":
		return "idle", true
	case "running":
		if s.Agent == "shell" {
			return "idle", true
		}
	case "waiting":
		return "waiting", true
	case "stopped":
		return "stopped", true
	case "error":
		return "error", true
	}
	return "", false
}

func ctlWaitExitCode(outcome string) int {
	switch outcome {
	case "idle":
		return 0
	case "waiting":
		return ctlExitWaiting
	case "timeout":
		return ctlExitTimeout
	}
	return ctlExitStopped
}

// ctlWaiter is one wait in progress: the profile's settings, the read handle
// on its store, and the scoped reconcile service, opened by the first pass.
type ctlWaiter struct {
	settings config.Settings
	db       *store.Store
	deadline time.Time // zero: none
	// ownTurn makes an agent's idle end the wait only once the turn of the
	// message delivered at launch has begun and ended (turnOutcome).
	ownTurn bool
	// answeredAt is the millisecond at which `answer` saw its dialog gone: a
	// row still waiting for folder trust since no later than that is the
	// answered dialog, and does not end the wait. 0 for any other wait.
	answeredAt int64
	// turnSeenAt is the millisecond of the earliest working sample this wait
	// has seen: a pass's pane probe reading the agent working (at the moment
	// it sampled), or a row running by a probe (at its status_at); 0 until
	// then. The scoped pass records no event, so only the waiter can remember it.
	turnSeenAt int64
	// turnRanAt is the millisecond of the latest such sample: when the first
	// was a startup sample from before the prompt hook, the turn's own working
	// sample. A repeated running verdict leaves the row's status_at at the
	// startup sample, so the pass's own sample time is what dates it.
	turnRanAt int64
	// idleAt is the millisecond of the latest idle sample this wait has seen:
	// a pass's pane probe reading the agent idle, or a row idle by a probe; 0
	// until then.
	idleAt int64
	// replyRead is set once the agent's transcript was found holding the
	// turn's reply (firstTurnEnded); from then on every pass that may sample
	// probes the idle row (SessionWatch.ProbeIdle).
	replyRead bool
	watch     *service.SessionWatch
}

// pass runs one scoped reconcile and probe pass and returns the row after it.
func (w *ctlWaiter) pass(ctx context.Context, id string) (store.Session, error) {
	if w.watch == nil {
		watch, err := newCtlSessionWatch(ctx, w.settings, id)
		if err != nil {
			return store.Session{}, err
		}
		w.watch = watch
	}
	return w.watch.Pass(ctx)
}

func (w *ctlWaiter) close() {
	if w.watch != nil {
		_ = w.watch.Service.Store.Close()
	}
}

// context is the context every operation of the wait runs under: cancelled
// when the deadline passes, never when there is none.
func (w *ctlWaiter) context() (context.Context, context.CancelFunc) {
	if w.deadline.IsZero() {
		return context.WithCancel(context.Background())
	}
	return context.WithDeadline(context.Background(), w.deadline)
}

// expired reports whether the wait's deadline has passed, by the clock or by
// the cancellation of ctx. An operation that returns after it is not a result
// of the wait.
func (w *ctlWaiter) expired(ctx context.Context) bool {
	return ctx.Err() != nil || (!w.deadline.IsZero() && !time.Now().Before(w.deadline))
}

// pause is how long to sleep before the next pass: the reconcile interval,
// cut short by the deadline, and expired once the deadline has passed.
func (w *ctlWaiter) pause() (d time.Duration, expired bool) {
	d = w.settings.Reconcile
	if w.deadline.IsZero() {
		return d, false
	}
	left := time.Until(w.deadline)
	return min(d, left), left <= 0
}

func runCtlWait(inv ctlInvocation) int {
	args, ok := parseCtlWaitArgs(inv)
	if !ok {
		return ctlExitUsage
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
	w := &ctlWaiter{settings: settings, db: db}
	defer w.close()
	if args.timeout > 0 {
		w.deadline = time.Now().Add(args.timeout)
	}
	return w.run(inv, session, args.asJSON)
}

// run is the wait loop: the stored status first, then a scoped pass, then a
// sleep, until the status ends the wait or the deadline passes.
func (w *ctlWaiter) run(inv ctlInvocation, session store.Session, asJSON bool) int {
	ctx, cancel := w.context()
	defer cancel()
	for {
		if outcome, done := ctlWaitOutcome(session); done {
			return finishCtlWait(inv, session, outcome, asJSON)
		}
		row, err := w.pass(ctx, session.ID)
		if w.expired(ctx) {
			return finishCtlWait(inv, session, "timeout", asJSON)
		}
		if err != nil {
			return ctlFail(inv, ctlExitFailure, "%v", err)
		}
		session = row
		if outcome, done := ctlWaitOutcome(session); done {
			return finishCtlWait(inv, session, outcome, asJSON)
		}
		pause, expired := w.pause()
		if expired {
			return finishCtlWait(inv, session, "timeout", asJSON)
		}
		time.Sleep(pause)
		row, err = w.db.GetSession(ctx, session.ID)
		if w.expired(ctx) {
			return finishCtlWait(inv, session, "timeout", asJSON)
		}
		if err != nil {
			return ctlFail(inv, ctlExitFailure, "%v", err)
		}
		session = row
	}
}

// newCtlSessionWatch builds the scoped reconcile and probe pass a wait runs.
// The service it opens is the post-hook liveness pass's, plus the agent
// registry the probe needs; it offers no event hook, and the pass itself
// writes no event (service.SessionWatch). Its store is opened under the wait's
// ctx, so the open's own statements (a migration, the writer-binary record)
// stop at the wait's deadline too.
func newCtlSessionWatch(ctx context.Context, settings config.Settings, sessionID string) (*service.SessionWatch, error) {
	_, sessions, err := ctlWaitOpenService(ctx, settings, newAgentRegistry())
	if err != nil {
		return nil, fmt.Errorf("open the reconcile service: %w", err)
	}
	return &service.SessionWatch{
		Service: sessions, SessionID: sessionID,
		StaleAfter: settings.StaleAfter, CaptureMinInterval: settings.CaptureMinInterval,
	}, nil
}

// ctlWaitOpenService opens the store and service of a wait's scoped pass;
// tests substitute it to contend for the store as it opens.
var ctlWaitOpenService = openDetachedServiceContext

// ctlWaitLine is the human line a wait ends with: `<name>: <status>`, the
// row's status when the wait ended. A shell that reached idle holds `running`,
// so its line is `<name>: idle (status running)`.
func ctlWaitLine(s store.Session, outcome string) string {
	if outcome == "idle" && s.Status != "idle" {
		return fmt.Sprintf("%s: idle (status %s)", s.Name, s.Status)
	}
	return s.Name + ": " + s.Status
}

// finishCtlWait prints the result of a wait and returns its exit code.
func finishCtlWait(inv ctlInvocation, s store.Session, outcome string, asJSON bool) int {
	var document any
	if asJSON {
		document = ctlWaitView{Session: s.Name, ID: s.ID, Status: s.Status, Outcome: outcome}
	}
	return endCtlWait(inv, s, outcome, document)
}

// endCtlWait prints document (nil: the wait's human line) and the cause of a
// wait that did not end idle, and returns the wait's exit code.
func endCtlWait(inv ctlInvocation, s store.Session, outcome string, document any) int {
	code := ctlWaitExitCode(outcome)
	if document != nil {
		if err := writeCtlJSON(inv.stdout, document); err != nil {
			return ctlFail(inv, ctlExitFailure, "%v", err)
		}
	} else {
		sayf(inv.stdout, "%s\n", ctlWaitLine(s, outcome))
	}
	switch outcome {
	case "waiting":
		ctlFail(inv, code, ctlWaitingCause, s.Name)
	case "stopped", "error":
		ctlFail(inv, code, "session %q is %s", s.Name, s.Status)
	case "timeout":
		ctlFail(inv, code, "timed out waiting for session %q (status %s)", s.Name, s.Status)
	}
	return code
}
