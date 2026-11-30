package main

import (
	"context"
	"encoding/json"
	"os"

	"github.com/n-orlov/deck/internal/audit"
	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/service"
	"github.com/n-orlov/deck/internal/store"
)

// ctlGroupEvent is one events row of a changing `group` subcommand: sessionID
// is "" for a change to a group row alone (new, rename, delete), which is an
// event of no session; payload is its bounded JSON (group names only).
type ctlGroupEvent struct {
	sessionID string
	payload   map[string]string
}

// recordCtlGroup writes the record of one changing `group` subcommand, once the
// change has happened: one ctl.group.<sub> events row per element of events,
// then one audit line naming group (sessions is the count of sessions a move
// changed). It writes nothing for no events. A record that cannot be written is
// exit 1 and says the change itself was made.
func recordCtlGroup(inv ctlInvocation, db *store.Store, sub, group string, events []ctlGroupEvent) int {
	if len(events) == 0 {
		return 0
	}
	if err := writeCtlGroupRecord(inv, db, sub, group, events); err != nil {
		return ctlFail(inv, ctlExitFailure, "group %s was done but its audit record failed: %v", sub, err)
	}
	return 0
}

func writeCtlGroupRecord(inv ctlInvocation, db *store.Store, sub, group string, events []ctlGroupEvent) error {
	settings, err := config.LoadFromProfile(os.Getenv, os.UserHomeDir, inv.profile)
	if err != nil {
		return err
	}
	logger, err := audit.New(settings.Paths, settings.Clock)
	if err != nil {
		return err
	}
	ctx := context.Background()
	at := settings.Clock.Now().UnixMilli()
	kind := service.CtlVerbEventPrefix + "group." + sub
	for _, e := range events {
		if err := recordCtlGroupEvent(ctx, db, kind, at, e); err != nil {
			return err
		}
	}
	return logger.CtlGroup(sub, group, sessionEvents(events))
}

// recordCtlGroupEvent appends one event row, to the session's history or, with
// no session, as an event of none (a NULL session id, like a hook's orphan).
func recordCtlGroupEvent(ctx context.Context, db *store.Store, kind string, at int64, e ctlGroupEvent) error {
	payload, err := json.Marshal(e.payload)
	if err != nil {
		return err
	}
	if e.sessionID == "" {
		return db.RecordOrphanEvent(ctx, store.EventInput{At: at, Kind: kind, Payload: string(payload)})
	}
	return db.RecordSessionEventPayload(ctx, e.sessionID, kind, "", string(payload), at)
}

// sessionEvents is how many of events are a session's.
func sessionEvents(events []ctlGroupEvent) int {
	n := 0
	for _, e := range events {
		if e.sessionID != "" {
			n++
		}
	}
	return n
}

// recordCtlGroupNew records `group new`; a group that already existed was not
// changed, so it writes nothing.
func recordCtlGroupNew(inv ctlInvocation, db *store.Store, group store.Group, created bool) int {
	var events []ctlGroupEvent
	if created {
		events = []ctlGroupEvent{{payload: map[string]string{"group": group.Name}}}
	}
	return recordCtlGroup(inv, db, "new", group.Name, events)
}

// recordCtlGroupRename records `group rename`; the event carries both names. A
// rename to the very same spelling changed nothing and writes nothing.
func recordCtlGroupRename(inv ctlInvocation, db *store.Store, previous, name string) int {
	var events []ctlGroupEvent
	if previous != name {
		events = []ctlGroupEvent{{payload: map[string]string{"group": name, "previous": previous}}}
	}
	return recordCtlGroup(inv, db, "rename", name, events)
}

// recordCtlGroupDelete records `group delete`: one event naming the group and
// what became of its members. Members deleted with it have their own
// ctl.delete record.
func recordCtlGroupDelete(inv ctlInvocation, db *store.Store, view ctlGroupDeleteView) int {
	events := []ctlGroupEvent{{payload: map[string]string{"group": view.Name, "sessions": view.Sessions}}}
	return recordCtlGroup(inv, db, "delete", view.Name, events)
}

// recordCtlGroupMove records `group move`: one event on each session whose group
// changed, and one audit line for the call; a call that changed no session
// writes nothing.
func recordCtlGroupMove(inv ctlInvocation, db *store.Store, target string, entries []ctlGroupMoveEntry) int {
	var events []ctlGroupEvent
	for _, e := range entries {
		if e.From != e.To {
			events = append(events, ctlGroupEvent{sessionID: e.ID, payload: map[string]string{"from": e.From, "to": e.To}})
		}
	}
	return recordCtlGroup(inv, db, "move", target, events)
}
