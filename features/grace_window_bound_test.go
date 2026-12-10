package features

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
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

// TestNoProcessSpawnBetweenAKillAndItsUndo pins that no scenario running with
// the short undo window spends a tmux spawn between the step that kills and
// the u that undoes it: the window is a real wall-clock bound, a spawn under
// load can outlast it, and the kill's tmux effect is asserted in a scenario
// that does not press u.
func TestNoProcessSpawnBetweenAKillAndItsUndo(t *testing.T) {
	kill := regexp.MustCompile(`sends "x"$|kills its selected session$`)
	undo := regexp.MustCompile(`presses u$`)
	spawn := regexp.MustCompile(`tmux sessions? `)
	checked := 0
	for name, steps := range shortUndoScenarios(t) {
		killedAt := -1
		for i, step := range steps {
			switch {
			case kill.MatchString(step):
				killedAt = i
			case undo.MatchString(step) && killedAt >= 0:
				checked++
				for _, between := range steps[killedAt+1 : i] {
					if spawn.MatchString(between) {
						t.Errorf("%s: tmux spawn between a kill and its u: %s", name, between)
					}
				}
				killedAt = -1
			}
		}
	}
	if checked == 0 {
		t.Fatal("found no kill followed by u in a short-undo-window scenario")
	}
}

// TestNoDatabasePollBetweenABatchKillAndItsUndo pins that the batch-undo
// scenario spends nothing between the x that kills the marked set and the u
// that undoes it but the wait for the toast arming that undo: the window is a
// real 200ms wall-clock bound, and state database polls placed there spent
// all of it on a loaded agent (EXTENDED #263, kill_delete_undo.feature:648).
func TestNoDatabasePollBetweenABatchKillAndItsUndo(t *testing.T) {
	const name = "kill_delete_undo.feature: one u undoes a whole batch x killed"
	steps, ok := shortUndoScenarios(t)[name]
	if !ok {
		t.Fatalf("no short-undo-window scenario %q", name)
	}
	kill := regexp.MustCompile(`sends "x"$`)
	undo := regexp.MustCompile(`presses u$`)
	killedAt, undoneAt := -1, -1
	for i, step := range steps {
		switch {
		case kill.MatchString(step):
			killedAt = i
		case undo.MatchString(step) && killedAt >= 0 && undoneAt < 0:
			undoneAt = i
		}
	}
	if killedAt < 0 || undoneAt < 0 {
		t.Fatalf("%s: found no x followed by u", name)
	}
	between := steps[killedAt+1 : undoneAt]
	armed := regexp.MustCompile(`screen contains "Killed 2 sessions"$`)
	if len(between) != 1 || !armed.MatchString(between[0]) {
		t.Errorf("%s: steps between x and u = %q, want only the wait for the toast that arms the undo", name, between)
	}
}

// shortUndoScenarios returns the steps of every scenario that starts its
// client with the short undo window, keyed by file and scenario name.
func shortUndoScenarios(t *testing.T) map[string][]string {
	t.Helper()
	paths, err := filepath.Glob("*.feature")
	if err != nil {
		t.Fatal(err)
	}
	scenarios := map[string][]string{}
	for _, path := range paths {
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		name := ""
		for _, line := range strings.Split(string(source), "\n") {
			line = strings.TrimSpace(line)
			if title, ok := strings.CutPrefix(line, "Scenario:"); ok {
				name = path + ": " + strings.TrimSpace(title)
				scenarios[name] = nil
				continue
			}
			if name != "" && line != "" && !strings.HasPrefix(line, "#") {
				scenarios[name] = append(scenarios[name], line)
			}
		}
	}
	for name, steps := range scenarios {
		if !slices.ContainsFunc(steps, func(step string) bool { return strings.HasSuffix(step, "is started with a short undo window") }) {
			delete(scenarios, name)
		}
	}
	return scenarios
}
