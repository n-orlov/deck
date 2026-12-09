// finalreportdocs_test.go pins the R480 doc contract for the final reporting
// nodes (Telegram, CI summary): a failure of either is visible on the console
// only (the catchError message), while a successful retry's recovery is the
// thing the build page shows. Prose that sends a final-report failure to the
// build page contradicts the Jenkinsfile, whose catchError blocks neither
// mark the stage nor add a build-page entry.
package repocheck

import (
	"regexp"
	"strings"
	"testing"
)

// finalReportBuildPageREs match a sentence that attributes a failure of the
// final reporting nodes to the build page (console and build page, build page
// and console, or the build page alone).
var finalReportBuildPageREs = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(?:failure|failures|fails?|failed)\b[^.!?]{0,200}\b(?:reported|shown|visible|surfaced|recorded|added)\b[^.!?]{0,60}\bbuild page\b`),
	regexp.MustCompile(`(?i)\bconsole and (?:the )?build page\b`),
	regexp.MustCompile(`(?i)\bbuild page and (?:the )?console\b`),
}

func finalReportBuildPageClaims(text string) []string {
	var claims []string
	// Sentence-wise, so a recovery sentence in the same paragraph is not
	// mistaken for the failure sentence.
	joined := strings.Join(strings.Fields(text), " ")
	for _, sentence := range regexp.MustCompile(`[^.!?]*[.!?]`).FindAllString(joined, -1) {
		if !strings.Contains(strings.ToLower(sentence), "final reporting") &&
			!strings.Contains(sentence, "Telegram") && !strings.Contains(sentence, "CI summary") &&
			!strings.Contains(sentence, "of either") {
			continue
		}
		for _, re := range finalReportBuildPageREs {
			claims = append(claims, re.FindAllString(sentence, -1)...)
		}
	}
	return claims
}

// TestFinalReportDocsFailureIsConsoleOnly: SPEC 13.2, docs/ci.md and the
// Jenkinsfile's own comment never put a final-report failure on the build
// page, and say it is console-only.
func TestFinalReportDocsFailureIsConsoleOnly(t *testing.T) {
	for _, rel := range [][]string{{"docs", "ci.md"}, {"SPEC.md"}, {"Jenkinsfile"}} {
		text := readRepoFile(t, rel...)
		name := strings.Join(rel, "/")
		if claims := finalReportBuildPageClaims(text); len(claims) > 0 {
			t.Errorf("%s sends a final-report failure to the build page: %q", name, claims)
		}
		if !strings.Contains(strings.Join(strings.Fields(text), " "), "console only") {
			t.Errorf("%s does not say a final-report failure is on the console only", name)
		}
	}
}

// TestFinalReportCatchErrorsAddNothingToTheBuildPage: the code behind the
// console-only claim -- the two final-report catchError blocks set no
// stageResult and call no build-page badge/summary step.
func TestFinalReportCatchErrorsAddNothingToTheBuildPage(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile")
	_, post, _ := strings.Cut(jf, "\n  post {")
	_, cleanup, ok := strings.Cut(post, "\n    cleanup {")
	if !ok {
		t.Fatal("Jenkinsfile has no post { cleanup } block")
	}
	for _, node := range []string{"twoTries('Telegram')", "twoTries('CI summary')"} {
		i := strings.Index(cleanup, node)
		if i < 0 {
			t.Fatalf("post { cleanup } lacks %s", node)
		}
		j := strings.LastIndex(cleanup[:i], "catchError(")
		wrap := cleanup[j:i]
		for _, banned := range []string{"stageResult", "addBadge", "addInfoBadge", "addErrorBadge", "createSummary", "addShortText"} {
			if strings.Contains(wrap, banned) {
				t.Errorf("%s's catchError uses %s: a failure would reach the build page, contradicting the console-only docs", node, banned)
			}
		}
	}
}

// TestFinalReportBuildPageDetector proves the detector beyond the finding's
// own sentence: the reordered phrasing, a failure sentence naming the CI
// summary, and the shapes that must not fire (a recovery sentence, the
// console-only prose).
func TestFinalReportBuildPageDetector(t *testing.T) {
	cases := []struct {
		name string
		text string
		want bool
	}{
		{"finding's own prose", "A failure of either -- a script failure -- is reported on the console and the build page but never changes the build result.", true},
		{"reordered", "The Telegram node's failure is shown on the build page and console.", true},
		{"summary failure on the build page", "When the CI summary fails, the failure is recorded on the build page.", true},
		{"console-only prose", "A failure of either is reported on the console only and never changes the build result.", false},
		{"recovery on the build page", "The build page carries a successful retry's recovery, never a failure of these two nodes.", false},
		{"retry recovery sentence for the summary", "A stage that passes only on its second try is added to the build page and the CI summary.", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := finalReportBuildPageClaims(tc.text)
			if tc.want && len(got) == 0 {
				t.Errorf("detector missed %q", tc.text)
			}
			if !tc.want && len(got) > 0 {
				t.Errorf("detector fired on %q: %q", tc.text, got)
			}
		})
	}
}
