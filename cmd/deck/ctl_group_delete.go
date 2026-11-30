package main

import (
	"bufio"
	"context"
	"github.com/n-orlov/deck/internal/agent"
	"os"
	"strconv"
	"strings"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

const ctlGroupDeleteUsage = `usage: deck [<profile>] -ctl group delete [--move-to-default | --delete-sessions] [--yes] [--json] [--] <name>
Deletes the group <name> (matched without regard to ASCII case). A group with no
members needs no flag. A group with members and neither flag is refused: nothing
changes and stderr lists the members (exit 4).
  --move-to-default  sets every member's group to none (they join default) and
                     deletes the group; a running member keeps running, its pane
                     and process untouched
  --delete-sessions  deletes each member as -ctl delete does (pane killed, row
                     tombstoned, the same restore window), then the group. It
                     needs --yes when stdin is not a terminal (exit 2); on a
                     terminal without --yes it lists the members and asks
                     delete group "<name>" and its N sessions? [y/N]
                     and only a line that is exactly y agrees (any other answer
                     is exit 1, nothing deleted); it asks for an empty group
                     too (its 0 sessions)
Giving both flags, default as <name>, or a wrong number of arguments is exit 2.
On success stdout holds deleted group "<name>" and what became of its members;
--json prints {"id","name","members","sessions"}, sessions being "none", "moved"
or "deleted".
  exit 3  no group called <name>
  exit 4  the group has members and neither flag was given`

// ctlGroupDeleteArgs is `group delete`'s parsed command line.
type ctlGroupDeleteArgs struct {
	name                    string
	asJSON, yes, move, drop bool
}

// parseCtlGroupDeleteArgs reads the flags and the one name; everything after
// `+"`--`"+` is an operand. ok is false once the problem has been reported.
func parseCtlGroupDeleteArgs(inv ctlInvocation) (args ctlGroupDeleteArgs, ok bool) {
	flags := map[string]*bool{"--json": &args.asJSON, "--yes": &args.yes, "--move-to-default": &args.move, "--delete-sessions": &args.drop}
	var operands []string
	options := true
	for _, arg := range inv.args {
		flag := flags[arg]
		switch {
		case !options:
			operands = append(operands, arg)
		case arg == "--":
			options = false
		case flag != nil:
			*flag = true
		case strings.HasPrefix(arg, "-") && arg != "-":
			ctlFail(inv, ctlExitUsage, "unknown option %s", arg)
			return args, false
		default:
			operands = append(operands, arg)
		}
	}
	if !checkCtlGroupDeleteArgs(inv, args, operands) {
		return args, false
	}
	args.name = strings.TrimSpace(operands[0])
	return args, true
}

// checkCtlGroupDeleteArgs reports the first usage error in the parsed command
// line (all exit 2) and says whether there was none.
func checkCtlGroupDeleteArgs(inv ctlInvocation, args ctlGroupDeleteArgs, operands []string) bool {
	switch {
	case len(operands) != 1:
		ctlFail(inv, ctlExitUsage, "group delete takes exactly one group name, got %d arguments", len(operands))
	case args.move && args.drop:
		ctlFail(inv, ctlExitUsage, "--move-to-default and --delete-sessions exclude each other")
	case strings.EqualFold(strings.TrimSpace(operands[0]), ctlDefaultGroup):
		ctlFail(inv, ctlExitUsage, `group "default" is not a group row and cannot be deleted`)
	case args.drop && !args.yes && !ctlIsTerminal(inv.stdin):
		ctlFail(inv, ctlExitUsage, "--delete-sessions needs --yes when stdin is not a terminal: nothing was deleted")
	default:
		return true
	}
	return false
}

// ctlGroupDeleteView is the document `group delete --json` prints.
type ctlGroupDeleteView struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Members  int    `json:"members"`
	Sessions string `json:"sessions"`
}

func runCtlGroupDelete(inv ctlInvocation) int {
	args, ok := parseCtlGroupDeleteArgs(inv)
	if !ok {
		return ctlExitUsage
	}
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, inv.profile)
	if err != nil {
		return ctlFail(inv, ctlExitFailure, "configuration: %v", err)
	}
	db, svc, err := openDetachedService(settings, newAgentRegistry())
	if err != nil {
		return ctlFail(inv, ctlExitFailure, "%v", err)
	}
	defer func() { _ = db.Close() }()
	return deleteCtlGroup(ctlLifecycle{inv: inv, db: db, svc: svc, asJSON: args.asJSON}, args)
}

// deleteCtlGroup finds the group and its members, settles what the flags allow,
// disposes of the members and then deletes the group row.
func deleteCtlGroup(l ctlLifecycle, args ctlGroupDeleteArgs) int {
	ctx := context.Background()
	group, found, err := ctlFindGroup(ctx, l.db, args.name)
	if err != nil {
		return ctlFail(l.inv, ctlExitFailure, "%v", err)
	}
	if !found {
		return ctlFail(l.inv, ctlExitNotFound, "no group %q", args.name)
	}
	members, err := ctlGroupMembers(ctx, l.db, group.ID)
	if err != nil {
		return ctlFail(l.inv, ctlExitFailure, "%v", err)
	}
	view := ctlGroupDeleteView{ID: group.ID, Name: group.Name, Members: len(members), Sessions: ctlGroupDeleteMode(args, len(members))}
	if view.Sessions == "" {
		return ctlGroupDeleteRefused(l.inv, group, members)
	}
	if args.drop {
		if code := confirmCtlGroupDelete(l.inv, args, group, members); code != 0 {
			return code
		}
	}
	if code := ctlGroupDisposeMembers(l, args, members); code != 0 {
		return code
	}
	if code := ctlGroupDeleteRow(ctx, l, group.ID, view); code != 0 {
		return code
	}
	return printCtlGroupDeleted(l.inv, args, view)
}

