package features

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/cucumber/godog"
)

// registerReplaySteps registers the steps a resume-replay scenario
// (durable_identity.feature, same_directory.feature) uses around the replay
// assertion sessionReplaysOwnMessageNotAnothers.
func registerReplaySteps(sc *godog.ScenarioContext) {
	sc.Step(`^deck creates claude session "([^"]+)" in the scenario's working directory with permission profile "([^"]+)" and first prompt alias "([^"]+)"$`, ctlCreatesClaudeSessionWithFirstPrompt)
	sc.Step(`^the state database and the audit log never contain the prompt of alias "([^"]+)"$`, ctlStateAndAuditLackPromptAlias)
	sc.Step(`^the last turns sessions "([^"]+)" and "([^"]+)" saved before the resume are noted$`, noteLastSavedTurnsBeforeResume)
}

// syntheticPromptPrefix starts every prompt value the harness resolves from an
// alias. It is the marker the formatter-leak regression test scans for, and no
// feature file, step argument, diagnostic or log line may ever hold it.
const syntheticPromptPrefix = "synthetic-prompt-"

// promptResolved, when set (only by the leak regression test), is told every
// value promptValue mints, so the test can scan the formatters' output for the
// exact values as well as for the prefix.
var promptResolved func(value string)

// promptValue is the synthetic first prompt the scenario's alias stands for.
// The scenario file names only the alias, so the value the pane renders never
// reaches a step text, which godog's pretty log, its JUnit output and the
// Allure result all reproduce verbatim. The value is minted here, once per
// scenario and alias, from the scenario's own DECK_HOME, so it is distinct
// per alias and per scenario.
func (h *ScenarioHarness) promptValue(alias string) string {
	if value, ok := h.promptAliases[alias]; ok {
		return value
	}
	sum := sha256.Sum256([]byte(h.Home + "\x00" + alias))
	value := syntheticPromptPrefix + hex.EncodeToString(sum[:6])
	if h.promptAliases == nil {
		h.promptAliases = map[string]string{}
	}
	h.promptAliases[alias] = value
	if promptResolved != nil {
		promptResolved(value)
	}
	return value
}

// withholdPrompts is s with every resolved prompt value replaced by a size
// marker, for diagnostics that would otherwise quote a command line or deck's
// output.
func (h *ScenarioHarness) withholdPrompts(s string) string {
	for _, value := range h.promptAliases {
		s = withoutText(s, value)
	}
	if len(h.promptAliases) == 0 {
		return s
	}
	// A pane wraps and a raw stream interleaves cursor moves, so a value can
	// reach a diagnostic split; its marker prefix goes too.
	return strings.ReplaceAll(s, syntheticPromptPrefix, "<prompt marker withheld>")
}

// ctlCreatesClaudeSessionWithFirstPrompt creates a claude session through
// `deck -ctl new` (the service the TUI's create dialog uses) in the working
// directory every session of the scenario shares, with the prompt alias
// resolves to as its first prompt. That is deck's own first-prompt channel
// (SPEC §3.4): the prompt reaches the agent's launch command line for that
// launch only, the row's launch_args and every resume argv hold none of it,
// and the audit log's launch line records only its length. So the prompt is
// the conversation's first saved turn, and no audit line or later launch
// carries it. The run must exit 0; a failure names its exit code and stderr
// with the prompt withheld.
func ctlCreatesClaudeSessionWithFirstPrompt(ctx context.Context, name, profile, alias string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	if err := ensureScenarioWorkingDir(h); err != nil {
		return err
	}
	prompt := h.promptValue(alias)
	argv := []string{"-ctl", "new", "--agent", "claude", "--name", name, "--cwd", h.workingDir, "--permission", profile, "--", prompt}
	if err := ctlRunDeckInput(ctx, argv, false, ""); err != nil {
		return fmt.Errorf("create claude session %q through deck -ctl new: %w", name, err)
	}
	if run := h.ctlLast; run.exitCode != 0 {
		return fmt.Errorf("deck -ctl new for claude session %q exited %d (stderr %d bytes: %q)", name, run.exitCode, len(run.stderr), h.withholdPrompts(run.stderr))
	}
	return nil
}

// ctlStateAndAuditLackPromptAlias is ctlStateAndAuditLack for the prompt an
// alias stands for. An alias no step ever resolved fails: the search would
// prove nothing.
func ctlStateAndAuditLackPromptAlias(ctx context.Context, alias string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	value, ok := h.promptAliases[alias]
	if !ok {
		return fmt.Errorf("prompt alias %q was never sent as a first prompt, so searching for it proves nothing", alias)
	}
	return ctlStateAndAuditLack(ctx, value)
}

// withoutText is s with every occurrence of text replaced by a size marker,
// so a diagnostic can quote deck's own output without the pane-bound text.
func withoutText(s, text string) string {
	if text == "" {
		return s
	}
	return strings.ReplaceAll(s, text, fmt.Sprintf("<%d bytes withheld>", len(text)))
}

// noteLastSavedTurnsBeforeResume reads, before any resume, the last turn each
// named session's conversation has saved (the fixture transcript at the real
// agent's path, sessionLastMessage) and keeps it on the harness, in memory
// only, as the history a later resume of that session must replay. A session
// whose conversation has saved no turn yet fails here, since nothing could be
// replayed. Diagnostics name sessions and sizes only.
func noteLastSavedTurnsBeforeResume(ctx context.Context, first, second string) error {
	h, err := assertionHarness(ctx)
	if err != nil {
		return err
	}
	if h.notedTurns == nil {
		h.notedTurns = map[string]string{}
	}
	for _, name := range []string{first, second} {
		turn, err := sessionLastMessage(h, name)
		if err != nil {
			return err
		}
		if turn == "" {
			return fmt.Errorf("session %q's conversation has saved no turn before its resume", name)
		}
		h.notedTurns[name] = turn
	}
	return nil
}
