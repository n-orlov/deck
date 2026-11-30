package main

import (
	"context"
	"github.com/n-orlov/deck/internal/agent"
	"strings"
	"time"

	"github.com/n-orlov/deck/internal/store"
)

const ctlGroupMoveUsage = `usage: deck [<profile>] -ctl group move [--strict] [--json] [--] <session|#id>... <name>
Moves each named session into the group <name> (matched without regard to ASCII
case), whatever its status: the pane and process of a running session are never
touched. A <name> of default, in any case, or an empty one ungroups the sessions.
A group that does not exist yet is created (stderr says created group "<name>"),
unless --strict, which is exit 2 with nothing created. Moving a session into the
group it is already in succeeds and changes nothing. Stdout holds one line per
session: <session>: moved from "<from>" to "<to>", or <session>: already in "<to>".
--json prints one array of {"id","name","from","to","group_created"}, from and to
being group names ("default" for none) and group_created true when this call
created the group. An invalid <name> (§11: over-long, a control character, or
starting with - or #), fewer than two arguments or an unknown option is exit 2.
  exit 3  a named session does not exist: nothing moved, no group created`

// ctlGroupMoveEntry is one element of `group move --json`.
type ctlGroupMoveEntry struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	From         string `json:"from"`
	To           string `json:"to"`
	GroupCreated bool   `json:"group_created"`
}

// ctlGroupMoveTarget is where a move goes: Group is nil for default.
type ctlGroupMoveTarget struct {
	group   *store.Group
	name    string
	created bool
}

func runCtlGroupMove(inv ctlInvocation) int {
	asJSON, strict, operands, ok := parseCtlGroupArgs(inv, true)
	if !ok {
		return ctlExitUsage
	}
	if len(operands) < 2 {
		return ctlFail(inv, ctlExitUsage, "group move takes one or more sessions and a group name, got %d arguments", len(operands))
	}
	refs, nameArg := operands[:len(operands)-1], operands[len(operands)-1]
	name, code := ctlGroupMoveName(inv, nameArg)
	if code != 0 {
		return code
	}
	db, code := openCtlStore(inv)
	if code != 0 {
		return code
	}
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	target, groups, code := ctlGroupMoveLookup(ctx, inv, db, name, strict)
	if code != 0 {
		return code
	}
	sessions, code := ctlGroupMoveSessions(ctx, inv, db, refs)
	if code != 0 {
		return code
	}
	if target, code = ctlGroupMoveCreate(ctx, inv, db, target); code != 0 {
		return code
	}
	entries, code := applyCtlGroupMove(ctx, inv, db, sessions, target, groups)
	if code != 0 {
		return code
	}
	return printCtlGroupMove(inv, asJSON, entries)
}

// ctlGroupMoveName is the validated target name: "" for default (or an empty
// name), else what the §11 validator accepts. A refusal is exit 2.
func ctlGroupMoveName(inv ctlInvocation, arg string) (string, int) {
	if err := ctlGroupRawCheck(arg); err != nil {
		return "", ctlFail(inv, ctlExitUsage, "%v", err)
	}
	trimmed := strings.TrimSpace(arg)
	if trimmed == "" || strings.EqualFold(trimmed, ctlDefaultGroup) {
		return "", 0
	}
	name, err := store.ValidateGroupName(arg)
	if err != nil {
		return "", ctlFail(inv, ctlExitUsage, "%v", err)
	}
	return name, 0
}

// ctlGroupMoveLookup finds the target group without creating it; a missing one
// under --strict is exit 2. groups is every group row, for naming sources.
func ctlGroupMoveLookup(ctx context.Context, inv ctlInvocation, db *store.Store, name string, strict bool) (ctlGroupMoveTarget, []store.Group, int) {
	groups, err := db.ListGroups(ctx)
	if err != nil {
		return ctlGroupMoveTarget{}, nil, ctlFail(inv, ctlExitFailure, "%v", err)
	}
	if name == "" {
		return ctlGroupMoveTarget{name: ctlDefaultGroup}, groups, 0
	}
	for i := range groups {
		if asciiFoldEqual(groups[i].Name, name) {
			return ctlGroupMoveTarget{group: &groups[i], name: groups[i].Name}, groups, 0
		}
	}
	if strict {
		return ctlGroupMoveTarget{}, groups, ctlFail(inv, ctlExitUsage, "no group %q (--strict: nothing was created or moved)", name)
	}
	return ctlGroupMoveTarget{name: name}, groups, 0
}

