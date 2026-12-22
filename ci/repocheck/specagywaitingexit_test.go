package repocheck

import (
	"strings"
	"testing"
)

// R498: every SPEC.md passage on leaving `waiting` tells the immediate
// PostToolUse move to running apart from the ordinary probe, whose sampled
// pane decides the status, idle included.
func TestSpecWaitingExitDistinguishesHookFromProbe(t *testing.T) {
	spec := strings.Join(strings.Fields(readRepoFile(t, "SPEC.md")), " ")
	for _, tc := range []struct {
		passage string
		want    []string
	}{
		{"§7 transition table", []string{
			"a later hook says the turn goes on (`PostToolUse`, a new prompt)",
			"| `running`, at once |",
			"what the sampled pane reads: `running`, or `idle` when the dialog closed onto the idle composer",
		}},
		{"§7 staleness", []string{
			"to whatever the sampled pane reads (`running`, or `idle` at an idle composer)",
		}},
		{"§7 waiting from the pane", []string{
			"whose sampled pane decides the new status (`running`, or `idle` when the dialog closed onto the idle composer)",
		}},
		{"§8.6", []string{
			"An answered dialog's row turns `running` at once on `PostToolUse`.",
			"the pane that probe samples decides the new status: `running` while the turn goes on, `idle` when the dialog closed onto the idle composer",
		}},
	} {
		for _, want := range tc.want {
			if !strings.Contains(spec, want) {
				t.Errorf("SPEC.md %s no longer states %q", tc.passage, want)
			}
		}
	}
}
