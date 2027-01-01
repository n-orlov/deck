package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/audit"
	"github.com/n-orlov/deck/internal/service"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/tmux"
)

// Exit codes every ctl verb shares (SPEC §3.4).
const (
	ctlExitFailure  = 1
	ctlExitUsage    = 2
	ctlExitNotFound = 3
)

func init() {
	registerCtlVerb(ctlVerb{
		name:    "list",
		summary: "list the profile's sessions (--json for one JSON array)",
		usage: `usage: deck [<profile>] -ctl list [--json]
Prints one line per session that is not deleted: name, agent, status, status
source (live or sampled), cwd and group (the manual group's name; nothing for
the default group). --json prints one JSON array of objects with the keys id,
name, name_source, agent, status, status_source, cwd, permission, group ("" for
the default group), conversation_id (null when the row has none) and created_at.`,
		run: runCtlList,
	})
	registerCtlVerb(ctlVerb{
		name:    "show",
		summary: "show one session by name or #<id> (--json for one JSON object)",
		usage: `usage: deck [<profile>] -ctl show <session> [--json]
<session> is the session's exact name, or #<id> with the id exactly as
"list --json" reports it. Prints the same fields as list, group included (an
empty value for the default group), and then input: what the agent's input line
holds, read once from the live pane without changing anything. It is "typed"
(text a person or a script typed, or shell mode), "empty" (nothing, or only a
placeholder or suggestion the agent drew) or "unknown" (no live pane, a dialog,
no composer on the screen, or an agent whose composer deck cannot read: Pi, Qwen,
Antigravity, shell). --json prints one JSON object with the same keys. A session
that matches nothing is exit 3.`,
		run: runCtlShow,
	})
}

// ctlSessionView is the one shape `list` and `show` print for a session. Its
// JSON keys are the documented contract; conversation_id is null, never an
// empty string, when the row has none.
type ctlSessionView struct {
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	NameSource     string  `json:"name_source"`
	Agent          string  `json:"agent"`
	Status         string  `json:"status"`
	StatusSource   string  `json:"status_source"`
	CWD            string  `json:"cwd"`
	Permission     string  `json:"permission"`
	Group          string  `json:"group"`
	ConversationID *string `json:"conversation_id"`
	CreatedAt      string  `json:"created_at"`
}

// ctlShowView is what `show` prints: the fields of ctlSessionView and what the
// input line of the session's pane holds, which `list` does not read.
type ctlShowView struct {
	ctlSessionView
	Input agent.InputState `json:"input"`
}

// ctlStatusSource names where a status verdict came from in the two terms a
// script cares about: `live` is a verdict the agent's own hook reported, and
// `sampled` is every other one (a pane probe, a movement sample or the tmux and
// launch bookkeeping), which deck observed rather than was told.
func ctlStatusSource(source string) string {
	if source == "hook" {
		return "live"
	}
	return "sampled"
}

// ctlTime renders a stored millisecond timestamp as UTC RFC 3339 with
// millisecond precision.
func ctlTime(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z07:00")
}

func newCtlSessionView(s store.Session) ctlSessionView {
	view := ctlSessionView{
		ID: s.ID, Name: s.Name, NameSource: s.NameSource, Agent: s.Agent,
		Status: s.Status, StatusSource: ctlStatusSource(s.StatusSource), CWD: s.CWD,
		Permission: s.PermissionProfile, Group: s.GroupName, CreatedAt: ctlTime(s.CreatedAt),
	}
	if s.ConversationID != "" {
		id := s.ConversationID
		view.ConversationID = &id
	}
	return view
}

// ctlFail prints `deck -ctl <verb>: <cause>` on stderr and returns code.
func ctlFail(inv ctlInvocation, code int, format string, args ...any) int {
	msg := fmt.Sprintf(format, args...)
	switch {
	case inv.alias == "":
		sayf(inv.stderr, "deck -ctl %s: %s\n", inv.verb, msg)
	case code == ctlExitUsage:
		sayf(inv.stderr, "error: %s\n", msg)
	default:
		sayf(inv.stderr, "%s: %s\n", inv.alias, msg)
	}
	return code
}

// ctlParseArgs splits a verb's arguments into the --json switch and its
// positional arguments. An unknown option is a usage error.
func ctlParseArgs(inv ctlInvocation) (asJSON bool, positional []string, ok bool) {
	for _, arg := range inv.args {
		switch {
		case arg == "--json":
			asJSON = true
		case strings.HasPrefix(arg, "-") && arg != "-":
			ctlFail(inv, ctlExitUsage, "unknown option %s", arg)
			return false, nil, false
		default:
			positional = append(positional, arg)
		}
	}
	return asJSON, positional, true
}

// openCtlStore opens the profile's state database for a ctl verb.
func openCtlStore(inv ctlInvocation) (*store.Store, int) {
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, inv.profile)
	if err != nil {
		return nil, ctlFail(inv, ctlExitFailure, "configuration: %v", err)
	}
	db, err := store.Open(settings.Paths)
	if err != nil {
		return nil, ctlFail(inv, ctlExitFailure, "open state database: %v", err)
	}
	followRowChanges(db, settings)
	return db, 0
}

