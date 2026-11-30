package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

// openCreateOnGroupField opens the create modal over db and focuses Group.
func openCreateOnGroupField(t *testing.T, names ...string) (Model, func() []string) {
	t.Helper()
	db := openStoreForLastCreateGroup(t)
	for _, n := range names {
		if _, err := db.CreateGroup(context.Background(), n); err != nil {
			t.Fatal(err)
		}
	}
	updated, _ := New(db, config.Settings{}, "").Update(key("n"))
	m := updated.(Model)
	m.createField = createFieldGroup
	return m, func() []string {
		groups, err := db.ListGroups(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		out := make([]string, 0, len(groups))
		for _, g := range groups {
			out = append(out, g.Name)
		}
		return out
	}
}

func pressKeys(m Model, keys ...string) Model {
	for _, k := range keys {
		updated, _ := m.Update(key(k))
		m = updated.(Model)
	}
	return m
}

func TestCreateGroupCycleEndsWithNewGroupOption(t *testing.T) {
	m, _ := openCreateOnGroupField(t, "shells", "tooling")
	options := m.createGroupCycleOptions()
	var names []string
	for _, o := range options {
		names = append(names, o.Name)
	}
	if got, want := strings.Join(names, "|"), "shells|tooling|default|"+newGroupOptionLabel; got != want {
		t.Fatalf("cycle order = %q, want %q", got, want)
	}
}

func TestCreateGroupNameEscReturnsToPreviousOptionAndWritesNothing(t *testing.T) {
	m, groups := openCreateOnGroupField(t, "shells")
	m = pressKeys(m, "left")
	if m.createGroupName(m.createGroupID) != "shells" {
		t.Fatalf("setup: selected %q, want shells", m.createGroupName(m.createGroupID))
	}
	m = pressKeys(m, "left")
	if !m.createGroupNaming {
		t.Fatal("cycling onto + new group… did not open the name input")
	}
	m = pressKeys(m, "g", "h", "o", "s", "t")
	m = pressKeys(m, "esc")
	if m.createGroupNaming || !m.creating {
		t.Fatalf("esc at the name input: naming=%v creating=%v, want the input closed and the dialog open", m.createGroupNaming, m.creating)
	}
	if got := m.createGroupName(m.createGroupID); got != "shells" {
		t.Fatalf("selected after esc = %q, want shells", got)
	}
	if got := strings.Join(groups(), ","); got != "shells" {
		t.Fatalf("groups after esc = %q, want only shells", got)
	}
}

func TestCreateGroupNameTypesACommaLiterally(t *testing.T) {
	m, _ := openCreateOnGroupField(t)
	m = pressKeys(m, "right") // default -> + new group…
	m = pressKeys(m, "a", ",", "b")
	if got := m.createGroupEdit.Value(); got != "a,b" {
		t.Fatalf("name input holds %q, want a,b", got)
	}
	if m.settingsOpen {
		t.Fatal("a comma in the name input opened settings")
	}
}

func TestCreateGroupNameValidatorErrorBlocksAccept(t *testing.T) {
	m, groups := openCreateOnGroupField(t)
	m = pressKeys(m, "right", "#", "x")
	if help := m.createGroupNameHelp(); !strings.Contains(help, "must not start with - or #") {
		t.Fatalf("help = %q, want the validator's error", help)
	}
	m = pressKeys(m, "enter")
	if !m.createGroupNaming || m.createGroupNew != "" {
		t.Fatalf("enter on #x: naming=%v pending=%q, want the input kept open and nothing pending", m.createGroupNaming, m.createGroupNew)
	}
	if len(groups()) != 0 {
		t.Fatalf("groups = %v, want none", groups())
	}
}

func TestCreateGroupNameEmptyShowsValidatorErrorAndBlocksAccept(t *testing.T) {
	_, verr := store.ValidateGroupName("")
	if verr == nil {
		t.Fatal("the validator accepted an empty group name")
	}
	for _, typed := range [][]string{nil, {" ", " "}} {
		m, groups := openCreateOnGroupField(t, "shells")
		m = pressKeys(m, "left") // shells
		m = pressKeys(m, "left") // + new group…
		if !m.createGroupNaming {
			t.Fatal("cycling onto + new group… did not open the name input")
		}
		m = pressKeys(m, typed...)
		if help := m.createGroupNameHelp(); !strings.Contains(help, verr.Error()) {
			t.Fatalf("typed %q: help = %q, want the validator's error %q", typed, help, verr.Error())
		}
		m = pressKeys(m, "enter")
		if !m.createGroupNaming || m.createGroupNew != "" {
			t.Fatalf("typed %q, enter: naming=%v pending=%q, want the input kept open and nothing pending", typed, m.createGroupNaming, m.createGroupNew)
		}
		if help := m.createGroupNameHelp(); !strings.Contains(help, verr.Error()) {
			t.Fatalf("typed %q, after enter: help = %q, want the validator's error %q", typed, help, verr.Error())
		}
		if got := m.createGroupName(m.createGroupID); got != "shells" {
			t.Fatalf("typed %q: selected %q, want shells still selected", typed, got)
		}
		if len(groups()) != 1 {
			t.Fatalf("typed %q: groups = %v, want only shells", typed, groups())
		}
	}
}

func TestCreateGroupNameMatchesExistingCaseInsensitively(t *testing.T) {
	m, groups := openCreateOnGroupField(t, "shells")
	m = pressKeys(m, "right", "S", "h", "e", "l", "l", "s")
	if help := m.createGroupNameHelp(); !strings.Contains(help, "existing group") {
		t.Fatalf("help = %q, want the existing group hint", help)
	}
	m = pressKeys(m, "enter")
	if got := m.createGroupName(m.createGroupID); got != "shells" || m.createGroupNew != "" {
		t.Fatalf("selected %q pending %q, want shells and nothing pending", got, m.createGroupNew)
	}
	if len(groups()) != 1 {
		t.Fatalf("groups = %v, want only shells", groups())
	}
}

func TestEnsureNewGroupJoinsAGroupCreatedElsewhereAndCreatesOtherwise(t *testing.T) {
	db := openStoreForLastCreateGroup(t)
	ctx := context.Background()
	g, err := ensureNewGroup(ctx, db, "research")
	if err != nil || g.ID == 0 {
		t.Fatalf("create: %+v, %v", g, err)
	}
	again, err := ensureNewGroup(ctx, db, "Research")
	if err != nil || again.ID != g.ID {
		t.Fatalf("a name created elsewhere: %+v, %v, want the existing group %d", again, err, g.ID)
	}
	if _, err := ensureNewGroup(ctx, db, "#x"); err == nil {
		t.Fatal("ensureNewGroup accepted a name the validator refuses")
	}
}

func TestGroupAfterCreateJoinsTheWinnerOfARace(t *testing.T) {
	db := openStoreForLastCreateGroup(t)
	ctx := context.Background()
	won, err := db.CreateGroup(ctx, "research")
	if err != nil {
		t.Fatal(err)
	}
	lost := fmt.Errorf("group name %q %w", "research", store.ErrGroupNameExists)
	got, err := groupAfterCreate(ctx, db, "research", store.Group{}, lost)
	if err != nil || got.ID != won.ID {
		t.Fatalf("lost race: %+v, %v, want the winner %d", got, err, won.ID)
	}
	other := errors.New("disk full")
	if _, err := groupAfterCreate(ctx, db, "research", store.Group{}, other); !errors.Is(err, other) {
		t.Fatalf("another error was swallowed: %v", err)
	}
	if _, err := groupAfterCreate(ctx, db, "nobody", store.Group{}, lost); !errors.Is(err, store.ErrGroupNameExists) {
		t.Fatalf("a missing winner must keep the error, got %v", err)
	}
}

func TestCreateGroupResolverCreatesOnlyWhenAsked(t *testing.T) {
	m, groups := openCreateOnGroupField(t)
	resolve := m.createGroupResolver()
	if gid, err := resolve(context.Background()); err != nil || gid != nil {
		t.Fatalf("default: %v, %v, want nil", gid, err)
	}
	m = pressKeys(m, "right", "r", "e", "s", "e", "a", "r", "c", "h", "enter")
	if m.createGroupPendingName() != "research" || len(groups()) != 0 {
		t.Fatalf("accepting a name wrote a group early: pending %q groups %v", m.createGroupPendingName(), groups())
	}
	gid, err := m.createGroupResolver()(context.Background())
	if err != nil || gid == nil || len(groups()) != 1 {
		t.Fatalf("confirm: %v, %v, groups %v, want the group created", gid, err, groups())
	}
	if _, err := ensureNewGroup(context.Background(), nil, "x"); err == nil {
		t.Fatal("a missing store did not fail")
	}
}
