package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
)

func init() {
	registerCtlVerb(ctlVerb{
		name:    "resume",
		summary: "resume a stopped session, as the TUI's r key does",
		usage: `usage: deck [<profile>] -ctl resume <session> [--fresh] [--json]
Relaunches a stopped session's conversation through the service the TUI's r key
uses (launch lease, pre_launch and the adapter's resume argv included), and
returns once the pane is up: it does not wait for the agent (use wait). An error
row with no conversation id (codex exited before its first prompt) whose process
has ended is launched plainly. Any other session that is not stopped, an archived
one, or one another client is already starting is exit 4 and nothing changes; a
stopped row whose pane is already up is adopted
and reported as resumed. On success stdout holds "<name>: resumed"; with --json
one object {"session","id","status","action"}.
A claude or qwen conversation that had a message and whose transcript is gone is
lost: resume would start a blank conversation in its place, so it is exit 4 and
nothing changes. --fresh says yes to that blank conversation, and the "note" of
--json (a stderr line otherwise) says it was started. On a session whose
conversation is not lost --fresh changes nothing.
  exit 3  no such session
  exit 4  the session's state refuses it, or its conversation is lost and
          --fresh was not given` + ctlAddressUsage,
		run: runCtlResume,
	})
	registerCtlVerb(ctlVerb{
		name:    "stop",
		summary: "stop a running session (kill its pane, keep the conversation), as the TUI's x key does",
		usage: `usage: deck [<profile>] -ctl stop <session> [--json]
Kills the session's tmux session through the service the TUI's x key uses. The
row becomes stopped and resumable; its conversation and cwd are never touched. A
session that is already stopped is exit 4. On success stdout holds "<name>:
stopped"; with --json one object {"session","id","status","action"}.
  exit 3  no such session
  exit 4  the session is already stopped` + ctlAddressUsage,
		run: runCtlStop,
	})
	registerCtlVerb(ctlVerb{
		name:    "rename",
		summary: "rename a session, pushing the name into a running agent that takes one",
		usage: `usage: deck [<profile>] -ctl rename <session> [--json] [--] <new-name>
Renames the session through the service the TUI's rename dialog uses: deck's own
name changes (the tmux identity never does) and an agent whose adapter takes a
pushed name, while running, is sent it. A name that begins with - follows a "--"
argument. A blank name is exit 2; a name another session holds is exit 1. On
success stdout holds "<old>: renamed to <new>"; with --json one object
{"session","id","status","action","previous","pushed"} and, when the push was
refused or failed, "note" naming why (the rename itself stands).
  exit 3  no such session` + ctlAddressUsage,
		run: runCtlRename,
	})
	registerCtlVerb(ctlVerb{
		name:    "delete",
		summary: "delete a session (kill its pane, tombstone the row), as the TUI's dd does",
		usage: `usage: deck [<profile>] -ctl delete <session> [--yes] [--json]
Kills the session's pane if it has one and tombstones the row through the service
the TUI's dd uses: the row leaves every list at once and is reaped, with its
events and per-session files, by the next open of the profile once the delete
grace window has passed. The cwd and the agent's transcript are never touched.
Without --yes a terminal on stdin is asked: delete "<name>"? [y/N]
and only a line that is exactly y deletes (any other answer is exit 1, nothing
deleted); a stdin that is not a terminal is exit 2 and nothing is deleted. On
success stdout holds "<name>: deleted"; with --json one object
{"session","id","status","action"} and, when a post_destroy hook failed, "note".
  exit 3  no such session` + ctlAddressUsage,
		run: runCtlDelete,
	})
}

// ctlLifecycleView is the document a lifecycle verb's --json prints. Status is
// the row's status after the action; Previous and Pushed belong to rename only,
// Note to rename, delete and resume.
type ctlLifecycleView struct {
	Session  string `json:"session"`
	ID       string `json:"id"`
	Status   string `json:"status"`
	Action   string `json:"action"`
	Previous string `json:"previous,omitempty"`
	Pushed   *bool  `json:"pushed,omitempty"`
	Note     string `json:"note,omitempty"`
}

