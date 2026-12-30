package tui

// R541: deck opens on the selection the last exit saved. The fixture is
// selection_keeps_place_test.go's: the screen order is other (o1 o2 o3 o4),
// main (g1 g2 g3), single (s1), then default, and the attention order, whose
// first session is deck's default selection, starts at g1.

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

// exit is a normal exit of the fixture's deck.
func (f *placeFixture) exit() {
	f.t.Helper()
	if err := f.m.SaveSelection(context.Background()); err != nil {
		f.t.Fatal(err)
	}
}

// start replaces the fixture's model with a newly started deck.
func (f *placeFixture) start() {
	f.t.Helper()
	f.m = New(f.st, config.Settings{}, "")
	f.send(tea.WindowSizeMsg{Width: 100, Height: 40})
	f.reload()
}

func (f *placeFixture) storeRename(id, name string) {
	f.t.Helper()
	if err := f.st.RenameSession(context.Background(), id, name, "user", 600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *placeFixture) storeMove(id, group string) {
	f.t.Helper()
	if err := f.st.SetSessionGroup(context.Background(), id, f.groups[group], "user", 600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *placeFixture) storeUIState(value string) {
	f.t.Helper()
	if _, err := f.st.DB().Exec(`INSERT INTO ui_state (key, value) VALUES ('selection', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, value); err != nil {
		f.t.Fatal(err)
	}
}

func TestDeckOpensOnTheSessionItWasLeftOn(t *testing.T) {
	for _, tc := range []struct {
		name, left string
		between    func(*placeFixture)
		want       string
	}{
		{"unchanged", "o3", func(*placeFixture) {}, "o3"},
		{"renamed since", "o3", func(f *placeFixture) { f.storeRename("o3", "aaa-renamed") }, "o3"},
		{"moved to another group since", "o3", func(f *placeFixture) { f.storeMove("o3", "single") }, "o3"},
		{"gone: the row now in its place", "o2", func(f *placeFixture) { f.storeDelete("o2") }, "o3"},
		{"gone from the first place", "o1", func(f *placeFixture) { f.storeArchive("o1") }, "o2"},
		{"gone from the last place: the previous row", "o4", func(f *placeFixture) { f.storeDelete("o4") }, "o3"},
		{"gone with its next row: the one after that", "o2", func(f *placeFixture) {
			f.storeDelete("o2")
			f.storeDelete("o3")
		}, "o4"},
		{"gone with a row above it: still its next row", "o2", func(f *placeFixture) {
			f.storeDelete("o1")
			f.storeDelete("o2")
		}, "o3"},
		{"gone and its next row moved away", "o2", func(f *placeFixture) {
			f.storeDelete("o2")
			f.storeMove("o3", "main")
		}, "o4"},
		{"gone with every row listed beside it: the header, not a row that joined since", "g2", func(f *placeFixture) {
			for _, id := range []string{"g1", "g2", "g3"} {
				f.storeDelete(id)
			}
			f.storeMove("o1", "main")
			f.storeMove("o2", "main")
			f.storeMove("o3", "main")
		}, "header:main"},
		{"gone and the only one, with a row that joined since: the header", "s1", func(f *placeFixture) {
			f.storeDelete("s1")
			f.storeMove("o1", "single")
		}, "header:single"},
		{"gone and the only one: the header", "s1", func(f *placeFixture) { f.storeDelete("s1") }, "header:single"},
		{"gone together with its group: today's default", "s1", func(f *placeFixture) {
			f.storeDelete("s1")
			if _, err := f.st.DB().Exec(`UPDATE sessions SET group_id = NULL WHERE group_id = ?`, f.groups["single"]); err != nil {
				f.t.Fatal(err)
			}
			if _, err := f.st.DB().Exec(`DELETE FROM groups WHERE id = ?`, f.groups["single"]); err != nil {
				f.t.Fatal(err)
			}
		}, "g1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPlaceFixture(t)
			f.selectSession(tc.left)
			f.exit()
			tc.between(f)
			f.start()
			f.want(tc.want, "after the restart")
			f.reload()
			f.want(tc.want, "after the next reload")
		})
	}
}

func TestDeckOpensOnTheHeaderOfAFoldedGroup(t *testing.T) {
	for _, tc := range []struct{ name, left string }{{"listed", "o3"}, {"gone", "o2"}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPlaceFixture(t)
			f.selectSession(tc.left)
			f.exit()
			// Another deck folds the group, then the session may go.
			if err := f.st.SetCollapsedGroups(context.Background(), map[int64]bool{f.groups["other"]: true}); err != nil {
				t.Fatal(err)
			}
			if tc.name == "gone" {
				f.storeDelete(tc.left)
			}
			f.start()
			f.want("header:other", "after the restart")
			if !f.m.isGroupCollapsed(f.groups["other"]) {
				t.Fatalf("the group did not stay folded\n%s", f.m.View())
			}
		})
	}
}

func TestDeckOpensOnTheGroupHeaderItWasLeftOn(t *testing.T) {
	for _, group := range []string{"single", "other"} {
		t.Run(group, func(t *testing.T) {
			f := newPlaceFixture(t)
			f.m.setSelection(headerCursor(f.groups[group]))
			f.exit()
			f.start()
			f.want("header:"+group, "after the restart")
		})
	}
}

// An empty group's header survives the first-session promotion when nothing
// else is listed.
func TestDeckOpensOnAnEmptyGroupHeader(t *testing.T) {
	f := newPlaceFixture(t)
	for _, row := range placeRows {
		f.storeDelete(row.name)
	}
	f.reload()
	f.m.setSelection(headerCursor(f.groups["single"]))
	f.exit()
	f.start()
	f.want("header:single", "after the restart")
	f.reload()
	f.want("header:single", "after the next reload")
}

func TestTheLastDeckToExitWins(t *testing.T) {
	f := newPlaceFixture(t)
	other := &placeFixture{t: t, st: f.st, groups: f.groups}
	other.start()
	f.selectSession("o3")
	other.selectSession("g2")
	f.exit()
	other.exit()
	f.start()
	f.want("g2", "after the second deck exited last")
	f.selectSession("o2")
	other.exit()
	f.exit()
	f.start()
	f.want("o2", "after the first deck exited last")
}

func TestAnUnreadableSavedSelectionIsIgnoredAndReplaced(t *testing.T) {
	for _, value := range []string{"not json", "{}", "null", `[1]`, `{"session":"o3"}`, `{"session":"o3","group":0}`, `{"session":"o3","group":0,"rows":["o1"]}`} {
		t.Run(value, func(t *testing.T) {
			f := newPlaceFixture(t)
			f.storeUIState(value)
			f.start()
			f.want("g1", "with an unreadable saved value")
			f.selectSession("o3")
			f.exit()
			f.start()
			f.want("o3", "after the next exit")
		})
	}
}

func TestAnExplicitSelectRequestAtStartWins(t *testing.T) {
	f := newPlaceFixture(t)
	f.selectSession("o3")
	f.exit()
	f.m = New(f.st, config.Settings{}, "")
	f.m.pendingSelectSessionID = "g3"
	f.send(tea.WindowSizeMsg{Width: 100, Height: 40})
	f.reload()
	f.want("g3", "with a session asked for at start")
}

func TestASelectionMadeBeforeTheFirstListStays(t *testing.T) {
	f := newPlaceFixture(t)
	f.selectSession("o3")
	f.exit()
	f.m = New(f.st, config.Settings{}, "")
	f.send(tea.WindowSizeMsg{Width: 100, Height: 40})
	f.m.setSelection(headerCursor(0))
	f.reload()
	f.want("header:default", "with a selection made before the list")
}

func TestAnExitBeforeAnyListKeepsTheSavedSelection(t *testing.T) {
	f := newPlaceFixture(t)
	f.selectSession("o3")
	f.exit()
	f.m = New(f.st, config.Settings{}, "")
	f.exit()
	f.start()
	f.want("o3", "after an exit that never loaded a list")
}

// Under a filter the saved place is the one in the unfiltered list.
func TestAnExitUnderAFilterSavesThePlaceInTheWholeList(t *testing.T) {
	f := newPlaceFixture(t)
	f.filter("o3")
	f.selectSession("o3")
	f.exit()
	f.storeDelete("o3")
	f.start()
	f.want("o4", "after the restart")
}

// The window size may arrive after the list; the restored row is still shown.
func TestARestoredSelectionIsScrolledIntoViewWhenTheSizeArrivesLate(t *testing.T) {
	f := newPlaceFixture(t)
	f.selectSession("s1")
	f.exit()
	f.m = New(f.st, config.Settings{}, "")
	f.reload()
	f.send(tea.WindowSizeMsg{Width: 100, Height: 10})
	f.want("s1", "after the restart")
	if view := f.m.View(); !strings.Contains(view, "s1") {
		t.Fatalf("the restored row is off the screen\n%s", view)
	}
}

// A deck with no session at all saves the header it selects by itself. Restored
// on such a deck it is still the default, so the first session to arrive under
// it is selected, as on a deck with nothing saved.
func TestARestoredHeaderOfAnEmptyDeckStillTakesTheFirstSession(t *testing.T) {
	f := newPlaceFixture(t)
	for _, row := range placeRows {
		f.storeDelete(row.name)
	}
	f.start()
	f.want("header:main", "on the empty deck")
	f.exit()
	f.start()
	f.want("header:main", "after the restart")
	if _, err := f.st.CreateSession(context.Background(), store.CreateSessionInput{
		ID: "first", Name: "first", CWD: "/work", Agent: "shell", CapturedPath: "/bin",
		Status: "running", StatusAt: 700, CreatedAt: 700,
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetSessionGroup(context.Background(), "first", f.groups["main"], "user", 700); err != nil {
		t.Fatal(err)
	}
	f.reload()
	f.want("first", "once a session arrives")
}
