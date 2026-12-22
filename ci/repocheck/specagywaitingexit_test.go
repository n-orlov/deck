package repocheck

import (
	"strings"
	"testing"
)

// R498: every SPEC.md passage on leaving `waiting` tells the immediate
// move a status-setting hook makes (PostToolUse or PreInvocation to running,
// Stop to idle) apart from the ordinary probe, which is only the fallback when
// no such hook comes first and whose sampled pane decides the status, idle
// included.
func TestSpecWaitingExitDistinguishesHookFromProbe(t *testing.T) {
	spec := strings.Join(strings.Fields(readRepoFile(t, "SPEC.md")), " ")
	for _, tc := range []struct {
		passage string
		want    []string
	}{
		{"§7 transition table", []string{
			"| `waiting` | a later hook that sets a status, by its kind's own hook rules (§8)",
			"at once: `running` when the turn goes on (`PostToolUse`, a new prompt, Antigravity's `PreInvocation`), `idle` when it finished (`Stop`)",
			"| `waiting` | no such hook comes first: the next ordinary probe",
			"what the sampled pane reads: `running`, or `idle` when the dialog closed onto the idle composer",
		}},
		{"§7 staleness", []string{
			"to whatever the sampled pane reads (`running`, or `idle` at an idle composer)",
		}},
		{"§7 waiting from the pane", []string{
			"a later hook that sets a status (§8.6) moves it at once, with no capture, and only when no such hook comes first does its next ordinary probe",
			"whose sampled pane decides the new status (`running`, or `idle` when the dialog closed onto the idle composer)",
		}},
		{"§8.6", []string{
			"moves a `waiting` row at once, without a capture: `running` on `PostToolUse` (the approved tool ran) or on `PreInvocation`",
			"`idle` on `Stop`. A `SessionStart` and a sub-agent's hook set none and leave it `waiting`.",
			"Only when no status-setting hook comes first does the row stay `waiting` until its next ordinary probe (§7)",
			"the pane that probe samples then decides the new status: `running` while the turn goes on, `idle` when the dialog closed onto the idle composer",
		}},
	} {
		for _, want := range tc.want {
			if !strings.Contains(spec, want) {
				t.Errorf("SPEC.md %s no longer states %q", tc.passage, want)
			}
		}
	}
}
