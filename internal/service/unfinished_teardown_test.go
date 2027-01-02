package service

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/n-orlov/deck/internal/store"
)

// TestUnfinishedRowRunsNoPostDestroy: deleting or archiving the unfinished row
// of a move runs neither the session's post_destroy nor the global one, which
// would release what the source session still uses (R587). A caller's older
// copy of a row whose move has since finished runs both.
func TestUnfinishedRowRunsNoPostDestroy(t *testing.T) {
	teardowns := map[string]func(Service, context.Context, store.Session) (string, error){
		"delete": Service.Delete, "archive": Service.Archive,
	}
	for name, teardown := range teardowns {
		for _, finished := range []bool{false, true} {
			t.Run(name+map[bool]string{false: " unfinished", true: " stale copy"}[finished], func(t *testing.T) {
				ctx := context.Background()
				svc := newArchiveTestService(t)
				ran := filepath.Join(t.TempDir(), "hooks")
				svc.GlobalPostDestroy = "echo global >> " + ran
				session, err := svc.CreateShell(ctx, ShellCreateInput{Name: "moved", CWD: t.TempDir(), PostDestroy: "echo session >> " + ran})
				if err != nil {
					t.Fatalf("create shell: %v", err)
				}
				if err := svc.Kill(ctx, session); err != nil {
					t.Fatal(err)
				}
				mark := func(value any) {
					if _, err := svc.Store.DB().Exec(`UPDATE sessions SET unfinished_from = ? WHERE id = ?`, value, session.ID); err != nil {
						t.Fatal(err)
					}
				}
				mark("work")
				listed, err := svc.Store.GetSession(ctx, session.ID)
				if err != nil {
					t.Fatal(err)
				}
				want := 0
				if finished {
					mark(nil)
					want = 2
				}
				if message, err := teardown(svc, ctx, listed); err != nil || message != "" {
					t.Fatalf("%s = %q, %v", name, message, err)
				}
				if got := readNonEmptyLines(t, ran); len(got) != want {
					t.Fatalf("hooks run = %v, want %d", got, want)
				}
			})
		}
	}
}