// ctlLifecycle is one lifecycle verb in progress: the open store and service,
// and the session its <session> argument named.
type ctlLifecycle struct {
	inv     ctlInvocation
	db      *store.Store
	svc     service.Service
	session store.Session
	asJSON  bool
	yes     bool
	fresh   bool     // resume's --fresh
	extra   []string // the positional arguments after <session>
}

// parseCtlLifecycleArgs splits the verb's arguments: --json, --yes (when the
// verb takes it), resume's --fresh, and after a `--` everything is positional. wantExtra is how
// many positional arguments follow <session>.
func parseCtlLifecycleArgs(inv ctlInvocation, takesYes bool, wantExtra int) (ref string, l ctlLifecycle, ok bool) {
	positional, options := []string{}, true
	for _, arg := range inv.args {
		kind := ctlLifecycleArgKind(arg, options, takesYes)
		if kind == "unknown" && arg == "--fresh" && inv.verb == "resume" {
			kind = "fresh"
		}
		switches := map[string]*bool{"json": &l.asJSON, "yes": &l.yes, "fresh": &l.fresh}
		switch {
		case kind == "end":
			options = false
		case switches[kind] != nil:
			*switches[kind] = true
		case kind == "unknown":
			ctlFail(inv, ctlExitUsage, "unknown option %s", arg)
			return "", l, false
		default:
			positional = append(positional, arg)
		}
	}
	if len(positional) != 1+wantExtra {
		ctlFail(inv, ctlExitUsage, "%s takes %s, got %d arguments", inv.verb, ctlLifecycleOperands[wantExtra], len(positional))
		return "", l, false
	}
	l.inv, l.extra = inv, positional[1:]
	return positional[0], l, true
}

// ctlLifecycleArgKind classifies one argument: "end" (--), "json", "yes",
// "unknown" (an option the verb lacks) or "operand". After a -- everything is
// an operand.
func ctlLifecycleArgKind(arg string, options, takesYes bool) string {
	switch {
	case !options:
		return "operand"
	case arg == "--":
		return "end"
	case arg == "--json":
		return "json"
	case arg == "--yes" && takesYes:
		return "yes"
	case strings.HasPrefix(arg, "-") && arg != "-":
		return "unknown"
	}
	return "operand"
}

// ctlLifecycleOperands words what a lifecycle verb takes, by how many
// arguments follow <session>.
var ctlLifecycleOperands = [...]string{"exactly one session (a name or #<id>)", "a session (a name or #<id>) and the new name"}

// openCtlLifecycle opens the profile's store and service and resolves ref; a
// code other than 0 says it was already reported, and the caller owes db.Close
// only when the code is 0.
func openCtlLifecycle(l ctlLifecycle, ref string) (ctlLifecycle, int) {
	target, code := resolveCtlSession(l.inv, ref)
	if code != 0 {
		return l, code
	}
	l.inv = target.inv // an address moves the whole verb to its profile
	db, svc, err := openDetachedService(target.settings, newAgentRegistry())
	if err != nil {
		return l, ctlFail(l.inv, ctlExitFailure, "%v", err)
	}
	l.db, l.svc, l.session = db, svc, target.session
	return l, 0
}

// finish prints the verb's result: its one line, or the --json document.
func (l ctlLifecycle) finish(view ctlLifecycleView, line string) int {
	if l.asJSON {
		if err := writeCtlJSON(l.inv.stdout, view); err != nil {
			return ctlFail(l.inv, ctlExitFailure, "%v", err)
		}
		return 0
	}
	sayln(l.inv.stdout, agent.StripTerminalText(line))
	return 0
}

// record writes the verb's ctl.<verb> event and audit line once its action has
// happened.
func (l ctlLifecycle) record(verb string) int {
	if err := l.svc.RecordCtl(context.Background(), l.session.ID, verb, nil); err != nil {
		return ctlFail(l.inv, ctlExitFailure, "%s of session %q happened but its audit record failed: %v", verb, l.session.Name, err)
	}
	return 0
}

