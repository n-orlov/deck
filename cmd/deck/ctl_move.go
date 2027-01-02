package main

import (
	"context"
	"errors"
	"os"
	"strings"

	"github.com/n-orlov/deck/internal/agent"
	"github.com/n-orlov/deck/internal/audit"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/tmux"
)

const ctlMoveUsage = `usage: deck [<profile>] -ctl move <session>... --to-profile <p> [--group NAME] [--json]
       deck [<profile>] -ctl move --from-group NAME --to-profile <p> [--group NAME] [--json]
Moves stopped sessions of this profile to profile <p> (which must exist): the
same session with the same id, conversation, cwd, permission, environment and
launch inputs. Events and bookmarks stay behind. A <session> is an exact name or
#<id> of this profile; one named twice is moved once. The group in <p> is
--group NAME, else the one with the name of the session's present group, created
when it does not exist; --group default, or no group, is the default group.
--from-group NAME moves every session of that group of this profile instead,
archived ones included and deleted ones not; default is the default group. One
that cannot move refuses the whole call. The group itself stays here, and an
empty one is exit 0 with no line ([] with --json).
Here the row is deleted as a deleted one is, a dead pane of it is closed, no
post_destroy and no event_hook runs and the transcript is not touched.
Every session is checked before the first one moves. Stdout holds one line per
session: <session>: moved to profile "<p>", and the group when it is not the
default one. --json prints one array of {"id","name","from_profile",
"to_profile","group","group_created"}. Repeating a call that was cut short
finishes it (stderr says finished the move of "<name>").
  exit 2  no session and no --from-group, or both; no --to-profile, an invalid
          profile or group name, or <p> is this profile
  exit 3  a session, the group of --from-group or the profile <p> does not exist
  exit 4  a session is not stopped, has a live pane or is an unfinished move, or
          a session of <p> holds its name, slug or id
  exit 1  a failure; the sessions printed have moved, the ones after the one
          that stderr names were not tried`

func init() {
	registerCtlVerb(ctlVerb{
		name:         "move",
		summary:      "move stopped sessions to another profile, with their conversation and settings",
		usage:        ctlMoveUsage,
		valueOptions: []string{"--to-profile", "--group", "--from-group"},
		run:          runCtlMove,
	})
}

// ctlMoveCall is a parsed `-ctl move`. group is nil without --group, and ""
// for --group default. fromGroup is nil without --from-group, and else the name
// as given.
type ctlMoveCall struct {
	refs      []string
	fromGroup *string
	to        string
	group     *string
	asJSON    bool
}

// ctlMoveEntry is one element of `move --json`.
type ctlMoveEntry struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	FromProfile  string `json:"from_profile"`
	ToProfile    string `json:"to_profile"`
	Group        string `json:"group"`
	GroupCreated bool   `json:"group_created"`
}

// ctlMoveItem is one session of a call: one still to move, or one whose
// earlier, cut-short move this call has finished.
type ctlMoveItem struct {
	session  store.Session
	finished *ctlMoveEntry
}

// ctlMove is a call with both profiles open. A profile that has no state.db yet
// has no Store: a refused call must not create one.
type ctlMove struct {
	inv     ctlInvocation
	call    ctlMoveCall
	mover   service.ProfileMover
	created map[string]bool // the groups this call created
}

func runCtlMove(inv ctlInvocation) int {
	call, code := parseCtlMove(inv)
	if code != 0 {
		return code
	}
	move := &ctlMove{inv: inv, call: call, created: map[string]bool{}}
	defer move.close()
	if code := move.open(); code != 0 {
		return code
	}
	entries, code := move.run(context.Background())
	return printCtlMove(inv, call.asJSON, entries, code)
}

// parseCtlMove settles the arguments and that <p> is another profile that
// exists, before anything is opened.
func parseCtlMove(inv ctlInvocation) (ctlMoveCall, int) {
	call, to, group, err := splitCtlMoveArgs(inv.args)
	if err != nil {
		return call, ctlFail(inv, ctlExitUsage, "%v", err)
	}
	if err := checkCtlMoveSubject(call, to); err != nil {
		return call, ctlFail(inv, ctlExitUsage, "%v", err)
	}
	if group != nil {
		name, code := ctlGroupMoveName(inv, *group)
		if code != 0 {
			return call, code
		}
		call.group = &name
	}
	call.to = *to
	return call, checkCtlMoveProfile(inv, call.to)
}