// ctlGroupMoveSessions resolves every ref before anything moves: one that
// matches no session is exit 3. A session named twice is moved once.
func ctlGroupMoveSessions(ctx context.Context, inv ctlInvocation, db *store.Store, refs []string) ([]store.Session, int) {
	var sessions []store.Session
	seen := map[string]bool{}
	for _, ref := range refs {
		session, found, err := findCtlSession(ctx, db, ref)
		if err != nil {
			return nil, ctlFail(inv, ctlExitFailure, "%v", err)
		}
		if !found {
			return nil, ctlFail(inv, ctlExitNotFound, "no session %q (nothing was moved)", ref)
		}
		if !seen[session.ID] {
			seen[session.ID] = true
			sessions = append(sessions, session)
		}
	}
	return sessions, 0
}

// ctlGroupMoveCreate creates a target group that does not exist yet (lazy
// creation), once every session is known to exist.
func ctlGroupMoveCreate(ctx context.Context, inv ctlInvocation, db *store.Store, target ctlGroupMoveTarget) (ctlGroupMoveTarget, int) {
	if target.group != nil || target.name == ctlDefaultGroup {
		return target, 0
	}
	group, created, err := ctlEnsureGroup(ctx, db, target.name)
	if err != nil {
		return target, ctlFail(inv, ctlExitFailure, "%v", err)
	}
	target.group, target.name, target.created = &group, group.Name, created
	if created {
		sayln(inv.stderr, `created group "`+group.Name+`"`)
	}
	return target, 0
}

// ctlSessionGroupName is the name of the group the session shows under: default
// for no group and for a group row that is gone.
func ctlSessionGroupName(s store.Session, groups []store.Group) string {
	if s.GroupID != nil {
		for _, g := range groups {
			if g.ID == *s.GroupID {
				return g.Name
			}
		}
	}
	return ctlDefaultGroup
}

// applyCtlGroupMove sets each session's group through SetSessionGroup, leaving a
// session already in the target alone.
func applyCtlGroupMove(ctx context.Context, inv ctlInvocation, db *store.Store, sessions []store.Session, target ctlGroupMoveTarget, groups []store.Group) ([]ctlGroupMoveEntry, int) {
	entries, code := moveCtlGroupSessions(ctx, inv, db, sessions, target, groups)
	if recorded := recordCtlGroupMove(inv, db, target.name, entries); code == 0 {
		code = recorded
	}
	return entries, code
}

// moveCtlGroupSessions is the moves themselves; on a failure it returns the
// entries of the sessions already moved, which still get their record.
func moveCtlGroupSessions(ctx context.Context, inv ctlInvocation, db *store.Store, sessions []store.Session, target ctlGroupMoveTarget, groups []store.Group) ([]ctlGroupMoveEntry, int) {
	var targetID int64
	if target.group != nil {
		targetID = target.group.ID
	}
	entries := make([]ctlGroupMoveEntry, 0, len(sessions))
	for _, s := range sessions {
		from := ctlSessionGroupName(s, groups)
		if from != target.name {
			if err := db.SetSessionGroup(ctx, s.ID, targetID, "ctl", time.Now().UnixMilli()); err != nil {
				return entries, ctlFail(inv, ctlExitFailure, "move session %q to %s: %v", s.Name, target.name, err)
			}
		}
		entries = append(entries, ctlGroupMoveEntry{ID: s.ID, Name: s.Name, From: from, To: target.name, GroupCreated: target.created})
	}
	return entries, 0
}

func printCtlGroupMove(inv ctlInvocation, asJSON bool, entries []ctlGroupMoveEntry) int {
	if asJSON {
		if err := writeCtlJSON(inv.stdout, entries); err != nil {
			return ctlFail(inv, ctlExitFailure, "%v", err)
		}
		return 0
	}
	for _, e := range entries {
		if e.From == e.To {
			sayf(inv.stdout, "%s: already in %q\n", agent.CleanName(e.Name), e.To)
		} else {
			sayf(inv.stdout, "%s: moved from %q to %q\n", agent.CleanName(e.Name), e.From, e.To)
		}
	}
	return 0
}