// view is the lifecycle document for the session as the store now holds it.
func (l ctlLifecycle) view(action string) ctlLifecycleView {
	row, err := l.db.GetSession(context.Background(), l.session.ID)
	if err != nil {
		row = l.session
	}
	return ctlLifecycleView{Session: row.Name, ID: row.ID, Status: row.Status, Action: action}
}

// runCtlLifecycle is the shared frame of the four verbs: parse, resolve the
// session, open the service, run act.
func runCtlLifecycle(inv ctlInvocation, takesYes bool, wantExtra int, act func(ctlLifecycle) int) int {
	ref, l, ok := parseCtlLifecycleArgs(inv, takesYes, wantExtra)
	if !ok {
		return ctlExitUsage
	}
	l, code := openCtlLifecycle(l, ref)
	if code != 0 {
		return code
	}
	defer func() { _ = l.db.Close() }()
	return act(l)
}

// ctlBlankStartNote is resume's note after --fresh started a blank
// conversation in place of a lost one (R543).
const ctlBlankStartNote = "the agent no longer had the conversation: a blank one was started"

// resume is the service call of `-ctl resume`. A lost conversation is started
// blank only with --fresh, whose yes holds for what the first call checked;
// blank reports that it was.
func (l ctlLifecycle) resume(fresh bool) (row store.Session, outcome service.ResumeOutcome, blank bool, err error) {
	ctx := context.Background()
	row, outcome, err = l.svc.Resume(ctx, l.session.ID)
	var lost *service.ConversationLostError
	if !fresh || !errors.As(err, &lost) {
		return row, outcome, false, err
	}
	consent := &service.BlankConsent{Checked: lost.Decision}
	row, outcome, err = l.svc.Resume(service.WithBlankConsent(ctx, consent), l.session.ID)
	return row, outcome, consent.Started, err
}

// resumedView prints a successful resume; a blank start says so in the note
// (on stderr when the output is not JSON, so stdout holds the one line only).
func (l ctlLifecycle) resumedView(blank bool) int {
	view := l.view("resumed")
	switch {
	case blank && l.asJSON:
		view.Note = ctlBlankStartNote
	case blank:
		sayf(l.inv.stderr, "deck -ctl resume: %s\n", ctlBlankStartNote)
	}
	return l.finish(view, l.session.Name+": resumed")
}

func runCtlResume(inv ctlInvocation) int {
	return runCtlLifecycle(inv, false, 0, func(l ctlLifecycle) int {
		// The rows the TUI's r key acts on; the service would adopt a live pane.
		adapter, ok := newAgentRegistry().Lookup(l.session.Agent)
		if !ok {
			return ctlFail(l.inv, ctlExitFailure, "no adapter for agent kind %q", l.session.Agent)
		}
		if !service.CanResume(l.session, adapter.Capabilities()) {
			return ctlFail(l.inv, ctlExitRefused, "session %q cannot be resumed: it is %s", l.session.Name, l.session.Status)
		}
		row, outcome, blank, err := l.resume(l.fresh)
		if code, cause := ctlResumeFailure(outcome, err, row); code != 0 {
			if errors.Is(err, service.ErrConversationLost) {
				cause += " (--fresh starts the blank one)"
			}
			return ctlFail(l.inv, code, "session %q %s", l.session.Name, cause)
		}
		if code := l.record("resume"); code != 0 {
			return code
		}
		return l.resumedView(blank)
	})
}

// ctlResumeFailure turns the service's resume outcome into the exit code and
// cause of a refused or failed resume; code 0 means the pane is up.
func ctlResumeFailure(outcome service.ResumeOutcome, err error, row store.Session) (int, string) {
	switch {
	case outcome == service.ResumeNotLeasable && err != nil:
		return ctlExitRefused, "cannot be resumed: " + err.Error()
	case outcome == service.ResumeNotLeasable:
		return ctlExitRefused, "cannot be resumed: it is " + row.Status
	case outcome == service.ResumeStartingElsewhere && err == nil:
		return ctlExitRefused, "is already being started by another client"
	case err != nil:
		return ctlExitFailure, "could not be resumed: " + err.Error()
	}
	return 0, ""
}