// checkCtlMoveSubject checks that a call names what to move, in one of its two
// ways, and where to. A --from-group value with a control character is refused
// before anything trims it (§11).
func checkCtlMoveSubject(call ctlMoveCall, to *string) error {
	switch {
	case call.fromGroup != nil && len(call.refs) > 0:
		return errors.New("move takes sessions or --from-group, not both")
	case (call.fromGroup == nil && len(call.refs) == 0) || to == nil:
		return errors.New("move takes one or more sessions, or --from-group NAME, and --to-profile <p>")
	case call.fromGroup != nil:
		return ctlGroupRawCheck(*call.fromGroup)
	}
	return nil
}

// splitCtlMoveArgs reads the options; to and group are nil when not given.
func splitCtlMoveArgs(args []string) (call ctlMoveCall, to, group *string, err error) {
	values := map[string]**string{"--to-profile": &to, "--group": &group, "--from-group": &call.fromGroup}
	for i := 0; i < len(args) && err == nil; i++ {
		option, _, _ := strings.Cut(args[i], "=")
		switch {
		case args[i] == "--":
			call.refs = append(call.refs, args[i+1:]...)
			return call, to, group, nil
		case args[i] == "--json":
			call.asJSON = true
		case values[option] != nil:
			i, err = ctlOptionValue(args, i, values[option])
		case strings.HasPrefix(args[i], "-") && args[i] != "-":
			err = errors.New("unknown option " + args[i])
		default:
			call.refs = append(call.refs, args[i])
		}
	}
	return call, to, group, err
}

// ctlOptionValue reads the value of the option at args[i], given as
// --option=value or as the next argument, and returns the index of the last
// argument used.
func ctlOptionValue(args []string, i int, into **string) (int, error) {
	if _, value, inline := strings.Cut(args[i], "="); inline {
		*into = &value
		return i, nil
	}
	if i+1 == len(args) {
		return i, errors.New(args[i] + " takes a value")
	}
	*into = &args[i+1]
	return i + 1, nil
}

// checkCtlMoveProfile checks <p>: exit 2 for an invalid name or the call's own
// profile, 3 for one that does not exist.
func checkCtlMoveProfile(inv ctlInvocation, to string) int {
	if err := config.ValidateProfileName(to); err != nil {
		return ctlFail(inv, ctlExitUsage, "%v", err)
	}
	if to == inv.profile {
		return ctlFail(inv, ctlExitUsage, "the sessions are in profile %q already", to)
	}
	exists, err := config.ProfileExists(os.Getenv, os.UserHomeDir, to)
	if err != nil {
		return ctlFail(inv, ctlExitFailure, "%v", err)
	}
	if !exists {
		return ctlFail(inv, ctlExitNotFound, "no profile %q", to)
	}
	return 0
}

// open opens both profiles, creating neither's state.db.
func (m *ctlMove) open() (code int) {
	if m.mover.Source, code = openCtlMoveProfile(m.inv, m.inv.profile); code != 0 {
		return code
	}
	m.mover.Target, code = openCtlMoveProfile(m.inv, m.call.to)
	return code
}

// createTarget creates the state.db of <p> when it has none yet.
func (m *ctlMove) createTarget() (code int) {
	if m.mover.Target.Store == nil {
		inv := m.inv
		inv.profile = m.call.to
		m.mover.Target.Store, code = openCtlStore(inv)
	}
	return code
}

func (m *ctlMove) close() {
	for _, side := range []service.Service{m.mover.Source, m.mover.Target} {
		if side.Store != nil {
			_ = side.Store.Close()
		}
	}
}

// openCtlMoveProfile is one side of a move: profile's store, tmux socket,
// audit log and config environment. Store is nil when profile has no state.db.
func openCtlMoveProfile(inv ctlInvocation, profile string) (service.Service, int) {
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, profile)
	if err != nil {
		return service.Service{}, ctlFail(inv, ctlExitFailure, "configuration: %v", err)
	}
	side := service.Service{
		TMux:  tmux.ClientFor(settings.Socket, settings.TmuxMouse),
		Audit: audit.NewDeferred(settings.Paths, settings.Clock), Clock: settings.Clock,
		Agents: newAgentRegistry(), ConfigEnv: settings.Env, Profile: profile,
	}
	if _, err := os.Stat(settings.Paths.StateDB); errors.Is(err, os.ErrNotExist) {
		return side, 0
	}
	inv.profile = profile
	db, code := openCtlStore(inv)
	side.Store = db
	return side, code
}

