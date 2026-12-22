package store

import (
	"context"
	"strings"
	"testing"
)

// The three names of #150: a zero-width space hiding a leading "#", a
// right-to-left override, and a byte that is not UTF-8.
var refusedGroupNames = []struct{ name, wantErr string }{
	{"\u200b#ops", "format character"},
	{"\u202eevil", "format character"},
	{"x\xff", "not valid UTF-8"},
}

func TestGroupNameRefusesFormatCharactersAndInvalidUTF8(t *testing.T) {
	ctx := context.Background()
	s := openValidationStore(t)
	existing, err := s.CreateGroup(ctx, "sprint work")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range refusedGroupNames {
		if _, err := s.CreateGroup(ctx, tc.name); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("CreateGroup(%q) error = %v; want it to contain %q", tc.name, err, tc.wantErr)
		}
		if err := s.RenameGroup(ctx, existing.ID, tc.name); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("RenameGroup(%q) error = %v; want it to contain %q", tc.name, err, tc.wantErr)
		}
	}
	groups, err := s.ListGroups(ctx)
	if err != nil || len(groups) != 1 || groups[0] != existing {
		t.Fatalf("groups after the refused calls = %+v, %v; want only %+v", groups, err, existing)
	}
}

// A group stored under a name the validator now refuses (an earlier deck
// accepted it) still loads, renames to a good name and deletes.
func TestStoredRefusedGroupNameStillLoadsRenamesAndDeletes(t *testing.T) {
	ctx := context.Background()
	for _, tc := range refusedGroupNames {
		s := openValidationStore(t)
		if _, err := s.db.ExecContext(ctx, `INSERT INTO groups (name) VALUES (?)`, tc.name); err != nil {
			t.Fatal(err)
		}
		groups, err := s.ListGroups(ctx)
		if err != nil || len(groups) != 1 || groups[0].Name != tc.name {
			t.Fatalf("ListGroups() = %+v, %v; want the stored %q", groups, err, tc.name)
		}
		id := groups[0].ID
		if err := s.RenameGroup(ctx, id, "ops"); err != nil {
			t.Fatalf("rename %q to a good name: %v", tc.name, err)
		}
		groups, err = s.ListGroups(ctx)
		if err != nil || len(groups) != 1 || groups[0] != (Group{ID: id, Name: "ops"}) {
			t.Fatalf("ListGroups() after renaming %q = %+v, %v; want ops", tc.name, groups, err)
		}
		if err := s.DeleteGroup(ctx, id); err != nil {
			t.Fatalf("delete the renamed %q: %v", tc.name, err)
		}
		// Deleting needs no rename first.
		result, err := s.db.ExecContext(ctx, `INSERT INTO groups (name) VALUES (?)`, tc.name)
		if err != nil {
			t.Fatal(err)
		}
		bad, err := result.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		if err := s.DeleteGroup(ctx, bad); err != nil {
			t.Fatalf("delete %q: %v", tc.name, err)
		}
		if groups, err := s.ListGroups(ctx); err != nil || len(groups) != 0 {
			t.Fatalf("ListGroups() after deleting %q = %+v, %v; want none", tc.name, groups, err)
		}
	}
}
