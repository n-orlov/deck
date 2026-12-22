package main

import (
	"context"
	"errors"
	"github.com/n-orlov/deck/internal/agent"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/n-orlov/deck/internal/store"
)

const ctlGroupUsage = `usage: deck [<profile>] -ctl group <subcommand> [arguments]
Manages the profile's manual groups (SPEC §11). The subcommands:
  list    list every group, empty ones included, then default, with member counts
  new     create a group (an existing name is not an error unless --strict)
  rename  rename a group, keeping its members and its collapsed state
  delete  delete a group, moving its members to default or deleting them
  move    move sessions into a group (or into default), whatever their status
` + "`deck [<profile>] -ctl group <subcommand> --help` prints a subcommand's own usage." + `
"default" is not a group row: it is the sessions that belong to no group, and
it cannot be created, renamed or deleted. A missing or unknown subcommand is exit 2.`

const ctlGroupListUsage = `usage: deck [<profile>] -ctl group list [--json]
Prints one line per group, name then member count, in the sidebar's order (case-
insensitive by name), then default. A group with no members is listed with 0.
Members are the sessions deck still keeps (a deleted, tombstoned session is not
counted); sessions in no group, or in a deleted one, count under default. --json
prints one array of {"id","name","members"}, where default is
{"id":null,"name":"default","members":N}.`

const ctlGroupNewUsage = `usage: deck [<profile>] -ctl group new [--strict] [--json] [--] <name>
Creates the group and prints created group "<name>". A name that already exists,
without regard to ASCII case, is not an error: stdout holds group "<name>" exists
and nothing changes, exit 0 (so a script can say it twice). --strict makes that
exit 4. --json prints {"id","name","created"}, created being false for an
existing group. A name starting with - or #, an over-long one, one holding a control
or format character or invalid UTF-8, an empty one, and default in any case
are exit 2; nothing is created.
  exit 4  --strict and the group exists`

const ctlGroupRenameUsage = `usage: deck [<profile>] -ctl group rename [--json] [--] <old> <new>
Renames the group <old> (matched without regard to ASCII case) to <new>. Members
and the group's collapsed state follow it, as they are kept by id. A change of
case alone (shells to Shells) works. On success stdout holds renamed group "<old>"
to "<new>"; --json prints {"id","name","previous"}. default, as <old> or <new>, an
invalid <new>, or a wrong number of arguments is exit 2.
  exit 3  no group called <old>
  exit 4  another group already holds <new>`

func init() {
	registerCtlVerb(ctlVerb{
		name:     "group",
		summary:  "manage groups: list, new, rename, delete, move",
		usage:    ctlGroupUsage,
		subUsage: ctlGroupSubUsage,
		run:      runCtlGroup,
	})
}

// ctlGroupSubUsage is the usage of the subcommand args name first, if any.
func ctlGroupSubUsage(args []string) (string, bool) {
	if len(args) == 0 {
		return "", false
	}
	usage, ok := map[string]string{"list": ctlGroupListUsage, "new": ctlGroupNewUsage, "rename": ctlGroupRenameUsage, "delete": ctlGroupDeleteUsage, "move": ctlGroupMoveUsage}[args[0]]
	return usage, ok
}

func runCtlGroup(inv ctlInvocation) int {
	if len(inv.args) == 0 {
		sayln(inv.stderr, "deck -ctl group: a subcommand is required (list, new, rename, delete or move)")
		sayln(inv.stderr, ctlGroupUsage)
		return ctlExitUsage
	}
	sub := inv
	sub.args = inv.args[1:]
	switch inv.args[0] {
	case "list":
		return runCtlGroupList(sub)
	case "new":
		return runCtlGroupNew(sub)
	case "rename":
		return runCtlGroupRename(sub)
	case "delete":
		return runCtlGroupDelete(sub)
	case "move":
		return runCtlGroupMove(sub)
	}
	ctlFail(inv, ctlExitUsage, "unknown subcommand %q (list, new, rename, delete or move)", inv.args[0])
	return ctlExitUsage
}

// parseCtlGroupArgs splits a group subcommand's arguments into --json, --strict
// (only when strictOK) and its operands; everything after `--` is an operand.
func parseCtlGroupArgs(inv ctlInvocation, strictOK bool) (asJSON, strict bool, operands []string, ok bool) {
	options := true
	for _, arg := range inv.args {
		switch {
		case !options:
			operands = append(operands, arg)
		case arg == "--":
			options = false
		case arg == "--json":
			asJSON = true
		case arg == "--strict" && strictOK:
			strict = true
		case strings.HasPrefix(arg, "-") && arg != "-":
			ctlFail(inv, ctlExitUsage, "unknown option %s", arg)
			return false, false, nil, false
		default:
			operands = append(operands, arg)
		}
	}
	return asJSON, strict, operands, true
}

// ctlGroupListEntry is one element of `group list --json`; ID is null for default.
type ctlGroupListEntry struct {
	ID      *int64 `json:"id"`
	Name    string `json:"name"`
	Members int    `json:"members"`
}

