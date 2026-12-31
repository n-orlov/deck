package service

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/store"
)

// followingService is a service on a private tmux server that keeps the
// DECK_SESSION_* variables current, as every deck process does.
func followingService(t *testing.T) Service {
	t.Helper()
	svc := newArchiveTestService(t)
	svc.FollowRowChanges()
	return svc
}

func startShell(t *testing.T, svc Service, name string) store.Session {
	t.Helper()
	session, err := svc.CreateShell(context.Background(), ShellCreateInput{Name: name, CWD: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return session
}

// wantSessionVariable reads key through show-environment on exactly the row's
// tmux session.
func wantSessionVariable(t *testing.T, svc Service, slug, key, want string) {
	t.Helper()
	out, err := exec.Command("tmux", "-L", svc.TMux.Socket, "show-environment", "-t", "=deck_"+slug, key).CombinedOutput()
	if err != nil {
		t.Fatalf("show-environment %s: %v: %s", key, err, out)
	}
	if got := strings.TrimSuffix(string(out), "\n"); got != key+"="+want {
		t.Fatalf("show-environment = %q, want %q", got, key+"="+want)
	}
}

// R539: a name typed in deck, and one adopted from the agent, reach the live
// session's DECK_SESSION_NAME. A name that ends in ";" is set whole.
func TestARenameSetsDeckSessionName(t *testing.T) {
	svc := followingService(t)
	ctx := context.Background()
	row := startShell(t, svc, "first-name")
	wantSessionVariable(t, svc, row.Slug, "DECK_SESSION_NAME", "first-name")

	if _, err := svc.Rename(ctx, row.ID, "typed name;"); err != nil {
		t.Fatal(err)
	}
	wantSessionVariable(t, svc, row.Slug, "DECK_SESSION_NAME", "typed name;")
}

// R539: the name the naming rules take from the agent is set too.
func TestAnAdoptedNameSetsDeckSessionName(t *testing.T) {
	svc := followingService(t)
	ctx := context.Background()
	row := startShell(t, svc, "made-up")
	// The first observation of a named row only sets its baseline.
	if _, err := svc.Store.CommitNameObservation(ctx, row.ID, row.NameGuard(), store.NameObservation{Observed: true}, 1); err != nil {
		t.Fatal(err)
	}
	row, err := svc.Store.GetSession(ctx, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	obs := store.NameObservation{Observed: true, Chosen: "chosen there", Name: "chosen there", RowName: "made-up", Source: "harness:claude"}
	outcome, err := svc.Store.CommitNameObservation(ctx, row.ID, row.NameGuard(), obs, 2)
	if err != nil || !outcome.Renamed {
		t.Fatalf("observation = %+v, %v", outcome, err)
	}
	wantSessionVariable(t, svc, row.Slug, "DECK_SESSION_NAME", "chosen there")
}

// R539: a new conversation id, with or without its name, and one taken off the
// row reach DECK_SESSION_CONVERSATION_ID.
func TestAConversationChangeSetsDeckSessionConversationID(t *testing.T) {
	svc := followingService(t)
	ctx := context.Background()
	row := startShell(t, svc, "conv")
	const key = "DECK_SESSION_CONVERSATION_ID"

	if err := svc.Store.SetConversationID(ctx, row.ID, "conversation-one", "hook", 1); err != nil {
		t.Fatal(err)
	}
	wantSessionVariable(t, svc, row.Slug, key, "conversation-one")

	current, err := svc.Store.GetSession(ctx, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	obs := store.NameObservation{Observed: true, Chosen: "its name", Name: "its name", RowName: "conv", Source: "harness:claude"}
	if _, err := svc.Store.SetConversationIDNamed(ctx, row.ID, "conversation-two", "hook", current.NameGuard(), obs, 2); err != nil {
		t.Fatal(err)
	}
	wantSessionVariable(t, svc, row.Slug, key, "conversation-two")

	if err := svc.Store.ForgetConversationID(ctx, row.ID, "conversation-two", "resume", 3); err != nil {
		t.Fatal(err)
	}
	wantSessionVariable(t, svc, row.Slug, key, "")
}

// R539: a new permission profile reaches DECK_SESSION_PROFILE.
func TestAProfileChangeSetsDeckSessionProfile(t *testing.T) {
	svc := followingService(t)
	row := startShell(t, svc, "profile")
	if err := svc.Store.SetPermissionProfile(context.Background(), row.ID, "plan", "user", 1); err != nil {
		t.Fatal(err)
	}
	wantSessionVariable(t, svc, row.Slug, "DECK_SESSION_PROFILE", "plan")
}

// R539: a move, a rename of the group and its removal reach
// DECK_SESSION_GROUP of every member.
func TestAGroupChangeSetsDeckSessionGroup(t *testing.T) {
	svc := followingService(t)
	ctx := context.Background()
	first, second := startShell(t, svc, "first"), startShell(t, svc, "second")
	group, err := svc.Store.CreateGroup(ctx, "crew")
	if err != nil {
		t.Fatal(err)
	}
	const key = "DECK_SESSION_GROUP"
	members := func(want string) {
		t.Helper()
		wantSessionVariable(t, svc, first.Slug, key, want)
		wantSessionVariable(t, svc, second.Slug, key, want)
	}
	for _, id := range []string{first.ID, second.ID} {
		if _, err := svc.SetSessionGroup(ctx, id, group.ID); err != nil {
			t.Fatal(err)
		}
	}
	members("crew")
	if err := svc.Store.RenameGroup(ctx, group.ID, "team"); err != nil {
		t.Fatal(err)
	}
	members("team")
	if err := svc.Store.DeleteGroup(ctx, group.ID); err != nil {
		t.Fatal(err)
	}
	members("")
}

// R539: a row without a tmux session of its own writes into no other one, the
// one of a session whose name only starts with its name included, and that is
// no failure.
func TestARowWithoutASessionWritesIntoNoOther(t *testing.T) {
	svc := followingService(t)
	ctx := context.Background()
	gone := startShell(t, svc, "work")
	other := startShell(t, svc, "work-two")
	if err := svc.Kill(ctx, gone); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Rename(ctx, gone.ID, "stopped-now"); err != nil {
		t.Fatal(err)
	}
	wantSessionVariable(t, svc, other.Slug, "DECK_SESSION_NAME", "work-two")
	if log := readAuditLog(t, svc); strings.Contains(log, "session_env.failed") {
		t.Fatalf("a row with no session was logged as a failure:\n%s", log)
	}
}

// secondWriter lets another writer run between the first writer's read of the
// row and its set.
type secondWriter struct {
	next  sessionVariableSetter
	write func()
}

func (w *secondWriter) SetSessionVariable(ctx context.Context, slug, key, value string) (bool, error) {
	if write := w.write; write != nil {
		w.write = nil
		write()
	}
	return w.next.SetSessionVariable(ctx, slug, key, value)
}

// R539: a writer whose value is stale by the time it is set reads the row again
// and sets the stored one, so two writers leave the last stored value.
func TestTwoWritersLeaveTheStoredValue(t *testing.T) {
	svc := newArchiveTestService(t)
	ctx := context.Background()
	row := startShell(t, svc, "two-writers")

	// The second writer is another deck process: its own service.
	other := svc
	other.Store = openSecondStore(t, svc)
	other.FollowRowChanges()
	svc.VariablePane = &secondWriter{next: svc.TMux, write: func() {
		if _, err := other.Rename(ctx, row.ID, "second"); err != nil {
			t.Error(err)
		}
	}}
	svc.FollowRowChanges()
	if _, err := svc.Rename(ctx, row.ID, "first"); err != nil {
		t.Fatal(err)
	}
	stored, err := svc.Store.GetSession(ctx, row.ID)
	if err != nil || stored.Name != "second" {
		t.Fatalf("stored name = %q, %v; want second", stored.Name, err)
	}
	wantSessionVariable(t, svc, row.Slug, "DECK_SESSION_NAME", "second")
}

// R539: a pane started after the rename has the new name.
func TestANewPaneHasTheNewName(t *testing.T) {
	svc := followingService(t)
	row := startShell(t, svc, "before")
	if _, err := svc.Rename(context.Background(), row.ID, "after"); err != nil {
		t.Fatal(err)
	}
	seen := filepath.Join(t.TempDir(), "seen")
	command := `printf %s "$DECK_SESSION_NAME" >` + seen + `.part && mv ` + seen + `.part ` + seen
	if out, err := exec.Command("tmux", "-L", svc.TMux.Socket, "split-window", "-d", "-t", "=deck_"+row.Slug+":", command).CombinedOutput(); err != nil {
		t.Fatalf("split-window: %v: %s", err, out)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		got, err := os.ReadFile(seen)
		if err == nil {
			if string(got) != "after" {
				t.Fatalf("the new pane has DECK_SESSION_NAME=%q, want after", got)
			}
			return
		}
		if !errors.Is(err, os.ErrNotExist) || time.Now().After(deadline) {
			t.Fatalf("the new pane reported nothing: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// R539: a tmux that cannot set the variable leaves the rename in place, and the
// log names the variable and not the value.
func TestAFailedSetLeavesTheRenameAndLogsNoValue(t *testing.T) {
	const marker = "renamed-value-marker"
	svc := newArchiveTestService(t)
	ctx := context.Background()
	row := startShell(t, svc, "kept")
	svc.TMux.Binary = failingTmux(t, "set-environment")
	svc.FollowRowChanges()

	renamed, err := svc.Rename(ctx, row.ID, marker)
	if err != nil || renamed.Name != marker {
		t.Fatalf("rename = %q, %v; want it to stand", renamed.Name, err)
	}
	log := readAuditLog(t, svc)
	if !strings.Contains(log, "session_env.failed DECK_SESSION_NAME") {
		t.Fatalf("the failure was not logged:\n%s", log)
	}
	if strings.Contains(log, marker) {
		t.Fatalf("the log holds the value:\n%s", log)
	}
}

// R539: a process that holds its changes sets nothing when it writes, and the
// stored value once it follows them.
func TestHeldChangesAreSetWhenFollowed(t *testing.T) {
	svc := newArchiveTestService(t)
	held := svc.HoldRowChanges()
	ctx := context.Background()
	row := startShell(t, svc, "before")
	if _, err := svc.Rename(ctx, row.ID, "after"); err != nil {
		t.Fatal(err)
	}
	wantSessionVariable(t, svc, row.Slug, "DECK_SESSION_NAME", "before")
	held.Follow(ctx, 10*time.Second)()
	wantSessionVariable(t, svc, row.Slug, "DECK_SESSION_NAME", "after")
}

// hungSetter is a tmux that answers no set before its context ends.
type hungSetter struct{ deadlines []time.Time }

func (h *hungSetter) SetSessionVariable(ctx context.Context, _, _, _ string) (bool, error) {
	deadline, _ := ctx.Deadline()
	h.deadlines = append(h.deadlines, deadline)
	return true, context.DeadlineExceeded
}

// R539: every member of a changed group is followed under one bound, so a tmux
// that hangs holds the writer once and not once per member.
func TestAGroupChangeIsFollowedUnderOneBound(t *testing.T) {
	svc := newArchiveTestService(t)
	ctx := context.Background()
	first, second := startShell(t, svc, "first"), startShell(t, svc, "second")
	group, err := svc.Store.CreateGroup(ctx, "crew")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{first.ID, second.ID} {
		if _, err := svc.SetSessionGroup(ctx, id, group.ID); err != nil {
			t.Fatal(err)
		}
	}
	hung := &hungSetter{}
	svc.VariablePane = hung
	svc.FollowRowChanges()
	if err := svc.Store.RenameGroup(ctx, group.ID, "team"); err != nil {
		t.Fatal(err)
	}
	if len(hung.deadlines) != 2 || hung.deadlines[0].IsZero() || !hung.deadlines[0].Equal(hung.deadlines[1]) {
		t.Fatalf("deadlines = %v, want one shared by both members", hung.deadlines)
	}
}

func readAuditLog(t *testing.T, svc Service) string {
	t.Helper()
	log, err := os.ReadFile(svc.Audit.Path())
	if err != nil {
		t.Fatal(err)
	}
	return string(log)
}

// openSecondStore opens svc's state database again, as another process does.
func openSecondStore(t *testing.T, svc Service) *store.Store {
	t.Helper()
	db, err := store.OpenPath(svc.DeckHome, filepath.Join(svc.DeckHome, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}
