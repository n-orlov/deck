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
	"time"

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
	// secrets are the secret turns the injection steps saved as a
	// session's latest turn: pane text no first-prompt withholding covers.
	secrets []string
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
	var secrets []string
	paneSecretMinted = func(value string) {
		mu.Lock()
		defer mu.Unlock()
		secrets = append(secrets, value)
	}
	t.Cleanup(func() { promptResolved, paneSecretMinted = nil, nil })
	var pretty bytes.Buffer
	suite := godog.TestSuite{
		ScenarioInitializer: func(sc *godog.ScenarioContext) {
			initializeScenario(sc)
			registerAuditInjectionSteps(sc)
			registerPaneSecretSteps(sc)
			shortenTheWaitForTextNoScreenShows(sc)
		},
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
	run.secrets = append(run.secrets, secrets...)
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
		if strings.Contains(text, paneSecretPrefix) {
			found = append(found, where+" holds the secret turn marker")
		}
		for i, value := range r.secrets {
			if strings.Contains(text, value) {
				found = append(found, where+" holds saved secret turn #"+strconv.Itoa(i))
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

// textNoScreenShows is the text the failing-frame variants ask a screen for.
const textNoScreenShows = "text-no-screen-ever-shows"

// shortenTheWaitForTextNoScreenShows shortens the shared wait limit for the one
// step that is meant to time out, and puts it back after it.
func shortenTheWaitForTextNoScreenShows(sc *godog.ScenarioContext) {
	limit := defaultWaitDeadline
	sc.StepContext().Before(func(ctx context.Context, step *godog.Step) (context.Context, error) {
		if strings.Contains(step.Text, textNoScreenShows) {
			defaultWaitDeadline = 5 * time.Second
		}
		return ctx, nil
	})
	sc.StepContext().After(func(ctx context.Context, _ *godog.Step, _ godog.StepResultStatus, _ error) (context.Context, error) {
		defaultWaitDeadline = limit
		return ctx, nil
	})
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
	failingFrame := strings.Replace(durable, replayStep, `And deck client "B" screen contains "`+textNoScreenShows+`"`, 1)

	// Audit content that holds a prompt, put where a step after the resume
	// reads it, so that step's failure message is built from it.
	inject := func(feature, before, injected string) string {
		if !strings.Contains(feature, before) {
			t.Fatalf("the feature no longer holds %q", before)
		}
		return strings.Replace(feature, before, "And "+injected+"\n    "+before, 1)
	}
	const (
		noContinueStep = `And the audit log's most recent launch argv for session "beta" does not contain "--continue"`
		resumeStep     = `And the audit log's most recent launch argv for session "beta" contains "--resume"`
		ownIDStep      = `And the audit log's most recent launch argv for session "beta" contains session "beta"'s conversation id`
		absenceStep    = `And the state database and the audit log never contain any of the 3 first prompts this scenario sent`
		sameAbsence    = `And the state database and the audit log never contain any of the 2 first prompts this scenario sent`
	)
	sameDirectory := readFeatureFile(t, "same_directory.feature")

	// beta's latest turn before its resume is a secret saved by the
	// injection step, not a first prompt, so only withholding pane text
	// itself keeps it out. beta's resume replays it into the pane, deck's
	// preview renders it, and a step checks it really did, before each
	// variant fails while deck client B is still running, so the teardown
	// kills B too.
	const (
		bStatusStep = `And the state database contains session "gamma" with status "stopped"
    # The history beta's resume must replay, read before the resume starts.`
		resumePress = `When deck client "B" presses r on session "beta"`
		exitB       = `When deck client "B" exits cleanly`
	)
	secretTurn := func(failure string) string {
		if !strings.Contains(durable, bStatusStep) || !strings.Contains(durable, resumePress) || !strings.Contains(durable, exitB) {
			t.Fatal("durable_identity.feature no longer holds the steps the secret-turn variants change")
		}
		feature := strings.Replace(durable, bStatusStep, `And the state database contains session "gamma" with status "stopped"
    And session "beta" saves a secret turn as its latest
    # The history beta's resume must replay, read before the resume starts.`, 1)
		feature = strings.Replace(feature, resumePress, resumePress+`
    And deck client "B" has rendered session "beta"'s secret turn`, 1)
		if failure == "" {
			return feature
		}
		return strings.Replace(feature, exitB, failure+"\n    "+exitB, 1)
	}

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
		{"passing same_directory", sameDirectory, false, "", 2},
		// beta's latest launch line holds --continue and beta's own prompt:
		// the argv assertion quotes that argv.
		{"failing durable_identity continue argv", inject(durable, noContinueStep, `the audit log gains a launch line for session "beta" with argv "claude --continue" and the first prompt of alias "beta"`), true, "unexpectedly contains", 3},
		// gamma is never resumed, yet its prompt in the audit log still fails
		// the absence check, which names the alias and not the prompt.
		{"failing durable_identity gamma absence", inject(durable, absenceStep, `the audit log gains a line holding the first prompt of alias "gamma"`), true, `first prompt of alias "gamma"`, 3},
		// The latest launch line lacks --resume and carries alpha's prompt.
		{"failing durable_identity resume argv", inject(durable, resumeStep, `the audit log gains a launch line for session "beta" with argv "claude" and the first prompt of alias "alpha"`), true, `does not contain "--resume"`, 3},
		// The latest launch line resumes with no id of beta's and carries
		// gamma's prompt.
		{"failing durable_identity own id argv", inject(durable, ownIDStep, `the audit log gains a launch line for session "beta" with argv "claude --resume" and the first prompt of alias "gamma"`), true, "own conversation id", 3},
		// same_directory's second session is covered by its absence check too.
		{"failing same_directory two absence", inject(sameDirectory, sameAbsence, `the audit log gains a line holding the first prompt of alias "two"`), true, `first prompt of alias "two"`, 2},
		// The secret turn is replayed and judged like any saved turn.
		{"passing durable_identity secret turn", secretTurn(""), false, "", 3},
		// A neutral failure just before B's clean exit: only the teardown,
		// which kills the still-running B, quotes its screen.
		{"failing durable_identity secret turn teardown", secretTurn(`And the scenario fails here on purpose`), true, "deliberate neutral failure", 3},
		// B's frame wait times out with the preview having shown the turn.
		{"failing durable_identity secret turn frame wait", secretTurn(`And deck client "B" screen contains "` + textNoScreenShows + `"`), true, "timed out waiting for frame", 3},
		// A step quotes a frame it read earlier, the one showing the turn.
		{"failing durable_identity secret turn quoted frame", secretTurn(`And a step fails quoting the deck frame that showed session "beta"'s secret turn`), true, "deliberate failure quoting the frame", 3},
		// A step quotes B's whole raw stream, %q-escaped, which holds it.
		{"failing durable_identity secret turn quoted raw", secretTurn(`And a step fails quoting deck client "B"'s raw stream`), true, "deliberate failure quoting the raw stream", 3},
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
			// A failure built from an injected argv must show the prompt was
			// really in it, withheld.
			if strings.Contains(tc.name, "argv") && !strings.Contains(run.pretty, "bytes withheld") {
				t.Fatalf("the failing run's message withheld nothing, so it proves nothing about the argv it quoted")
			}
			// The surviving deck client's screen and raw stream, which hold the
			// pane's rendered prompt, are what a failed scenario's teardown quotes.
			if tc.wantFail && !strings.Contains(run.pretty, "surviving deck client") {
				t.Fatalf("the failing run's teardown quoted no surviving client, so it proves nothing about screen text")
			}
			// A secret-turn variant must really have saved the turn and
			// had its screen read withheld, so its scan is not vacuous.
			if strings.Contains(tc.name, "secret turn") {
				if len(run.secrets) != 1 {
					t.Fatalf("the injection step saved %d secret turns, want 1", len(run.secrets))
				}
				if tc.wantFail && !strings.Contains(run.pretty, "bytes withheld") && !strings.Contains(run.pretty, "conversation text>") {
					t.Fatalf("the failing run withheld nothing, so it proves nothing about the screen it quoted")
				}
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
	ctx := context.WithValue(context.Background(), scenarioHarnessKey{}, a)
	if err := ctlStateAndAuditLackEveryPrompt(ctx, 3); err == nil {
		t.Fatal("a never-contain check naming more prompts than the scenario sent passed")
	}
	if err := ctlStateAndAuditLackEveryPrompt(context.WithValue(context.Background(), scenarioHarnessKey{}, &ScenarioHarness{Home: "/tmp/none"}), 0); err == nil {
		t.Fatal("a never-contain check on a scenario that sent no prompt passed")
	}
}