func runCtlGroupList(inv ctlInvocation) int {
	asJSON, _, operands, ok := parseCtlGroupArgs(inv, false)
	if !ok {
		return ctlExitUsage
	}
	if len(operands) != 0 {
		return ctlFail(inv, ctlExitUsage, "group list takes no arguments, got %d", len(operands))
	}
	db, code := openCtlStore(inv)
	if code != 0 {
		return code
	}
	defer func() { _ = db.Close() }()
	entries, err := ctlGroupEntries(context.Background(), db)
	if err != nil {
		return ctlFail(inv, ctlExitFailure, "%v", err)
	}
	if asJSON {
		if err := writeCtlJSON(inv.stdout, entries); err != nil {
			return ctlFail(inv, ctlExitFailure, "%v", err)
		}
		return 0
	}
	tw := tabwriter.NewWriter(inv.stdout, 0, 4, 2, ' ', 0)
	for _, e := range entries {
		sayf(tw, "%s\t%d\n", agent.CleanName(e.Name), e.Members)
	}
	if err := tw.Flush(); err != nil {
		return ctlFail(inv, ctlExitFailure, "%v", err)
	}
	return 0
}

// ctlGroupEntries is every group row in the sidebar's order, then default, each
// with the count of the non-tombstoned sessions that belong to it. A session
// whose group row is gone counts under default, as the sidebar shows it.
func ctlGroupEntries(ctx context.Context, db *store.Store) ([]ctlGroupListEntry, error) {
	groups, err := db.ListGroups(ctx)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(groups, func(i, j int) bool { return store.GroupNameLess(groups[i].Name, groups[j].Name) })
	sessions, err := db.ListSessionsIncludingArchived(ctx)
	if err != nil {
		return nil, err
	}
	counts := map[int64]int{}
	for _, s := range sessions {
		if s.GroupID != nil {
			counts[*s.GroupID]++
		}
	}
	entries := make([]ctlGroupListEntry, 0, len(groups)+1)
	grouped := 0
	for _, g := range groups {
		id := g.ID
		entries = append(entries, ctlGroupListEntry{ID: &id, Name: g.Name, Members: counts[g.ID]})
		grouped += counts[g.ID]
	}
	return append(entries, ctlGroupListEntry{Name: ctlDefaultGroup, Members: len(sessions) - grouped}), nil
}

// ctlGroupNewView is the document `group new --json` prints.
type ctlGroupNewView struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Created bool   `json:"created"`
}

func runCtlGroupNew(inv ctlInvocation) int {
	asJSON, strict, operands, ok := parseCtlGroupArgs(inv, true)
	if !ok {
		return ctlExitUsage
	}
	if len(operands) != 1 {
		return ctlFail(inv, ctlExitUsage, "group new takes exactly one name, got %d arguments", len(operands))
	}
	name, err := store.ValidateGroupName(operands[0])
	if err != nil {
		return ctlFail(inv, ctlExitUsage, "%v", err)
	}
	db, code := openCtlStore(inv)
	if code != 0 {
		return code
	}
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	group, created, err := ctlEnsureGroup(ctx, db, name)
	if err != nil {
		return ctlFail(inv, ctlExitFailure, "%v", err)
	}
	if !created && strict {
		return ctlFail(inv, ctlExitRefused, "group %q exists", name)
	}
	if code := recordCtlGroupNew(inv, db, group, created); code != 0 {
		return code
	}
	return printCtlGroupNew(inv, asJSON, ctlGroupNewView{ID: group.ID, Name: group.Name, Created: created}, name)
}

// printCtlGroupNew prints `group new`'s result: the --json document or one line.
func printCtlGroupNew(inv ctlInvocation, asJSON bool, view ctlGroupNewView, name string) int {
	if asJSON {
		if err := writeCtlJSON(inv.stdout, view); err != nil {
			return ctlFail(inv, ctlExitFailure, "%v", err)
		}
		return 0
	}
	if view.Created {
		sayln(inv.stdout, `created group "`+name+`"`)
	} else {
		sayln(inv.stdout, `group "`+name+`" exists`)
	}
	return 0
}

// ctlGroupAfterLookup is a test seam: when set, ctlEnsureGroup calls it between
// finding no group of that name and inserting one, which is the window another
// creator can win the UNIQUE name in. It is nil outside tests.
var ctlGroupAfterLookup func(name string)

// ctlEnsureGroup is the group called name (a name ValidateGroupName accepted),
// created when no group holds it. A creator that loses a race on the UNIQUE
// name finds the winner's row and reports created false.
func ctlEnsureGroup(ctx context.Context, db *store.Store, name string) (group store.Group, created bool, err error) {
	if group, found, err := ctlFindGroup(ctx, db, name); err != nil || found {
		return group, false, err
	}
	if ctlGroupAfterLookup != nil {
		ctlGroupAfterLookup(name)
	}
	group, err = db.CreateGroup(ctx, name)
	if err == nil {
		return group, true, nil
	}
	group, err = ctlGroupAfterLostInsert(ctx, db, name, err)
	return group, false, err
}

