package features

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/cucumber/godog"
)

// A shell session's durable row is "starting" from the moment its create
// returns until the first reconcile pass promotes it to "running" from "tmux"
// (promoteLiveShell). The lost-attach scenario in
// interactive_force_attach.feature asserts that row's exact attention fields
// ("running" from "tmux", seen, notify_epoch=0, 0 attached events), and it
// used to sample it once, the instant the second client's list showed the row:
// on a slow host that sample landed before the promotion and read "starting".
//
// This test takes the scenario's own state-database steps, in the scenario's
// own order, from the feature file and replays them against a database whose
// row is "starting" and only becomes "running" a moment after the replay
// starts. The scenario passes only if its first sample of that row waits for
// the promotion; with the wait step removed from the feature the first
// assertion reads "starting" and this test fails deterministically.
func TestLostAttachScenarioWaitsForTheShellRowToBePromotedBeforeSampling(t *testing.T) {
	const scenarioTitle = "Scenario: the lost-attach dialog swallows j, dd and x"
	const promotionDelay = 300 * time.Millisecond

	feature, err := os.ReadFile("interactive_force_attach.feature")
	if err != nil {
		t.Fatal(err)
	}
	dbStep := regexp.MustCompile(`^\s*(Given|When|Then|And)\s+(the state database session "swallowed" .*)$`)
	var steps []string
	inScenario := false
	scanner := bufio.NewScanner(bytes.NewReader(feature))
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "Scenario:") {
			inScenario = trimmed == scenarioTitle
			continue
		}
		if !inScenario {
			continue
		}
		if m := dbStep.FindStringSubmatch(line); m != nil {
			steps = append(steps, m[2])
		}
	}
	if len(steps) < 2 {
		t.Fatalf("found %d state-database steps for %q in interactive_force_attach.feature; want the scenario's samples", len(steps), scenarioTitle)
	}
	var replay strings.Builder
	replay.WriteString("Feature: lost-attach shell row replay\n\n  Scenario: replay\n")
	for i, step := range steps {
		keyword := "And"
		if i == 0 {
			keyword = "Given"
		}
		replay.WriteString("    " + keyword + " " + step + "\n")
	}

	home := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, statement := range []string{
		`CREATE TABLE sessions (id TEXT PRIMARY KEY, name TEXT, status TEXT, status_source TEXT, status_reason TEXT, status_at INTEGER, seen_status_at INTEGER, notify_epoch INTEGER)`,
		`CREATE TABLE events (session_id TEXT, kind TEXT)`,
		`INSERT INTO sessions VALUES ('s1', 'swallowed', 'starting', 'tmux', NULL, 10, 10, 0)`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	promoted := time.AfterFunc(promotionDelay, func() {
		_, _ = db.Exec(`UPDATE sessions SET status = 'running', status_at = 20, seen_status_at = 20 WHERE id = 's1'`)
	})
	defer promoted.Stop()

	harness := &ScenarioHarness{Home: home}
	suite := godog.TestSuite{
		ScenarioInitializer: func(sc *godog.ScenarioContext) {
			sc.Before(func(ctx context.Context, _ *godog.Scenario) (context.Context, error) {
				return context.WithValue(ctx, scenarioHarnessKey{}, harness), nil
			})
			registerBlackBoxAssertionSteps(sc)
			registerProbeStatusSteps(sc)
		},
		Options: &godog.Options{
			Format:          "pretty",
			FeatureContents: []godog.Feature{{Name: "lost_attach_replay.feature", Contents: []byte(replay.String())}},
			Strict:          true,
			TestingT:        t,
		},
	}
	if suite.Run() != 0 {
		t.Fatalf("the scenario's state-database steps failed against a shell row that is promoted %s after the replay starts; its first sample must wait for the promotion", promotionDelay)
	}
}
