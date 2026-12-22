package repocheck

import (
	"strings"
	"testing"
)

// R486: every SPEC.md passage on Codex resume coverage tells the plain relaunch
// of an ended id-less row apart from the refusal to restart a live one.
func TestSpecCodexResumeCoverageDistinguishesEndedFromLive(t *testing.T) {
	spec := strings.Join(strings.Fields(readRepoFile(t, "SPEC.md")), " ")
	for _, tc := range []struct {
		passage string
		want    []string
	}{
		{"§8.2", []string{
			"While its process is alive, `R` refuses",
			"**A row with no id whose process has ended is launched plainly.**",
			"A row with an id resumes as below.",
		}},
		{"§9.1 id-less rows", []string{
			"Once its process has ended, `r` launches it plainly rather than resuming",
			"While its process is alive, `R` refuses to restart it. A row with an id resumes by that id.",
		}},
		{"§9.1 relaunch cases", []string{
			"6. Codex (with a conversation id), Copilot and Pi → their resume argv",
			"once ended it is launched plainly, and while live `R` refuses it",
		}},
		{"§13.4 feature list", []string{
			"with no id before the first prompt, R refused on a live row while r relaunches an ended one plainly",
		}},
		{"§13.4 @codex scenarios", []string{
			"and, while live, refuses restart",
			"Scenario: r brings back a Codex row that ended before its first prompt",
			"A Codex row with a conversation id resumes by that id",
		}},
		{"§13.5", []string{
			"the plain relaunch once its process has ended and the refusal to restart it while it is live",
			"the ordinary resume of a row with an id",
		}},
	} {
		for _, want := range tc.want {
			if !strings.Contains(spec, want) {
				t.Errorf("SPEC.md %s no longer states %q", tc.passage, want)
			}
		}
	}
}
