package store

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// thinNow is the fixed "current time" of the thinning tests, in UnixMilli.
const thinNow int64 = 1_700_000_000_000

// thinOld is a moment well over a day before thinNow.
const thinOld = thinNow - 72*int64(time.Hour/time.Millisecond)

func openThinStore(t *testing.T) *Store {
	t.Helper()
	home := t.TempDir()
	db, err := OpenPath(home, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, id := range []string{"row", "other"} {
		if _, err := db.CreateSession(context.Background(), CreateSessionInput{
			ID: id, Name: id, CWD: "/work", Agent: "claude", CapturedPath: "/bin",
			Status: "running", StatusSource: "hook", StatusAt: 1000, CreatedAt: 1000,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.db.Exec(`DELETE FROM events`); err != nil {
		t.Fatal(err)
	}
	return db
}

// addEvent appends one event and returns its id.
func addEvent(t *testing.T, db *Store, session string, at int64, kind, reason string) int64 {
	t.Helper()
	result, err := db.db.Exec(`INSERT INTO events (session_id, at, kind, reason, payload) VALUES (?, ?, ?, ?, '')`,
		session, at, kind, reason)
	if err != nil {
		t.Fatal(err)
	}
	seq, err := result.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	return seq
}

// addRun appends count events of one kind and reason in one statement, one
// millisecond apart from at.
func addRun(t *testing.T, db *Store, session string, at int64, count int, kind, reason string) {
	t.Helper()
	if _, err := db.db.Exec(`WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i + 1 < ?)
		INSERT INTO events (session_id, at, kind, reason, payload) SELECT ?, ? + i, ?, ?, '' FROM n`,
		count, session, at, kind, reason); err != nil {
		t.Fatal(err)
	}
}

func eventIDs(t *testing.T, db *Store) []int64 {
	t.Helper()
	rows, err := db.db.Query(`SELECT seq FROM events ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer closeRows(rows)
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return ids
}

func thin(t *testing.T, db *Store, now int64) {
	t.Helper()
	ran, err := db.ThinProbeEvents(context.Background(), now)
	if err != nil || !ran {
		t.Fatalf("ThinProbeEvents(%d) = %v, %v; want the pass to run", now, ran, err)
	}
}

// seedRun appends the events described by spec to session "row", one
// millisecond apart from thinOld, and returns their ids. A word is
// "kind/reason".
func seedRun(t *testing.T, db *Store, spec string) []int64 {
	t.Helper()
	var ids []int64
	for i, word := range strings.Fields(spec) {
		kind, reason, _ := strings.Cut(word, "/")
		ids = append(ids, addEvent(t, db, "row", thinOld+int64(i), kind, reason))
	}
	return ids
}

// picked returns the ids at the given 1-based positions.
func picked(ids []int64, positions ...int) []int64 {
	var want []int64
	for _, p := range positions {
		want = append(want, ids[p-1])
	}
	return want
}

// TestThinProbeEventsLeavesExactlyTheseEvents is R517's "which rows go": each
// fixture names every event id left, and a second thinning leaves the same.
func TestThinProbeEventsLeavesExactlyTheseEvents(t *testing.T) {
	const a = "probe.running/working "
	day := int64(24 * time.Hour / time.Millisecond)
	for _, fixture := range []struct {
		name string
		seed func(t *testing.T, db *Store) []int64
	}{
		{"fifty old equal events keep the first and the last", func(t *testing.T, db *Store) []int64 {
			ids := seedRun(t, db, strings.Repeat(a, 50))
			return picked(ids, 1, 50)
		}},
		{"a different reason in between", func(t *testing.T, db *Store) []int64 {
			ids := seedRun(t, db, a+a+a+"probe.running/other "+a+a+a)
			return picked(ids, 1, 3, 4, 5, 7)
		}},
		{"another event in between", func(t *testing.T, db *Store) []int64 {
			ids := seedRun(t, db, a+a+a+"stop/working "+a+a+a+"probe.waiting/working "+a+a+a)
			return picked(ids, 1, 3, 4, 5, 7, 8, 9, 11)
		}},
		{"an event-hook result", func(t *testing.T, db *Store) []int64 {
			ids := seedRun(t, db, strings.Repeat(a, 5))
			if err := db.RecordEventHookResult(context.Background(), ids[2], EventHookResult{Kind: "waiting"}); err != nil {
				t.Fatal(err)
			}
			return picked(ids, 1, 3, 5)
		}},
		{"events less than one day old", func(t *testing.T, db *Store) []int64 {
			var ids []int64
			// Two older than a day, then one exactly a day old and three younger.
			for _, at := range []int64{thinOld, thinOld + 1, thinNow - day, thinNow - day + 1, thinNow - 2000, thinNow - 1000} {
				ids = append(ids, addEvent(t, db, "row", at, "probe.running", "working"))
			}
			return picked(ids, 1, 3, 4, 5, 6)
		}},
		{"another session's events are not in between", func(t *testing.T, db *Store) []int64 {
			var mine, theirs []int64
			for i := int64(0); i < 4; i++ {
				mine = append(mine, addEvent(t, db, "row", thinOld+2*i, "probe.running", "working"))
				theirs = append(theirs, addEvent(t, db, "other", thinOld+2*i+1, "probe.waiting", "asks"))
			}
			return []int64{mine[0], theirs[0], mine[3], theirs[3]}
		}},
		{"moment order, not insertion order", func(t *testing.T, db *Store) []int64 {
			var ids []int64
			// The last insert is dated between the second and the third.
			for _, at := range []int64{thinOld, thinOld + 10, thinOld + 30, thinOld + 40} {
				ids = append(ids, addEvent(t, db, "row", at, "probe.running", "working"))
			}
			late := addEvent(t, db, "row", thinOld+20, "stop", "")
			return append(picked(ids, 1, 2, 3, 4), late)
		}},
		{"one millisecond orders by insertion", func(t *testing.T, db *Store) []int64 {
			var ids []int64
			for _, kind := range []string{"probe.running", "probe.running", "probe.running", "stop", "probe.running"} {
				ids = append(ids, addEvent(t, db, "row", thinOld, kind, "working"))
			}
			return picked(ids, 1, 3, 4, 5)
		}},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			db := openThinStore(t)
			want := fixture.seed(t, db)
			thin(t, db, thinNow)
			if got := eventIDs(t, db); !slices.Equal(got, want) {
				t.Fatalf("events left = %v, want %v", got, want)
			}
			// The same moment again, so no event has aged in between.
			if _, err := db.db.Exec(`DELETE FROM ui_state WHERE key = ?`, probeThinLastRunKey); err != nil {
				t.Fatal(err)
			}
			thin(t, db, thinNow)
			if got := eventIDs(t, db); !slices.Equal(got, want) {
				t.Fatalf("events left after a second thinning = %v, want %v", got, want)
			}
		})
	}
}

func cursorValue(t *testing.T, db *Store) string {
	t.Helper()
	value, err := db.getUIState(context.Background(), probeThinCursorKey, "")
	if err != nil {
		t.Fatal(err)
	}
	return value
}

// TestThinProbeStepStaysWithinOneBatch holds one step to its row bound, and
// shows the stored cursor paging through events that share one millisecond (a
// frozen clock) without skipping or repeating any.
func TestThinProbeStepStaysWithinOneBatch(t *testing.T) {
	db := openThinStore(t)
	const total = 2*eventRetentionBatchRows + 200
	for i := 0; i < total; i++ {
		addEvent(t, db, "row", thinOld, "probe.running", "working")
	}
	all := eventIDs(t, db)
	for step, want := range []struct {
		left   int
		end    bool
		cursor string
	}{
		// The first event of the run is in the first window and stays.
		{total - eventRetentionBatchRows + 1, false, fmt.Sprintf("%d:%d", thinOld, all[eventRetentionBatchRows-1])},
		{total - 2*eventRetentionBatchRows + 1, false, fmt.Sprintf("%d:%d", thinOld, all[2*eventRetentionBatchRows-1])},
		{2, true, fmt.Sprintf("%d:%d", oldestMoment.at, oldestMoment.seq)},
	} {
		end, err := db.thinProbeStep(context.Background(), thinNow)
		if err != nil {
			t.Fatal(err)
		}
		if got := len(eventIDs(t, db)); got != want.left || end != want.end || cursorValue(t, db) != want.cursor {
			t.Fatalf("step %d: left %d end %v cursor %q, want %d %v %q",
				step+1, got, end, cursorValue(t, db), want.left, want.end, want.cursor)
		}
	}
}

// TestThinProbeQueriesUseAnIndex inspects the plan of every statement of a
// step: each access to events is a search of an existing index or of the row
// id, never a scan.
func TestThinProbeQueriesUseAnIndex(t *testing.T) {
	db := openThinStore(t)
	for name, query := range map[string]string{
		"same millisecond": probeThinSameMomentQuery,
		"later":            probeThinLaterQuery,
		"delete":           probeThinDeleteQuery(eventRetentionBatchRows),
	} {
		args := make([]any, strings.Count(query, "?"))
		for i := range args {
			args[i] = i
		}
		rows, err := db.db.Query("EXPLAIN QUERY PLAN "+query, args...)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		searches := 0
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(detail, "SCAN") {
				t.Errorf("%s: full scan: %q", name, detail)
			}
			if !strings.HasPrefix(detail, "SEARCH") {
				continue
			}
			searches++
			if !strings.Contains(detail, "INDEX events_at (at") &&
				!strings.Contains(detail, "INDEX events_session_at (session_id=? AND at") &&
				!strings.Contains(detail, "INTEGER PRIMARY KEY (rowid=?)") {
				t.Errorf("%s: unbounded search: %q", name, detail)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		closeRows(rows)
		if searches == 0 {
			t.Errorf("%s: the plan names no search", name)
		}
	}
}

// secondClient opens the same database as db again.
func secondClient(t *testing.T, db *Store) *Store {
	t.Helper()
	other, err := OpenPath(filepath.Dir(db.path), db.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Close() })
	return other
}

// onePassRows is how many events one pass examines at most.
const onePassRows = eventRetentionBatchRows * eventRetentionMaxBatches

// TestProbeThinPassesClearABacklogInTurn: a backlog of redundant events
// larger than one pass is cleared by the passes after it, each, here by two
// clients in turn, going on where the last stopped. The passes are two steps
// long here; the full-size bound is the test below.
func TestProbeThinPassesClearABacklogInTurn(t *testing.T) {
	db := openThinStore(t)
	const steps = 2
	const perPass = steps * eventRetentionBatchRows
	const backlog = 2*perPass + 300
	addRun(t, db, "row", thinOld, backlog, "probe.running", "working")

	clients := []*Store{db, secondClient(t, db)}
	// Each pass deletes its window; the run's first and last events stay.
	for pass, want := range []int{backlog - perPass + 1, backlog - 2*perPass + 1, 2} {
		if err := clients[pass%2].runProbeThinSteps(context.Background(), thinNow, steps); err != nil {
			t.Fatal(err)
		}
		if got := len(eventIDs(t, db)); got != want {
			t.Fatalf("after pass %d, %d events are left, want %d", pass+1, got, want)
		}
	}
}

// TestThinProbeEventsReachesABacklogBehindRowsThatStay: a pass examines at most
// eventRetentionBatchRows * eventRetentionMaxBatches events, and rows that stay
// do not hold the next pass back, however many there are.
func TestThinProbeEventsReachesABacklogBehindRowsThatStay(t *testing.T) {
	db := openThinStore(t)
	addRun(t, db, "row", thinOld, onePassRows, "stop", "")
	addRun(t, db, "other", thinOld+onePassRows, 1000, "probe.running", "working")

	thin(t, db, thinNow)
	if got, want := len(eventIDs(t, db)), onePassRows+1000; got != want {
		t.Fatalf("after one pass %d events are left, want all %d", got, want)
	}
	thin(t, secondClient(t, db), thinNow+probeThinMinInterval.Milliseconds())
	if got, want := len(eventIDs(t, db)), onePassRows+2; got != want {
		t.Fatalf("after two passes %d events are left, want %d", got, want)
	}
}

// TestThinProbeEventsStartsAgainAfterTheEnd: once the cursor has reached the
// end, a row behind it that has become redundant since it was visited is
// deleted by a later pass, whether it was too young or a differing event next
// to it has gone.
func TestThinProbeEventsStartsAgainAfterTheEnd(t *testing.T) {
	db := openThinStore(t)
	// A differing event between two pairs of the old run.
	ids := seedRun(t, db, "probe.running/w probe.running/w probe.running/w stop/ probe.running/w probe.running/w")
	// Three events younger than a day, in another session's run.
	var young []int64
	for i := int64(0); i < 3; i++ {
		young = append(young, addEvent(t, db, "other", thinNow-int64(time.Hour/time.Millisecond)+i, "probe.running", "w"))
	}
	thin(t, db, thinNow)
	want := append(picked(ids, 1, 3, 4, 5, 6), young...)
	if got := eventIDs(t, db); !slices.Equal(got, want) {
		t.Fatalf("events left = %v, want %v", got, want)
	}

	if _, err := db.db.Exec(`DELETE FROM events WHERE seq = ?`, ids[3]); err != nil {
		t.Fatal(err)
	}
	thin(t, db, thinNow+probeThinMinAge.Milliseconds())
	want = append(picked(ids, 1, 6), young[0], young[2])
	if got := eventIDs(t, db); !slices.Equal(got, want) {
		t.Fatalf("events left by a later pass = %v, want %v", got, want)
	}
}

// TestThinProbeEventsIsClaimedOnceAnHour: the claim is per hour, on its own
// key, whatever the retention pass has done.
func TestThinProbeEventsIsClaimedOnceAnHour(t *testing.T) {
	db := openThinStore(t)
	ctx := context.Background()
	if err := db.EnforceEventRetention(ctx, 30, thinNow); err != nil {
		t.Fatal(err)
	}
	thin(t, db, thinNow)
	seedRun(t, db, strings.Repeat("probe.running/w ", 3))
	hour := probeThinMinInterval.Milliseconds()
	ran, err := secondClient(t, db).ThinProbeEvents(ctx, thinNow+hour-1)
	if err != nil || ran || len(eventIDs(t, db)) != 3 {
		t.Fatalf("within the hour: ran %v, %v, %d events; want no pass", ran, err, len(eventIDs(t, db)))
	}
	thin(t, db, thinNow+hour)
	if got := len(eventIDs(t, db)); got != 2 {
		t.Fatalf("after the hour %d events are left, want 2", got)
	}
}

// TestThinProbeEventsTwoClientsDueTogetherRunOnePass releases two clients at
// once, hour after hour: each time exactly one claims the pass.
func TestThinProbeEventsTwoClientsDueTogetherRunOnePass(t *testing.T) {
	db := openThinStore(t)
	clients := []*Store{db, secondClient(t, db)}
	for round := int64(0); round < 20; round++ {
		now := thinNow + round*probeThinMinInterval.Milliseconds()
		start := make(chan struct{})
		ran := make([]bool, len(clients))
		errs := make([]error, len(clients))
		var wg sync.WaitGroup
		for i, client := range clients {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				ran[i], errs[i] = client.ThinProbeEvents(context.Background(), now)
			}()
		}
		close(start)
		wg.Wait()
		if errs[0] != nil || errs[1] != nil || ran[0] == ran[1] {
			t.Fatalf("round %d: ran %v, errors %v; want exactly one pass", round, ran, errs)
		}
	}
}

// TestThinProbeEventsReportsFailures covers the refusals: no timestamp, a
// closed store, and a step whose database refuses the delete or the cursor.
func TestThinProbeEventsReportsFailures(t *testing.T) {
	ctx := context.Background()
	db := openThinStore(t)
	if _, err := db.ThinProbeEvents(ctx, 0); err == nil {
		t.Fatal("no timestamp: want an error")
	}
	seedRun(t, db, strings.Repeat("probe.running/w ", 3))
	for name, trigger := range map[string]string{
		"delete": `CREATE TRIGGER refuse BEFORE DELETE ON events BEGIN SELECT RAISE(ABORT, 'refused'); END`,
		"cursor": `CREATE TRIGGER refuse BEFORE INSERT ON ui_state WHEN NEW.key = 'probe_thin_cursor'
			BEGIN SELECT RAISE(ABORT, 'refused'); END`,
	} {
		if _, err := db.db.Exec(`DELETE FROM ui_state`); err != nil {
			t.Fatal(err)
		}
		if _, err := db.db.Exec(trigger); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ThinProbeEvents(ctx, thinNow); err == nil || !strings.Contains(err.Error(), "refused") {
			t.Fatalf("%s: err = %v, want the refusal", name, err)
		}
		if got := len(eventIDs(t, db)); got != 3 {
			t.Fatalf("%s: a failed step left %d events, want all 3", name, got)
		}
		if _, err := db.db.Exec(`DROP TRIGGER refuse`); err != nil {
			t.Fatal(err)
		}
	}
	if got := parseEventMoment("12:x"); got != oldestMoment {
		t.Fatalf("unreadable cursor = %+v, want the oldest moment", got)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ThinProbeEvents(ctx, thinNow); err == nil {
		t.Fatal("closed store: want an error")
	}
}