// ctlGroupAfterLostInsert is the outcome of a CreateGroup that failed with
// insertErr: when another creator won the UNIQUE name, the winner's row; any
// other failure, or a winner's row that cannot be found, is insertErr itself.
func ctlGroupAfterLostInsert(ctx context.Context, db *store.Store, name string, insertErr error) (store.Group, error) {
	if !errors.Is(insertErr, store.ErrGroupNameExists) {
		return store.Group{}, insertErr
	}
	group, found, err := ctlFindGroup(ctx, db, name)
	if err != nil || !found {
		return store.Group{}, insertErr
	}
	return group, nil
}

// ctlFindGroup is the group called name, matched as the groups table matches.
func ctlFindGroup(ctx context.Context, db *store.Store, name string) (store.Group, bool, error) {
	groups, err := db.ListGroups(ctx)
	if err != nil {
		return store.Group{}, false, err
	}
	for _, g := range groups {
		if asciiFoldEqual(g.Name, name) {
			return g, true, nil
		}
	}
	return store.Group{}, false, nil
}

// ctlGroupRenameView is the document `group rename --json` prints.
type ctlGroupRenameView struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Previous string `json:"previous"`
}

func runCtlGroupRename(inv ctlInvocation) int {
	asJSON, _, operands, ok := parseCtlGroupArgs(inv, false)
	if !ok {
		return ctlExitUsage
	}
	oldName, newName, code := ctlRenameOperands(inv, operands)
	if code != 0 {
		return code
	}
	db, code := openCtlStore(inv)
	if code != 0 {
		return code
	}
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	group, code := ctlRenameTarget(ctx, inv, db, oldName, newName)
	if code != 0 {
		return code
	}
	if code := ctlRenameApply(ctx, inv, db, group.ID, newName); code != 0 {
		return code
	}
	if code := recordCtlGroupRename(inv, db, group.Name, newName); code != 0 {
		return code
	}
	return printCtlGroupRename(inv, asJSON, group, newName)
}

// ctlRenameApply renames group id to newName; a name another group holds is
// refused (ctlExitRefused), any other failure exit 1.
func ctlRenameApply(ctx context.Context, inv ctlInvocation, db *store.Store, id int64, newName string) int {
	err := db.RenameGroup(ctx, id, newName)
	switch {
	case err == nil:
		return 0
	case errors.Is(err, store.ErrGroupNameExists):
		return ctlFail(inv, ctlExitRefused, "group name %q is held by another group", newName)
	default:
		return ctlFail(inv, ctlExitFailure, "%v", err)
	}
}

// printCtlGroupRename reports a done rename: the JSON document, or one line.
func printCtlGroupRename(inv ctlInvocation, asJSON bool, group store.Group, newName string) int {
	if asJSON {
		if err := writeCtlJSON(inv.stdout, ctlGroupRenameView{ID: group.ID, Name: newName, Previous: group.Name}); err != nil {
			return ctlFail(inv, ctlExitFailure, "%v", err)
		}
		return 0
	}
	sayf(inv.stdout, "renamed group %q to %q\n", group.Name, newName)
	return 0
}

// ctlRenameOperands is rename's old and (validated) new name; a code other than
// 0 says the usage error was already reported.
func ctlRenameOperands(inv ctlInvocation, operands []string) (oldName, newName string, code int) {
	if len(operands) != 2 {
		return "", "", ctlFail(inv, ctlExitUsage, "group rename takes the old and the new name, got %d arguments", len(operands))
	}
	oldName = strings.TrimSpace(operands[0])
	if strings.EqualFold(oldName, ctlDefaultGroup) {
		return "", "", ctlFail(inv, ctlExitUsage, `group "default" is not a group row and cannot be renamed`)
	}
	newName, err := store.ValidateGroupName(operands[1])
	if err != nil {
		return "", "", ctlFail(inv, ctlExitUsage, "%v", err)
	}
	return oldName, newName, 0
}

// ctlRenameTarget is the group called oldName, once nobody else holds newName
// (exit 3 for a missing group, 4 for a held name).
func ctlRenameTarget(ctx context.Context, inv ctlInvocation, db *store.Store, oldName, newName string) (store.Group, int) {
	group, found, err := ctlFindGroup(ctx, db, oldName)
	if err != nil {
		return group, ctlFail(inv, ctlExitFailure, "%v", err)
	}
	if !found {
		return group, ctlFail(inv, ctlExitNotFound, "no group %q", oldName)
	}
	holder, held, err := ctlFindGroup(ctx, db, newName)
	if err != nil {
		return group, ctlFail(inv, ctlExitFailure, "%v", err)
	}
	if held && holder.ID != group.ID {
		return group, ctlFail(inv, ctlExitRefused, "group name %q is held by another group", newName)
	}
	return group, 0
}
