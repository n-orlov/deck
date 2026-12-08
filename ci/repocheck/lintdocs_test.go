// lintdocs_test.go pins the R480 doc contract for the Lint lane (cure-01-04):
// every CI doc/spec passage describes Lint and the suite shards without an
// ordering dependency in the common parallel Gate, and distinguishes that
// lane from the golangci gate in Merge + Quality. The pre-sharding prose
// ("the Lint stage, before the suite") contradicted the live pipeline, where
// Lint is one branch of the Gate's parallel map starting alongside the
// shards; these tests fail the moment such a claim returns to docs/ci.md,
// SPEC.md or the lint scripts' own headers, and fail if the lane/gate
// distinction is dropped. Declaration order in the fixed stage view ("shards
// in plan order, then Lint") is NOT an execution ordering claim and must not
// fire the detector.
package repocheck

import (
	"regexp"
	"strings"
	"testing"
)

// lintSuiteOrderingREs match prose that orders Lint relative to the suite or
// its shards in either direction, within one sentence (no . ! ? between the
// terms). "then" is deliberately absent: the fixed stage view's declaration
// order is not an execution dependency.
var lintSuiteOrderingREs = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\blint\b[^.!?]{0,100}\b(?:before|after|once|until|waits? for|preced(?:es|ing)|follow(?:s|ing))\b[^.!?]{0,40}\b(?:suite|shards?)\b`),
	regexp.MustCompile(`(?i)\b(?:suite|shards?)\b[^.!?]{0,100}\b(?:before|after|once|until|waits? for|preced(?:es|ing)|follow(?:s|ing))\b[^.!?]{0,40}\blint\b`),
}

// lintSuiteOrderingClaims returns the ordering-dependency claims in text,
// with line wrapping normalized so a claim split across two lines is still
// one sentence.
func lintSuiteOrderingClaims(text string) []string {
	joined := strings.Join(strings.Fields(text), " ")
	var claims []string
	for _, re := range lintSuiteOrderingREs {
		claims = append(claims, re.FindAllString(joined, -1)...)
	}
	return claims
}

// TestLintDocsClaimNoSuiteOrdering: no live CI doc/spec passage (or lint
// script header) orders Lint before or after the suite/shards. Fails at the
// pre-cure docs/ci.md, whose Lint section called the lane "the Lint stage,
// before the suite".
func TestLintDocsClaimNoSuiteOrdering(t *testing.T) {
	for _, rel := range [][]string{
		{"docs", "ci.md"},
		{"SPEC.md"},
		{"ci", "lint.sh"},
		{"ci", "golangci.sh"},
	} {
		text := readRepoFile(t, rel...)
		if claims := lintSuiteOrderingClaims(text); len(claims) > 0 {
			t.Errorf("%s orders Lint against the suite/shards (Lint is a parallel lane of the Gate map, no ordering dependency): %q",
				strings.Join(rel, "/"), claims)
		}
	}
}

// TestLintSuiteOrderingDetector proves the detector itself on cases beyond
// the finding's own "before the suite" passage: the opposite direction, a
// suite-first phrasing, a wait phrasing, and the two shapes that must NOT
// fire (declaration order, and the corrected parallel-lane prose).
func TestLintSuiteOrderingDetector(t *testing.T) {
	cases := []struct {
		name string
		text string
		want bool
	}{
		{
			name: "finding's own passage, wrapped across lines",
			text: "run by `ci/lint.sh` (the Lint stage,\nbefore the suite) and by `ci/quality.sh`'s `golangci` gate",
			want: true,
		},
		{
			name: "opposite direction: lint after the suite",
			text: "Lint runs after the suite shards finish.",
			want: true,
		},
		{
			name: "suite-first phrasing",
			text: "The suite starts once Lint passes.",
			want: true,
		},
		{
			name: "wait phrasing",
			text: "The Lint stage waits for the shards to stash.",
			want: true,
		},
		{
			name: "declaration order is not an execution dependency",
			text: "then the plan's `unit-NN` and `features-NN` shards in plan order, then `Lint`, `Allure smoke` -- the fixed stage view",
			want: false,
		},
		{
			name: "corrected parallel-lane prose",
			text: "Lint is a lane of the same map, running alongside the suite shards with no ordering dependency.",
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := lintSuiteOrderingClaims(tc.text)
			if tc.want && len(got) == 0 {
				t.Errorf("detector missed an ordering claim in %q", tc.text)
			}
			if !tc.want && len(got) > 0 {
				t.Errorf("detector fired on non-ordering prose %q: %q", tc.text, got)
			}
		})
	}
}

// TestLintDocsDistinguishLaneFromMergeGate: both living CI documents state
// the parallel-lane contract (no ordering dependency on the suite shards)
// AND distinguish the lane from the separate golangci gate that Merge +
// Quality runs on the merged union.
func TestLintDocsDistinguishLaneFromMergeGate(t *testing.T) {
	doc := strings.Join(strings.Fields(readRepoFile(t, "docs", "ci.md")), " ")
	for _, want := range []string{
		"in parallel with the suite shards -- no ordering dependency between them",
		"the Lint lane of the Gate's parallel map, alongside the suite shards with no ordering dependency",
		"`golangci` gate in Merge + Quality",
		"two distinct gates sharing one invocation",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("docs/ci.md no longer states the Lint lane/gate contract: missing %q", want)
		}
	}
	spec := strings.Join(strings.Fields(readRepoFile(t, "SPEC.md")), " ")
	for _, want := range []string{
		"Lint is a lane of the same map, running alongside the suite shards with no ordering dependency",
		"`golangci` gate of Merge + Quality, a distinct gate on the merged union",
	} {
		if !strings.Contains(spec, want) {
			t.Errorf("SPEC.md no longer states the Lint lane/gate contract: missing %q", want)
		}
	}
}