// followRowChanges makes a ctl verb that writes through db alone keep the
// DECK_SESSION_* variables of live sessions current (SPEC §6.1). The audit log
// is created only by a failure to record: most verbs have none, and creating it
// here would do so for a verb that only reads. A log that cannot be written only
// leaves the failure unrecorded.
func followRowChanges(db *store.Store, settings config.Settings) {
	logger := audit.NewDeferred(settings.Paths, settings.Clock)
	service.Service{Store: db, TMux: tmux.ClientFor(settings.Socket, settings.TmuxMouse), Audit: logger}.FollowRowChanges()
}

// findCtlSession resolves <session> -- an exact name, or #<id> -- among the
// sessions deck still shows or keeps (a deleted, tombstoned row is not one).
func findCtlSession(ctx context.Context, db *store.Store, ref string) (store.Session, bool, error) {
	sessions, err := db.ListSessionsIncludingArchived(ctx)
	if err != nil {
		return store.Session{}, false, err
	}
	byID := strings.HasPrefix(ref, "#")
	for _, s := range sessions {
		if (byID && s.ID == ref[1:]) || (!byID && s.Name == ref) {
			return s, true, nil
		}
	}
	return store.Session{}, false, nil
}

func writeCtlJSON(w io.Writer, v any) error {
	out, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "%s\n", out)
	return err
}

func runCtlList(inv ctlInvocation) int {
	asJSON, positional, ok := ctlParseArgs(inv)
	if !ok {
		return ctlExitUsage
	}
	if len(positional) > 0 {
		return ctlFail(inv, ctlExitUsage, "list takes no argument, got %q", positional[0])
	}
	db, code := openCtlStore(inv)
	if db == nil {
		return code
	}
	defer func() { _ = db.Close() }()
	sessions, err := db.ListSessionsIncludingArchived(context.Background())
	if err != nil {
		return ctlFail(inv, ctlExitFailure, "%v", err)
	}
	views := make([]ctlSessionView, 0, len(sessions))
	for _, s := range sessions {
		views = append(views, newCtlSessionView(s))
	}
	return printCtlList(inv, views, asJSON)
}

// printCtlList writes list's output: one JSON array, or a table of name,
// agent, status, status source and cwd.
func printCtlList(inv ctlInvocation, views []ctlSessionView, asJSON bool) int {
	if asJSON {
		if err := writeCtlJSON(inv.stdout, views); err != nil {
			return ctlFail(inv, ctlExitFailure, "%v", err)
		}
		return 0
	}
	table := tabwriter.NewWriter(inv.stdout, 0, 4, 2, ' ', 0)
	for _, v := range views {
		sayf(table, "%s\t%s\t%s\t%s\t%s\t%s\n", agent.CleanName(v.Name), agent.CleanName(v.Agent), v.Status, v.StatusSource, agent.CleanName(v.CWD), agent.CleanName(v.Group))
	}
	if err := table.Flush(); err != nil {
		return ctlFail(inv, ctlExitFailure, "%v", err)
	}
	return 0
}

func runCtlShow(inv ctlInvocation) int {
	asJSON, positional, ok := ctlParseArgs(inv)
	if !ok {
		return ctlExitUsage
	}
	if len(positional) != 1 {
		return ctlFail(inv, ctlExitUsage, "show takes exactly one session (a name or #<id>), got %d arguments", len(positional))
	}
	db, code := openCtlStore(inv)
	if db == nil {
		return code
	}
	defer func() { _ = db.Close() }()
	session, found, err := findCtlSession(context.Background(), db, positional[0])
	if err != nil {
		return ctlFail(inv, ctlExitFailure, "%v", err)
	}
	if !found {
		return ctlFail(inv, ctlExitNotFound, "no session %q", positional[0])
	}
	input, code := readCtlInput(inv, session)
	if code != 0 {
		return code
	}
	return printCtlShow(inv, ctlShowView{ctlSessionView: newCtlSessionView(session), Input: input}, asJSON)
}

// readCtlInput reads the input line of the session's pane through the service.
func readCtlInput(inv ctlInvocation, session store.Session) (agent.InputState, int) {
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, inv.profile)
	if err != nil {
		return "", ctlFail(inv, ctlExitFailure, "configuration: %v", err)
	}
	reads := service.Service{TMux: tmux.ClientFor(settings.Socket, settings.TmuxMouse), Agents: newAgentRegistry()}
	return reads.ReadInput(context.Background(), session), 0
}

// printCtlShow writes show's output: one JSON object, or one `key: value`
// line per field.
func printCtlShow(inv ctlInvocation, v ctlShowView, asJSON bool) int {
	if asJSON {
		if err := writeCtlJSON(inv.stdout, v); err != nil {
			return ctlFail(inv, ctlExitFailure, "%v", err)
		}
		return 0
	}
	conversation := "-"
	if v.ConversationID != nil {
		conversation = *v.ConversationID
	}
	for _, f := range [][2]string{
		{"id", v.ID}, {"name", v.Name}, {"name_source", v.NameSource}, {"agent", v.Agent},
		{"status", v.Status}, {"status_source", v.StatusSource}, {"cwd", v.CWD},
		{"permission", v.Permission}, {"group", v.Group}, {"conversation_id", conversation}, {"created_at", v.CreatedAt},
		{"input", string(v.Input)},
	} {
		sayf(inv.stdout, "%-16s %s\n", f[0]+":", agent.CleanName(f[1]))
	}
	return 0
}
