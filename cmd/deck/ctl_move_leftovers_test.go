package main

import (
	"context"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/store"
)

// bookmarked gives the seeded session name in default a slot and an event.
func (e moveEnv) bookmarked(slot int, name string) {
	e.t.Helper()
	e.do("default", func(db *store.Store) error {
		ctx := context.Background()
		if err := db.AssignBookmark(ctx, slot, "id-"+name); err != nil {
			return err
		}
		return db.RecordSessionEvent(ctx, "id-"+name, "marker", "", time.Now().UnixMilli())
	})
}

// leftBehind asserts the slot and event bookmarked wrote are in default alone.
func (e moveEnv) leftBehind(slot int, name string) {
	e.t.Helper()
	for profile, want := range map[string]string{"default": "1", "work": "0"} {
		bookmarks := e.value(profile, `SELECT COUNT(*) FROM bookmarks WHERE slot = ? AND session_id = ?`, slot, "id-"+name)
		events := e.value(profile, `SELECT COUNT(*) FROM events WHERE kind = 'marker' AND session_id = ?`, "id-"+name)
		if bookmarks != want || events != want {
			e.t.Errorf("%s, %s: bookmarks=%s prior events=%s, want %s each", profile, name, bookmarks, events, want)
		}
	}
}

func TestCtlMoveLeavesBookmarksAndPriorEventsInSource(t *testing.T) {
	env := newMoveEnv(t)
	env.seed("default", "kept", "")
	env.bookmarked(4, "kept")
	env.expect("kept: moved to profile \"work\"\n", "", "-ctl", "move", "kept", "--to-profile", "work")
	env.leftBehind(4, "kept")
}

func TestCtlMoveFromGroupLeavesBookmarksInSource(t *testing.T) {
	env := newMoveEnv(t)
	env.seed("default", "one", "team")
	env.seed("default", "two", "team")
	env.bookmarked(1, "one")
	env.bookmarked(2, "two")
	env.expect("one: moved to profile \"work\", group \"team\"\ntwo: moved to profile \"work\", group \"team\"\n", "created group \"team\"\n",
		"-ctl", "move", "--from-group", "team", "--to-profile", "work")
	env.leftBehind(1, "one")
	env.leftBehind(2, "two")
}

func TestCtlOrphanedUnfinishedMoveCanBeDeleted(t *testing.T) {
	env := newMoveEnv(t)
	env.seed("work", "orphan", "")
	env.exec("work", `UPDATE sessions SET unfinished_from = 'default' WHERE id = 'id-orphan'`)
	env.expect("orphan: deleted\n", "", "work", "-ctl", "delete", "orphan", "--yes")
	if env.live("work", "id-orphan") {
		t.Fatal("the orphaned unfinished row is still live after delete")
	}
}