func runCtlStop(inv ctlInvocation) int {
	return runCtlLifecycle(inv, false, 0, func(l ctlLifecycle) int {
		// The TUI's x key refuses an already-stopped row before the service is asked.
		if l.session.Status == "stopped" {
			return ctlFail(l.inv, ctlExitRefused, "session %q is already stopped", l.session.Name)
		}
		if err := l.svc.Kill(context.Background(), l.session); err != nil {
			return ctlFail(l.inv, ctlExitFailure, "stop session %q: %v", l.session.Name, err)
		}
		if code := l.record("stop"); code != 0 {
			return code
		}
		return l.finish(l.view("stopped"), l.session.Name+": stopped")
	})
}

func runCtlRename(inv ctlInvocation) int {
	return runCtlLifecycle(inv, false, 1, func(l ctlLifecycle) int {
		if strings.TrimSpace(agent.CleanName(l.extra[0])) == "" {
			return ctlFail(l.inv, ctlExitUsage, "the new name is blank")
		}
		if strings.HasPrefix(strings.TrimSpace(agent.CleanName(l.extra[0])), "#") {
			return ctlFail(l.inv, ctlExitUsage, "%v", errNameStartsWithHash)
		}
		row, push, err := l.svc.RenameAndPush(context.Background(), l.session.ID, l.extra[0])
		if err != nil {
			return ctlFail(l.inv, ctlExitFailure, "rename session %q: %v", l.session.Name, err)
		}
		if code := l.record("rename"); code != 0 {
			return code
		}
		view := ctlLifecycleView{Session: row.Name, ID: row.ID, Status: row.Status, Action: "renamed", Previous: l.session.Name, Pushed: &push.Sent}
		if !push.Sent {
			view.Note = push.Note
		}
		return l.finish(view, fmt.Sprintf("%s: renamed to %s", l.session.Name, row.Name))
	})
}

func runCtlDelete(inv ctlInvocation) int {
	return runCtlLifecycle(inv, true, 0, func(l ctlLifecycle) int {
		if code := l.confirmDelete(); code != 0 {
			return code
		}
		note, code := l.destroy()
		if code != 0 {
			return code
		}
		return l.finish(l.deleteView(note), l.session.Name+": deleted")
	})
}

// destroy is delete's own path, shared with `group delete --delete-sessions`:
// the service's Delete (pane killed, row tombstoned, post_destroy hook run),
// then the ctl.delete event and audit line. note is the hook's failure message.
func (l ctlLifecycle) destroy() (note string, code int) {
	note, err := l.svc.Delete(context.Background(), l.session)
	if err != nil {
		return "", ctlFail(l.inv, ctlExitFailure, "delete session %q: %v", l.session.Name, err)
	}
	return note, l.record("delete")
}

// deleteView is delete's document: the session's name as it was, and the
// post_destroy hook's failure as the note (on stderr instead when the output is
// not JSON, so stdout holds the one line only).
func (l ctlLifecycle) deleteView(note string) ctlLifecycleView {
	view := l.view("deleted")
	view.Session = l.session.Name
	if l.asJSON {
		view.Note = note
	} else if note != "" {
		sayf(l.inv.stderr, "deck -ctl delete: %s\n", note)
	}
	return view
}

// confirmDelete settles whether the delete may go ahead: --yes says so; else a
// terminal on stdin is asked, and only a line of exactly "y" agrees; a stdin
// that is not a terminal cannot answer, so nothing is deleted (exit 2).
func (l ctlLifecycle) confirmDelete() int {
	if l.yes {
		return 0
	}
	if !ctlIsTerminal(l.inv.stdin) {
		return ctlFail(l.inv, ctlExitUsage, "delete %q needs --yes when stdin is not a terminal: nothing was deleted", l.session.Name)
	}
	sayf(l.inv.stderr, "delete %q? [y/N] ", l.session.Name)
	answer, _ := bufio.NewReader(l.inv.stdin).ReadString('\n')
	if strings.TrimRight(answer, "\r\n") != "y" {
		sayln(l.inv.stderr, "")
		return ctlFail(l.inv, ctlExitFailure, "not confirmed: nothing was deleted")
	}
	return 0
}
