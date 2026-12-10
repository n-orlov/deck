package features

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/cucumber/godog"
)

// replayLeakRun is one nested godog run of a real replay scenario through the
// formatters CI uses (pretty into the feature log, JUnit, Allure), with every
// prompt value the harness minted for it.
type replayLeakRun struct {
	status  int
	pretty  string
	outputs map[string]string // formatter file (relative) -> content
	values  []string
}

// runReplayFeatureThroughCIFormatters runs feature (a replay scenario's text)
// in-process with the Format string DECK_GODOG_JUNIT and DECK_GODOG_ALLURE
// make godogFormat build, as ci/suite.sh sets them.
func runReplayFeatureThroughCIFormatters(t *testing.T, name, feature string) replayLeakRun {
	t.Helper()
	out := t.TempDir()
	t.Setenv("DECK_GODOG_JUNIT", filepath.Join(out, "junit.xml"))
	t.Setenv(allureDirEnv, filepath.Join(out, "allure-results"))
	var (
		mu     sync.Mutex
		values []string
	)
	promptResolved = func(value string) {
		mu.Lock()
		defer mu.Unlock()
		values = append(values, value)
	}
	t.Cleanup(func() { promptResolved = nil })
	var pretty bytes.Buffer
	suite := godog.TestSuite{
		ScenarioInitializer: initializeScenario,
		Options: &godog.Options{
			Format:          godogFormat(),
			FeatureContents: []godog.Feature{{Name: name, Contents: []byte(feature)}},
			Strict:          true,
			Output:          &pretty,
		},
	}
	run := replayLeakRun{status: suite.Run(), pretty: pretty.String(), outputs: map[string]string{}}
	scope := openResultsRoot(t, out)
	err := fs.WalkDir(scope.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := scope.ReadFile(path)
		if err != nil {
			return err
		}
		run.outputs[path] = string(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	run.values = append(run.values, values...)
	mu.Unlock()
	return run
}

// leaks names, without quoting any value, each place a minted prompt value or
// the marker prefix every value starts with shows up.
func (r replayLeakRun) leaks() []string {
	var found []string
	check := func(where, text string) {
		if strings.Contains(text, syntheticPromptPrefix) {
			found = append(found, where+" holds the synthetic prompt marker")
		}
		for i, value := range r.values {
			if strings.Contains(text, value) {
				found = append(found, where+" holds minted prompt value #"+strconv.Itoa(i))
			}
		}
	}
	check("the pretty feature log", r.pretty)
	for name, content := range r.outputs {
		check("formatter output "+name, content)
	}
	return found
}

func readFeatureFile(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// A passing and a deliberately failing S10 run both go through the CI
// formatters, and neither the feature log, the JUnit result nor any Allure
// result holds a prompt the pane rendered: the scenario file names only
// aliases, and the harness resolves them. A second scenario (same_directory)
// is held to the same rule. Each run must also have really sent its prompts
// (three for S10, two for same_directory) and the failing one must really have
// failed on the replay, so the scan cannot pass vacuously.
func TestReplayScenariosDiscloseNoPromptToTheCIFormatters(t *testing.T) {
	durable := readFeatureFile(t, "durable_identity.feature")
	const replayStep = `And session "beta" replays its own last message, not session "alpha"'s`
	if !strings.Contains(durable, replayStep) {
		t.Fatal("durable_identity.feature no longer holds the replay assertion this test breaks")
	}
	// gamma's last turn is noted, but gamma is never resumed: no receipt exists
	// for a resume of it, so the replay assertion must time out on the receipt.
	const noteStep = `the last turns sessions "beta" and "alpha" saved before the resume are noted`
	if !strings.Contains(durable, noteStep) {
		t.Fatal("durable_identity.feature no longer holds the noting step this test changes")
	}
	failing := strings.Replace(durable, replayStep, `And session "gamma" replays its own last message, not session "alpha"'s`, 1)
	failing = strings.Replace(failing, noteStep, `the last turns sessions "gamma" and "alpha" saved before the resume are noted`, 1)

	// After beta's resume, deck client B's screen is asked for text it never
	// shows, so the wait fails with a frame dump while beta's preview renders
	// the replayed turn.
	failingFrame := strings.Replace(durable, replayStep, `And deck client "B" screen contains "text-no-screen-ever-shows"`, 1)

	for _, tc := range []struct {
		name, feature string
		wantFail      bool
		failsWith     string
		prompts       int
	}{
		{"passing durable_identity", durable, false, "", 3},
		// The replay assertion is asked about a session that never resumed.
		{"failing durable_identity replay", failing, true, "names no launch generation", 3},
		// A step after the resume fails with the deck screen, whose preview
		// renders the resumed conversation's replay, quoted in its message.
		{"failing durable_identity frame", failingFrame, true, "timed out waiting for frame", 3},
		{"passing same_directory", readFeatureFile(t, "same_directory.feature"), false, "", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := runReplayFeatureThroughCIFormatters(t, strings.ReplaceAll(tc.name, " ", "_")+".feature", tc.feature)
			if (run.status != 0) != tc.wantFail {
				t.Fatalf("exit status %d, failure expected: %v\n%s", run.status, tc.wantFail, run.pretty)
			}
			if len(run.values) != tc.prompts {
				t.Fatalf("the harness minted %d prompt values, want %d", len(run.values), tc.prompts)
			}
			if tc.wantFail && !strings.Contains(run.pretty, tc.failsWith) {
				t.Fatalf("the failing run did not fail on its expected step")
			}
			// The surviving deck client's screen and raw stream, which hold the
			// pane's rendered prompt, are what a failed scenario's teardown quotes.
			if tc.wantFail && !strings.Contains(run.pretty, "surviving deck client") {
				t.Fatalf("the failing run's teardown quoted no surviving client, so it proves nothing about screen text")
			}
			if !strings.Contains(run.pretty, `first prompt alias "`) || len(run.outputs) < 2 {
				t.Fatalf("the formatters did not report the scenario's steps (%d files)", len(run.outputs))
			}
			for _, leak := range run.leaks() {
				t.Error(leak)
			}
		})
	}
}

// The scan above fails when a formatter does carry a prompt: the check is a
// real one, not a pass-through.
func TestReplayLeakScanFindsAPromptInAnyFormatterOutput(t *testing.T) {
	value := syntheticPromptPrefix + "0123456789ab"
	for name, run := range map[string]replayLeakRun{
		"the pretty log": {pretty: "When x " + value + " y", values: []string{value}},
		"an allure file": {outputs: map[string]string{"a-result.json": `{"name":"` + value + `"}`}, values: []string{value}},
		"by prefix only": {outputs: map[string]string{"junit.xml": "<x>" + syntheticPromptPrefix + "ffff</x>"}},
	} {
		if len(run.leaks()) == 0 {
			t.Errorf("%s: a prompt in the output was not found", name)
		}
	}
	if got := (replayLeakRun{pretty: "clean", values: []string{value}}).leaks(); len(got) != 0 {
		t.Errorf("clean output reported: %v", got)
	}
}

// Aliases resolve to distinct values per alias and per scenario, the same
// value every time within a scenario, and a diagnostic quoting a command line
// or deck's output holds none of them; a never-contain check on an alias no
// step sent fails rather than searching for nothing.
func TestPromptAliasesResolveInTheHarnessAndAreWithheldFromDiagnostics(t *testing.T) {
	a, b := &ScenarioHarness{Home: "/tmp/one"}, &ScenarioHarness{Home: "/tmp/two"}
	alpha, beta := a.promptValue("alpha"), a.promptValue("beta")
	if alpha == beta || alpha != a.promptValue("alpha") || alpha == b.promptValue("alpha") {
		t.Fatalf("alias values are not stable per alias and distinct per alias and scenario")
	}
	if !strings.HasPrefix(alpha, syntheticPromptPrefix) {
		t.Fatalf("alias value lacks the marker prefix")
	}
	got := a.withholdPrompts("deck [-ctl new -- " + alpha + "] stderr " + beta + " twice " + alpha)
	if strings.Contains(got, alpha) || strings.Contains(got, beta) || !strings.Contains(got, "bytes withheld") {
		t.Fatalf("withholdPrompts kept a prompt: %q", got)
	}
	if err := ctlStateAndAuditLackPromptAlias(context.WithValue(context.Background(), scenarioHarnessKey{}, a), "never-sent"); err == nil {
		t.Fatal("a never-contain check on an alias that was never sent passed")
	}
}
