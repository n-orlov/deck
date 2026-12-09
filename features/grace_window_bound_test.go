package features

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
)

// scenarioWindowMS is the live undo and delete grace window every scenario
// starts its client with. The window is a real wall-clock bound the scenarios
// race, so a scenario that needs more room is stabilised by making its own
// observations cheaper, never by lengthening the window.
const scenarioWindowMS = 200

// TestScenarioClientsKeepTheShortUndoAndDeleteWindows pins every place a
// scenario sets DECK_UNDO_MS or DECK_DELETE_GRACE_MS to scenarioWindowMS, and
// that no .feature file asks for a window length of its own.
func TestScenarioClientsKeepTheShortUndoAndDeleteWindows(t *testing.T) {
	setting := regexp.MustCompile(`DECK_(?:UNDO|DELETE_GRACE)_MS=(\S*?)["),\s]`)
	parametrised := regexp.MustCompile(`\d+ milliseconds? (?:undo|delete grace) window`)

	goFiles, err := filepath.Glob("*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, path := range goFiles {
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range setting.FindAllSubmatch(source, -1) {
			if string(match[1]) == "%d" {
				t.Errorf("%s builds a window length from a variable: %s", path, match[0])
				continue
			}
			ms, err := strconv.Atoi(string(match[1]))
			if err != nil {
				continue // a documentation mention, not an assignment
			}
			checked++
			if ms != scenarioWindowMS {
				t.Errorf("%s sets %s; scenario windows are %dms", path, match[0], scenarioWindowMS)
			}
		}
	}
	if checked == 0 {
		t.Fatal("found no DECK_UNDO_MS/DECK_DELETE_GRACE_MS assignment to check")
	}

	features, err := filepath.Glob("*.feature")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range features {
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if loc := parametrised.Find(source); loc != nil {
			t.Errorf("%s starts a client with %q; scenarios use the short windows only", path, loc)
		}
	}
}

// TestObservedDatabaseFollowsTheStateFile pins observedDatabase's contract:
// one connection is reused while the state database file is the same, and it
// is replaced by a connection to the new file when a scenario swaps
// state.db, so a long-lived observer never reads an unlinked database.
func TestObservedDatabaseFollowsTheStateFile(t *testing.T) {
	h := &ScenarioHarness{Home: t.TempDir()}
	t.Cleanup(func() {
		if h.observer != nil {
			_ = h.observer.db.Close()
		}
	})
	seed := func(marker string) {
		t.Helper()
		db, err := openObservedDatabase(h)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		for _, stmt := range []string{
			`CREATE TABLE IF NOT EXISTS marker (value TEXT)`,
			`DELETE FROM marker`,
			`INSERT INTO marker VALUES ('` + marker + `')`,
		} {
			if _, err := db.Exec(stmt); err != nil {
				t.Fatal(err)
			}
		}
	}
	read := func() string {
		t.Helper()
		db, err := h.observedDatabase()
		if err != nil {
			t.Fatal(err)
		}
		var value string
		if err := db.QueryRow(`SELECT value FROM marker`).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}

	seed("first")
	first, err := h.observedDatabase()
	if err != nil {
		t.Fatal(err)
	}
	if again, err := h.observedDatabase(); err != nil || again != first {
		t.Fatalf("second call = %p, %v; want the same connection %p", again, err, first)
	}
	if got := read(); got != "first" {
		t.Fatalf("observer read %q, want %q", got, "first")
	}

	// A swap installs a new file at the same path: the old inode is unlinked.
	state := filepath.Join(h.Home, "state.db")
	if err := os.Remove(state); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		_ = os.Remove(state + suffix)
	}
	seed("second")
	if got := read(); got != "second" {
		t.Fatalf("observer read %q after state.db was replaced, want %q", got, "second")
	}
}
