package service

import (
	"context"
	"testing"

	"github.com/n-orlov/deck/internal/store"
)

// TestRenameChangesNameLeavesSlugAndTmuxSessionUntouched proves task 013's
// service half end to end (SPEC §11.4, PRD requirement 31, I-8): a rename
// changes the store's `name` column and nothing else -- slug (the tmux
// identity deck_<slug>) is unchanged, and the live tmux session created
// under the ORIGINAL slug is still there, under that same name, after the
// rename.
func TestRenameChangesNameLeavesSlugAndTmuxSessionUntouched(t *testing.T) {
	svc := newArchiveTestService(t)
	cwd := t.TempDir()
	session, err := svc.CreateShell(context.Background(), ShellCreateInput{Name: "before-rename", CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	originalSlug := session.Slug

	live, err := svc.TMux.Exists(context.Background(), originalSlug)
	if err != nil {
		t.Fatal(err)
	}
	if !live {
		t.Fatalf("tmux session %q was not created by CreateShell", originalSlug)
	}

	renamed, err := svc.Rename(context.Background(), session.ID, "after-rename")
	if err != nil {
		t.Fatalf("rename: %v", err)
	}
	if renamed.Name != "after-rename" {
		t.Fatalf("name = %q, want %q", renamed.Name, "after-rename")
	}
	if renamed.Slug != originalSlug {
		t.Fatalf("slug changed from %q to %q; rename must never touch slug", originalSlug, renamed.Slug)
	}

	stillLive, err := svc.TMux.Exists(context.Background(), originalSlug)
	if err != nil {
		t.Fatal(err)
	}
	if !stillLive {
		t.Fatal("the live tmux session under the original slug is gone after a rename")
	}
	newSlugLive, err := svc.TMux.Exists(context.Background(), store.Slug("after-rename"))
	if err != nil {
		t.Fatal(err)
	}
	if newSlugLive {
		t.Fatal("a rename created a second tmux session under a new slug; it must not")
	}
}

// TestRenameRejectsBlankNameAndUnknownSession proves the guard clauses: a
// blank (or blank-after-trim) new name is refused, and so is an unknown
// session id, before any store mutation.
func TestRenameRejectsBlankNameAndUnknownSession(t *testing.T) {
	svc := newArchiveTestService(t)
	cwd := t.TempDir()
	session, err := svc.CreateShell(context.Background(), ShellCreateInput{Name: "guarded", CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Rename(context.Background(), session.ID, "   "); err == nil {
		t.Fatal("blank new name was accepted")
	}
	if _, err := svc.Rename(context.Background(), "not-a-real-id", "new-name"); err == nil {
		t.Fatal("unknown session id was accepted")
	}
	unchanged, err := svc.Store.GetSession(context.Background(), session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if unchanged.Name != "guarded" {
		t.Fatalf("name = %q, want unchanged %q", unchanged.Name, "guarded")
	}
}

// TestRenameAndTypedNamesAreStoredSanitised is R458 (#140): a rename to a name
// carrying escapes stores the clean name, and so does a typed create name; a
// name that is nothing but escapes is blank.
func TestRenameAndTypedNamesAreStoredSanitised(t *testing.T) {
	svc := newArchiveTestService(t)
	session, err := svc.CreateShell(context.Background(), ShellCreateInput{Name: "plain", CWD: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	renamed, err := svc.Rename(context.Background(), session.ID, "\x1b]52;c;ZXZpbA==\x07\x1b[31mred\x1b[0m\x00 name\x1b[2J")
	if err != nil || renamed.Name != "red name" {
		t.Fatalf("renamed to %q (%v), want \"red name\"", renamed.Name, err)
	}
	if stored, err := svc.Store.GetSession(context.Background(), session.ID); err != nil || stored.Name != "red name" {
		t.Fatalf("stored name %q (%v), want \"red name\"", stored.Name, err)
	}
	if _, err := svc.Rename(context.Background(), session.ID, "\x1b[2J\x07"); err == nil {
		t.Fatal("a name of only escapes was accepted")
	}
	name, source, err := svc.ResolveBlankName(context.Background(), "\x1b]0;t\x07typed\x1b[2J", "/work/x")
	if err != nil || name != "typed" || source != "user" {
		t.Fatalf("ResolveBlankName typed = %q %q %v, want typed/user", name, source, err)
	}
	// CreateShell stores the sanitised form whichever caller built its input.
	created, err := svc.CreateShell(context.Background(), ShellCreateInput{Name: "\x1b[31mmade\x1b[0m\x07 here", CWD: t.TempDir()})
	if err != nil || created.Name != "made here" {
		t.Fatalf("created %q (%v), want \"made here\"", created.Name, err)
	}
	if stored, err := svc.Store.GetSession(context.Background(), created.ID); err != nil || stored.Name != "made here" {
		t.Fatalf("stored created name %q (%v), want \"made here\"", stored.Name, err)
	}
}
