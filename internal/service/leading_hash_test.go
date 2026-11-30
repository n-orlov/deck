package service

import (
	"context"
	"testing"
)

// R459 (#141): a typed name never keeps its leading `#`: rename stores `7` for
// `#7`, a create's typed `#7` is `7`, and a name of only `#` is blank, so the
// create derives one and rename refuses.
func TestRenameStoresNoLeadingHash(t *testing.T) {
	svc, db, _, _ := newAgentTestService(t, nil, "rename-hash")
	row := adoptRow(t, db, "row-a", "swift-otter", "user")
	ctx := context.Background()

	if _, err := svc.Rename(ctx, row.ID, "#7"); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetSession(ctx, row.ID)
	if err != nil || got.Name != "7" {
		t.Fatalf("after Rename to #7: name=%q err=%v, want 7", got.Name, err)
	}
	if _, _, err := svc.RenameAndPush(ctx, row.ID, "  ## sprint"); err != nil {
		t.Fatal(err)
	}
	if got, _ = db.GetSession(ctx, row.ID); got.Name != "sprint" {
		t.Fatalf("after RenameAndPush to '  ## sprint': name=%q, want sprint", got.Name)
	}
	if _, err := svc.Rename(ctx, row.ID, "###"); err == nil {
		t.Fatal("a rename to only # was accepted; it is a blank name")
	}
	if got, _ = db.GetSession(ctx, row.ID); got.Name != "sprint" {
		t.Fatalf("a refused rename changed the name to %q", got.Name)
	}
}

func TestResolveBlankNameDropsLeadingHash(t *testing.T) {
	svc, _, _, _ := newAgentTestService(t, nil, "blank-hash")
	ctx := context.Background()
	name, source, err := svc.ResolveBlankName(ctx, "#7", t.TempDir())
	if err != nil || name != "7" || source != "user" {
		t.Fatalf("typed #7: %q %q %v, want 7 user", name, source, err)
	}
	name, source, err = svc.ResolveBlankName(ctx, "###", "/work/api")
	if err != nil || source != "derived" || name == "" || name[0] == '#' {
		t.Fatalf("typed ###: %q %q %v, want a derived name", name, source, err)
	}
}