// ctlGroupDeleteRow deletes the group row once its members are settled, then
// records the delete.
func ctlGroupDeleteRow(ctx context.Context, l ctlLifecycle, id int64, view ctlGroupDeleteView) int {
	if err := l.db.DeleteGroup(ctx, id); err != nil {
		return ctlFail(l.inv, ctlExitFailure, "%v", err)
	}
	return recordCtlGroupDelete(l.inv, l.db, view)
}

// ctlGroupDeleteMode is what becomes of the members: "none" for a group without
// any, else what the flag says ("moved", "deleted"); "" when members exist and
// no flag was given, which refuses the delete.
func ctlGroupDeleteMode(args ctlGroupDeleteArgs, members int) string {
	switch {
	case members == 0:
		return "none"
	case args.move:
		return "moved"
	case args.drop:
		return "deleted"
	}
	return ""
}

// ctlGroupMembers is the sessions deck keeps (not tombstoned) that belong to the
// group, in the store's list order.
func ctlGroupMembers(ctx context.Context, db *store.Store, groupID int64) ([]store.Session, error) {
	sessions, err := db.ListSessionsIncludingArchived(ctx)
	if err != nil {
		return nil, err
	}
	var members []store.Session
	for _, s := range sessions {
		if s.GroupID != nil && *s.GroupID == groupID {
			members = append(members, s)
		}
	}
	return members, nil
}

// ctlGroupDeleteRefused reports a group that still has members and was given no
// flag: nothing has changed, the members are named on stderr, exit 4.
func ctlGroupDeleteRefused(inv ctlInvocation, group store.Group, members []store.Session) int {
	code := ctlFail(inv, ctlExitRefused, "group %q has %d sessions; give --move-to-default or --delete-sessions (nothing was changed). Members:", group.Name, len(members))
	for _, m := range members {
		sayf(inv.stderr, "  %s\n", agent.CleanName(m.Name))
	}
	return code
}

// confirmCtlGroupDelete settles whether --delete-sessions may go ahead: --yes
// says so; else the terminal on stdin is shown the members and asked, and only a
// line of exactly "y" agrees (parse already refused a stdin that is no terminal).
// The flag always asks, an empty group too ("its 0 sessions"), as the pipe case
// always needs --yes.
func confirmCtlGroupDelete(inv ctlInvocation, args ctlGroupDeleteArgs, group store.Group, members []store.Session) int {
	if args.yes {
		return 0
	}
	if len(members) > 0 {
		sayf(inv.stderr, "group %q members:\n", group.Name)
	}
	for _, m := range members {
		sayf(inv.stderr, "  %s\n", agent.CleanName(m.Name))
	}
	sayf(inv.stderr, "delete group %q and its %d sessions? [y/N] ", group.Name, len(members))
	answer, _ := bufio.NewReader(inv.stdin).ReadString('\n')
	if strings.TrimRight(answer, "\r\n") != "y" {
		sayln(inv.stderr, "")
		return ctlFail(inv, ctlExitFailure, "not confirmed: nothing was deleted")
	}
	return 0
}

// ctlGroupDisposeMembers does what the flag says to each member before the group
// row goes: ungroup it (the pane and process untouched) or delete it through
// `-ctl delete`'s own path. A failure stops there, the group row kept.
func ctlGroupDisposeMembers(l ctlLifecycle, args ctlGroupDeleteArgs, members []store.Session) int {
	ctx := context.Background()
	for _, m := range members {
		switch {
		case args.move:
			if err := l.db.SetSessionGroup(ctx, m.ID, 0, "ctl", l.svc.Clock.Now().UnixMilli()); err != nil {
				return ctlFail(l.inv, ctlExitFailure, "move session %q to default: %v", m.Name, err)
			}
		case args.drop:
			l.session = m
			note, code := l.destroy()
			if code != 0 {
				return code
			}
			if note != "" {
				sayf(l.inv.stderr, "deck -ctl group: %s: %s\n", agent.CleanName(m.Name), note)
			}
		}
	}
	return 0
}

func printCtlGroupDeleted(inv ctlInvocation, args ctlGroupDeleteArgs, view ctlGroupDeleteView) int {
	if args.asJSON {
		if err := writeCtlJSON(inv.stdout, view); err != nil {
			return ctlFail(inv, ctlExitFailure, "%v", err)
		}
		return 0
	}
	line := `deleted group "` + view.Name + `"`
	switch view.Sessions {
	case "moved":
		line += ", its " + strconv.Itoa(view.Members) + " sessions moved to default"
	case "deleted":
		line += " and its " + strconv.Itoa(view.Members) + " sessions"
	}
	sayln(inv.stdout, line)
	return 0
}
