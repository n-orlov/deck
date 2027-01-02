package store

import (
	"context"
	"maps"
	"testing"
	"time"
)

func mustBookmark(t *testing.T, st *Store, slot int, id string) {
	t.Helper()
	if err := st.AssignBookmark(context.Background(), slot, id); err != nil {
		t.Fatal(err)
	}
}

func wantBookmarks(t *testing.T, st *Store, when string, want map[int]string) {
	t.Helper()
	got, err := st.Bookmarks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(got, want) {
		t.Fatalf("%s: bookmarks = %v, want %v", when, got, want)
	}
}

func markerEvents(t *testing.T, st *Store, id string) int {
	t.Helper()
	var n int
	if err := st.DB().QueryRow(`SELECT count(*) FROM events WHERE session_id = ? AND kind = 'marker'`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestMoveLeavesBookmarksAndEventsInTheSource: every slot and event of the
// moved session stays with its tombstone and none is copied (R572), until the
// ordinary sweep reaps the row. Deleting a session still clears its slots.
func TestMoveLeavesBookmarksAndEventsInTheSource(t *testing.T) {
	source, target := openMoveStore(t), openMoveStore(t)
	seedStopped(t, source, "a", "alpha")
	seedStopped(t, source, "b", "beta")
	ctx := context.Background()
	mustBookmark(t, source, 0, "a")
	mustBookmark(t, source, 9, "a")
	mustBookmark(t, source, 7, "b")
	for _, id := range []string{"a", "b"} {
		if err := source.RecordSessionEvent(ctx, id, "marker", "", 10); err != nil {
			t.Fatal(err)
		}
	}
	mustMove(t, source, target, moveOf("a", "default", "work"))
	all := map[int]string{0: "a", 7: "b", 9: "a"}
	wantBookmarks(t, source, "source after the move", all)
	wantBookmarks(t, target, "target after the move", map[int]string{})
	if rowState(t, source, "a") != "tombstoned" || markerEvents(t, source, "a") != 1 || markerEvents(t, target, "a") != 0 {
		t.Fatalf("source %s with %d events, target %d", rowState(t, source, "a"), markerEvents(t, source, "a"), markerEvents(t, target, "a"))
	}

	later := int64(100 * 24 * time.Hour / time.Millisecond)
	if _, err := source.SweepTombstones(ctx, time.Minute, later); err != nil {
		t.Fatal(err)
	}
	wantBookmarks(t, source, "after the sweep", map[int]string{7: "b"})
	if markerEvents(t, source, "b") != 1 {
		t.Fatalf("the session that stayed has %d events", markerEvents(t, source, "b"))
	}
	if rowState(t, source, "a") != "absent" || markerEvents(t, source, "a") != 0 {
		t.Fatalf("after the sweep: source %s with %d events", rowState(t, source, "a"), markerEvents(t, source, "a"))
	}
	if err := source.SoftDeleteSession(ctx, "b", later); err != nil {
		t.Fatal(err)
	}
	wantBookmarks(t, source, "after an ordinary delete", map[int]string{})
}

// TestMoveThatFailsOrIsCutKeepsTheSourceBookmarks: a move that fails at step
// 3, one cut after it and finished later, and the move back each leave every
// profile its own slots.
func TestMoveThatFailsOrIsCutKeepsTheSourceBookmarks(t *testing.T) {
	source, target := openMoveStore(t), openMoveStore(t)
	seedStopped(t, source, "a", "alpha")
	mustBookmark(t, source, 3, "a")
	ctx := context.Background()
	want := map[int]string{3: "a"}

	mustExec(t, source, `CREATE TRIGGER broken BEFORE INSERT ON moved_sessions BEGIN SELECT RAISE(ABORT, 'broken disk'); END`)
	if _, err := source.MoveSession(ctx, target, moveOf("a", "default", "work")); err == nil {
		t.Fatal("the move did not fail")
	}
	wantBookmarks(t, source, "source after a failed move", want)
	wantBookmarks(t, target, "target after a failed move", map[int]string{})
	mustExec(t, source, `DROP TRIGGER broken`)

	cutMove(t, source, target, moveOf("a", "default", "work"), 3)
	if finished, err := source.FinishMoves(ctx, target, "default", "work"); err != nil || len(finished) != 1 {
		t.Fatalf("finish = %v, %v", finished, err)
	}
	wantBookmarks(t, source, "source after the finished move", want)
	wantBookmarks(t, target, "target after the finished move", map[int]string{})

	mustBookmark(t, target, 5, "a")
	mustMove(t, target, source, moveOf("a", "work", "default"))
	wantBookmarks(t, target, "the profile moved back from", map[int]string{5: "a"})
	// The tombstone that held slot 3 was reaped to make room.
	wantBookmarks(t, source, "the profile moved back to", map[int]string{})
}