// run finishes cut-short moves, resolves and checks every session and only
// then moves them. The entries are of the sessions that have moved.
func (m *ctlMove) run(ctx context.Context) ([]ctlMoveEntry, int) {
	finished, code := m.finish(ctx)
	items, resolved := m.resolve(ctx, finished)
	if code == 0 {
		code = resolved
	}
	if code == 0 {
		code = m.check(ctx, items)
	}
	if code == 0 && len(items) > 0 {
		code = m.createTarget()
	}
	var entries []ctlMoveEntry
	for _, item := range items {
		entry := item.finished
		if entry == nil && code == 0 {
			entry, code = m.move(ctx, item.session)
		}
		if entry != nil {
			entries = append(entries, *entry)
		}
	}
	return entries, code
}

// finish does what is left of the moves to <p> that were cut short.
func (m *ctlMove) finish(ctx context.Context) ([]store.FinishedMove, int) {
	if m.mover.Source.Store == nil || m.mover.Target.Store == nil {
		return nil, 0 // no move between the two was ever begun
	}
	finished, err := m.mover.Finish(ctx)
	for _, move := range finished {
		sayf(m.inv.stderr, "finished the move of \"%s\"\n", agent.CleanName(move.Name))
	}
	if err != nil {
		return finished, ctlFail(m.inv, ctlExitFailure, "%v", err)
	}
	return finished, 0
}

// resolve lists what the call moves: the members of the --from-group group, or
// every <session>, found among this profile's sessions and, for one that is not
// there, among the moves just finished. A session named twice is listed once.
func (m *ctlMove) resolve(ctx context.Context, finished []store.FinishedMove) (items []ctlMoveItem, code int) {
	if m.call.fromGroup != nil {
		return m.members(ctx, strings.TrimSpace(*m.call.fromGroup))
	}
	seen := map[string]bool{}
	for _, ref := range m.call.refs {
		item, err := m.resolveOne(ctx, ref, finished)
		switch {
		case errors.Is(err, store.ErrSessionNotFound):
			code = ctlFail(m.inv, ctlExitNotFound, "no session %q (nothing was moved)", ref)
		case err != nil:
			code = ctlFail(m.inv, ctlExitFailure, "%v", err)
		case !seen[item.session.ID]:
			seen[item.session.ID] = true
			items = append(items, item)
		}
	}
	return items, code
}

func (m *ctlMove) resolveOne(ctx context.Context, ref string, finished []store.FinishedMove) (ctlMoveItem, error) {
	if m.mover.Source.Store == nil {
		return ctlMoveItem{}, store.ErrSessionNotFound
	}
	session, found, err := findCtlSession(ctx, m.mover.Source.Store, ref)
	if err != nil || found {
		return ctlMoveItem{session: session}, err
	}
	for _, move := range finished {
		if ref == move.Name || ref == "#"+move.ID {
			return m.finishedItem(ctx, move)
		}
	}
	return ctlMoveItem{}, store.ErrSessionNotFound
}

// finishedItem is the entry of a move this call finished, with the group the
// session has in <p>.
func (m *ctlMove) finishedItem(ctx context.Context, move store.FinishedMove) (ctlMoveItem, error) {
	group := ctlDefaultGroup
	arrived, err := m.mover.Target.Store.GetSession(ctx, move.ID)
	if err != nil && !errors.Is(err, store.ErrSessionNotFound) {
		return ctlMoveItem{}, err
	}
	if arrived.GroupName != "" {
		group = arrived.GroupName
	}
	entry := m.entry(move.ID, move.Name, group)
	return ctlMoveItem{session: store.Session{ID: move.ID}, finished: &entry}, nil
}

// members lists the sessions the group called name still has.
func (m *ctlMove) members(ctx context.Context, name string) ([]ctlMoveItem, int) {
	sessions, found, err := ctlGroupSessions(ctx, m.mover.Source.Store, name)
	if err != nil {
		return nil, ctlFail(m.inv, ctlExitFailure, "%v", err)
	}
	if !found {
		return nil, ctlFail(m.inv, ctlExitNotFound, "no group %q (nothing was moved)", name)
	}
	items := make([]ctlMoveItem, 0, len(sessions))
	for _, session := range sessions {
		items = append(items, ctlMoveItem{session: session})
	}
	return items, 0
}

