package tui

// R540: when the selected session leaves the list, the selection takes the
// place it held on the screen. Every fixture here has an attention order that
// interleaves the groups, so an index into m.sessions never names the stop the
// rule asks for.

import (
	"context"
	"path/filepath"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

type placeFixture struct {
	t      *testing.T
	st     *store.Store
	m      Model
	groups map[string]int64
}

// placeRows is the attention order (StatusAt ascending). The screen order is
// other (o1 o2 o3 o4), main (g1 g2 g3), single (s1), then default.
var placeRows = []struct{ name, group string }{
	{"g1", "main"}, {"o1", "other"}, {"g2", "main"}, {"o2", "other"},
	{"g3", "main"}, {"o3", "other"}, {"s1", "single"}, {"o4", "other"},
}

func newPlaceFixture(t *testing.T) *placeFixture {
	t.Helper()
	ctx := context.Background()
	home := filepath.Join(t.TempDir(), "deck")
	st, err := store.OpenPath(home, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	f := &placeFixture{t: t, st: st, groups: map[string]int64{}}
	for _, name := range []string{"main", "other", "single"} {
		group, err := st.CreateGroup(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		f.groups[name] = group.ID
	}
	for i, row := range placeRows {
		if _, err := st.CreateSession(ctx, store.CreateSessionInput{
			ID: row.name, Name: row.name, CWD: "/work", Agent: "shell", CapturedPath: "/bin",
			Status: "running", StatusAt: int64(10 * (i + 1)), CreatedAt: 100,
		}); err != nil {
			t.Fatal(err)
		}
		if err := st.SetSessionGroup(ctx, row.name, f.groups[row.group], "user", 100); err != nil {
			t.Fatal(err)
		}
	}
	f.m = New(st, config.Settings{}, "")
	f.m.width, f.m.height = 100, 40
	f.reload()
	return f
}

func (f *placeFixture) send(msg tea.Msg) {
	f.t.Helper()
	next, _ := f.m.Update(msg)
	f.m = next.(Model)
}

func (f *placeFixture) reload()         { f.send(f.m.loadSessions()) }
func (f *placeFixture) reloadArchived() { f.send(f.m.loadArchivedSessions()) }

func (f *placeFixture) press(keys ...string) {
	f.t.Helper()
	for _, k := range keys {
		f.send(key(k))
	}
}

func (f *placeFixture) selectSession(id string) {
	f.t.Helper()
	idx := indexOfSessionID(f.m.sessions, id)
	if idx < 0 {
		f.t.Fatalf("session %q is not listed", id)
	}
	f.m.setSelection(rowCursor(idx))
}

// selection names the selected stop: a session id, or "header:<group>".
func (f *placeFixture) selection() string {
	f.t.Helper()
	if s, ok := f.m.selectedSession(); ok {
		return s.ID
	}
	gid, ok := f.m.selected.GroupID()
	if !ok {
		return "nothing"
	}
	for name, id := range f.groups {
		if id == gid {
			return "header:" + name
		}
	}
	return "header:default"
}

func (f *placeFixture) want(stop, when string) {
	f.t.Helper()
	if got := f.selection(); got != stop {
		f.t.Fatalf("%s: selection = %s, want %s\n%s", when, got, stop, f.m.View())
	}
}

func (f *placeFixture) storeDelete(id string) {
	f.t.Helper()
	if err := f.st.SoftDeleteSession(context.Background(), id, 500); err != nil {
		f.t.Fatal(err)
	}
}

func (f *placeFixture) storeArchive(id string) {
	f.t.Helper()
	if err := f.st.ArchiveSession(context.Background(), id, 500); err != nil {
		f.t.Fatal(err)
	}
}

func (f *placeFixture) session(id string) store.Session {
	f.t.Helper()
	s, err := f.st.GetSession(context.Background(), id)
	if err != nil {
		f.t.Fatal(err)
	}
	return s
}

func TestSelectionKeepsItsPlaceWhenTheSelectedSessionLeaves(t *testing.T) {
	positions := []struct{ name, selected, want string }{
		{"first in the group", "g1", "g2"},
		{"middle of the group", "g2", "g3"},
		{"last in the group", "g3", "g2"},
		{"only one in the group", "s1", "header:single"},
	}
	removals := []struct {
		name   string
		remove func(f *placeFixture, id string)
	}{
		{"delete", func(f *placeFixture, id string) {
			f.storeDelete(id)
			f.send(sessionDeleted{session: f.session(id)})
		}},
		{"archive", func(f *placeFixture, id string) {
			f.storeArchive(id)
			f.send(sessionArchived{session: f.session(id)})
		}},
		// -ctl delete writes the same tombstone from another process; this
		// deck learns of it from its next reload alone.
		{"ctl delete", func(f *placeFixture, id string) { f.storeDelete(id) }},
	}
	for _, removal := range removals {
		for _, position := range positions {
			t.Run(removal.name+"/"+position.name, func(t *testing.T) {
				f := newPlaceFixture(t)
				f.selectSession(position.selected)
				removal.remove(f, position.selected)
				if removal.name != "ctl delete" {
					f.want(position.want, "in the frame that reports the removal")
				}
				f.reload()
				f.want(position.want, "after the reload")
			})
		}
	}
}

func TestSelectionSkipsRowsThatLeftTogetherWithTheSelectedOne(t *testing.T) {
	for _, tc := range []struct{ name, selected, other, want string }{
		{"the next one left too", "g1", "g2", "g3"},
		{"everything after left", "g2", "g3", "g1"},
		{"everything before left", "g3", "g2", "g1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPlaceFixture(t)
			f.selectSession(tc.selected)
			f.storeDelete(tc.selected)
			f.storeDelete(tc.other)
			f.reload()
			f.want(tc.want, "after two rows left at once")
		})
	}
}

// A marked-set dd reports all its rows in one message.
func TestSelectionSkipsRowsABulkDeleteRemoved(t *testing.T) {
	f := newPlaceFixture(t)
	f.selectSession("g2")
	f.storeDelete("g2")
	f.storeDelete("g3")
	f.send(sessionsBulkDeleted{
		sessions: []store.Session{f.session("g2"), f.session("g3")},
		errs:     []error{nil, nil},
	})
	f.want("g1", "in the frame that reports the bulk delete")
}

func (f *placeFixture) filter(query string) {
	f.t.Helper()
	f.press("/")
	f.reloadArchived()
	for _, r := range query {
		f.press(string(r))
	}
	f.press("enter")
}

func TestSelectionKeepsItsPlaceWhenARowIsUnarchived(t *testing.T) {
	for _, archivedFirst := range []bool{true, false} {
		name := "sessions reload first"
		if archivedFirst {
			name = "archived reload first"
		}
		t.Run(name, func(t *testing.T) {
			f := newPlaceFixture(t)
			f.storeArchive("g1")
			f.storeArchive("g2")
			f.reload()
			f.m.unarchiveSvc = func(ctx context.Context, id string) (store.Session, error) {
				if err := f.st.UnarchiveSession(ctx, id, 600); err != nil {
					return store.Session{}, err
				}
				return f.st.GetSession(ctx, id)
			}
			// The archived list: g3 is live, g1 and g2 follow it in the group.
			f.filter("main")
			f.selectSession("g1")
			next, cmd := f.m.Update(key("U"))
			f.m = next.(Model)
			f.send(cmd())
			f.want("g2", "in the frame that reports the unarchive")
			if archivedFirst {
				f.reloadArchived()
				f.reload()
			} else {
				f.reload()
				f.reloadArchived()
			}
			f.want("g2", "after both reloads")
		})
	}
}

func TestSelectionKeepsItsPlaceWhenTheFilterStopsMatching(t *testing.T) {
	f := newPlaceFixture(t)
	f.filter("running")
	f.selectSession("g1")
	if err := f.st.UpdateSessionStatus(context.Background(), store.StatusUpdateInput{
		SessionID: "g1", Status: "idle", Source: "test", At: 700,
	}); err != nil {
		t.Fatal(err)
	}
	f.reload()
	f.want("g2", "after g1 stopped matching the held filter")
}

func TestSelectionKeepsItsPlaceWhileAQueryIsTyped(t *testing.T) {
	f := newPlaceFixture(t)
	f.selectSession("s1")
	f.press("/", "m")
	// The query leaves the main group alone: s1's header is gone too and no
	// stop follows it, so the nearest one above takes over.
	f.want("g3", "after the query dropped the selected group")
}

// Another process removes an archived row a held query lists. The periodic
// reload does not read archived rows, so it asks for them.
func TestSelectionKeepsItsPlaceWhenAnArchivedRowIsRemovedElsewhere(t *testing.T) {
	f := newPlaceFixture(t)
	f.storeArchive("g1")
	f.storeArchive("g2")
	f.reload()
	f.filter("main")
	f.selectSession("g1")
	f.storeDelete("g1")
	next, cmd := f.m.Update(f.m.loadSessions())
	f.m = next.(Model)
	if cmd == nil {
		t.Fatal("a reload under a held query asked for nothing")
	}
	f.send(cmd())
	f.want("g2", "after another process deleted the archived row")
}

// A group that leaves whole under a filter, header included, hands over to the
// stop below before the stop above, and a header is a stop.
func TestSelectionGoesBelowADepartedGroupBeforeAboveIt(t *testing.T) {
	f := newPlaceFixture(t)
	f.filter("work")
	f.selectSession("o2")
	for _, id := range []string{"o1", "o2", "o3", "o4"} {
		f.storeDelete(id)
	}
	f.reload()
	f.want("header:single", "after the filtered group left whole")
}

// Clearing a filter adds rows. The selected session stays selected, and an
// archived one, which the unfiltered list does not hold, hands over its place.
func TestSelectionKeepsItsPlaceWhenTheFilterIsCleared(t *testing.T) {
	for _, field := range []string{"open", "closed"} {
		t.Run(field, func(t *testing.T) {
			f := newPlaceFixture(t)
			f.storeArchive("g1")
			f.reload()
			clearFilter := func() {
				if field == "open" {
					f.press("/", "esc")
				} else {
					f.press("esc")
				}
			}
			f.filter("main")
			f.selectSession("g2")
			clearFilter()
			f.want("g2", "after clearing the filter")
			f.filter("main")
			f.selectSession("g1")
			clearFilter()
			f.want("g3", "after clearing the filter that listed the archived row")
		})
	}
}

func TestSelectionStaysOnItsSessionThroughAResort(t *testing.T) {
	f := newPlaceFixture(t)
	f.selectSession("g1")
	if err := f.st.UpdateSessionStatus(context.Background(), store.StatusUpdateInput{
		SessionID: "g1", Status: "running", Source: "test", At: 900,
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.UpdateSessionStatus(context.Background(), store.StatusUpdateInput{
		SessionID: "g3", Status: "waiting", Source: "test", At: 901,
	}); err != nil {
		t.Fatal(err)
	}
	f.reload()
	if f.m.sessions[0].ID != "g3" {
		t.Fatalf("the reload did not re-sort: first row is %q", f.m.sessions[0].ID)
	}
	f.want("g1", "after a re-sort")
}

func (f *placeFixture) wireRestore() {
	f.m.restoreSvc = func(ctx context.Context, id string) (store.Session, error) {
		if err := f.st.RestoreSession(ctx, id, 800); err != nil {
			return store.Session{}, err
		}
		return f.st.GetSession(ctx, id)
	}
	f.m.unarchiveSvc = func(ctx context.Context, id string) (store.Session, error) {
		if err := f.st.UnarchiveSession(ctx, id, 800); err != nil {
			return store.Session{}, err
		}
		return f.st.GetSession(ctx, id)
	}
}

// undo presses u and delivers the undo's own result, without the reload.
func (f *placeFixture) undo() {
	f.t.Helper()
	next, cmd := f.m.Update(key("u"))
	f.m = next.(Model)
	if cmd == nil {
		f.t.Fatal("u issued no command")
	}
	f.send(cmd())
}

func TestUndoSelectsTheRestoredSession(t *testing.T) {
	t.Run("delete", func(t *testing.T) {
		f := newPlaceFixture(t)
		f.wireRestore()
		f.selectSession("g1")
		f.storeDelete("g1")
		f.send(sessionDeleted{session: f.session("g1")})
		f.reload()
		f.selectSession("o3")
		f.undo()
		f.reload()
		f.want("g1", "after undoing the delete")
	})
	t.Run("delete of an archived row under a filter", func(t *testing.T) {
		f := newPlaceFixture(t)
		f.wireRestore()
		f.storeArchive("g1")
		f.reload()
		f.filter("main")
		f.selectSession("g1")
		f.storeDelete("g1")
		f.send(sessionDeleted{session: f.session("g1")})
		f.want("g3", "after deleting the archived row")
		f.undo()
		f.reload()
		f.reloadArchived()
		f.want("g1", "after undoing the delete")
	})
	t.Run("bulk delete", func(t *testing.T) {
		f := newPlaceFixture(t)
		f.wireRestore()
		f.selectSession("g2")
		f.storeDelete("g2")
		f.storeDelete("g3")
		f.send(sessionsBulkDeleted{
			sessions: []store.Session{f.session("g2"), f.session("g3")},
			errs:     []error{nil, nil},
		})
		f.reload()
		f.undo()
		f.reload()
		f.want("g2", "after undoing the bulk delete")
	})
	t.Run("archive", func(t *testing.T) {
		f := newPlaceFixture(t)
		f.wireRestore()
		f.selectSession("g1")
		f.storeArchive("g1")
		f.send(sessionArchived{session: f.session("g1")})
		f.reload()
		f.undo()
		f.reload()
		f.want("g1", "after undoing the archive")
	})
}