// ctlGroupSessions is every session of the group called name that is not
// deleted, archived ones included; "default", in any case, is the sessions in
// no group. found is false for a group that does not exist. A nil db is a
// profile without a state.db: it has the default group, empty, and no other.
func ctlGroupSessions(ctx context.Context, db *store.Store, name string) (members []store.Session, found bool, err error) {
	isDefault := strings.EqualFold(name, ctlDefaultGroup)
	if db == nil {
		return nil, isDefault, nil
	}
	want := "" // the GroupName of a session in no group
	if !isDefault {
		group, exists, err := ctlFindGroup(ctx, db, name)
		if err != nil || !exists {
			return nil, false, err
		}
		want = group.Name
	}
	sessions, err := db.ListSessionsIncludingArchived(ctx)
	if err != nil {
		return nil, false, err
	}
	for _, session := range sessions {
		if session.GroupName == want {
			members = append(members, session)
		}
	}
	return members, true, nil
}

// check makes every check for every session before the first one moves.
func (m *ctlMove) check(ctx context.Context, items []ctlMoveItem) int {
	for _, item := range items {
		if item.finished != nil {
			continue
		}
		if err := m.mover.Check(ctx, item.session); err != nil {
			return ctlFail(m.inv, ctlMoveExit(err), "%v (nothing was moved)", err)
		}
	}
	return 0
}

// move moves one session. The entry is nil when it did not move; the code is 0
// only when nothing at all failed.
func (m *ctlMove) move(ctx context.Context, session store.Session) (*ctlMoveEntry, int) {
	group := ctlDefaultGroup
	result, err := m.mover.Move(ctx, session, m.groupOf(&group))
	if !result.Moved {
		return nil, ctlFail(m.inv, ctlMoveExit(err), "stopped at session %q: %v", session.Name, err)
	}
	if result.ConversationLeft {
		sayf(m.inv.stderr, "note: session \"%s\": profile %q does not find its conversation, which a relaunch there would start without\n",
			agent.CleanName(session.Name), m.call.to)
	}
	entry := m.entry(session.ID, session.Name, group)
	if err != nil {
		return &entry, ctlFail(m.inv, ctlExitFailure, "session %q moved to profile %q, but: %v", session.Name, m.call.to, err)
	}
	return &entry, 0
}

func (m *ctlMove) entry(id, name, group string) ctlMoveEntry {
	return ctlMoveEntry{ID: id, Name: name, FromProfile: m.inv.profile, ToProfile: m.call.to, Group: group, GroupCreated: m.created[group]}
}

// groupOf settles the group a session has in <p>, creating it when needed, and
// leaves its name in used.
func (m *ctlMove) groupOf(used *string) func(context.Context, store.Session) (*int64, error) {
	return func(ctx context.Context, row store.Session) (*int64, error) {
		name := row.GroupName
		if m.call.group != nil {
			name = *m.call.group
		}
		if name == "" || strings.EqualFold(name, ctlDefaultGroup) {
			return nil, nil
		}
		group, created, err := ctlEnsureGroup(ctx, m.mover.Target.Store, name)
		if err != nil {
			return nil, err
		}
		if created {
			m.created[group.Name] = true
			sayln(m.inv.stderr, `created group "`+group.Name+`"`)
		}
		*used = group.Name
		return &group.ID, nil
	}
}

// ctlMoveExit is the exit code of a session that did not move.
func ctlMoveExit(err error) int {
	switch {
	case errors.Is(err, store.ErrMoveRefused):
		return ctlExitRefused
	case errors.Is(err, store.ErrSessionNotFound):
		return ctlExitNotFound
	}
	return ctlExitFailure
}

// printCtlMove prints what moved, also beside a failure, and returns the
// call's exit code.
func printCtlMove(inv ctlInvocation, asJSON bool, entries []ctlMoveEntry, code int) int {
	if asJSON {
		if code != 0 && len(entries) == 0 {
			return code
		}
		if err := writeCtlJSON(inv.stdout, append([]ctlMoveEntry{}, entries...)); err != nil {
			return ctlFail(inv, ctlExitFailure, "%v", err)
		}
		return code
	}
	for _, e := range entries {
		group := ""
		if e.Group != ctlDefaultGroup {
			group = `, group "` + e.Group + `"`
		}
		sayf(inv.stdout, "%s: moved to profile %q%s\n", agent.CleanName(e.Name), e.ToProfile, group)
	}
	return code
}
