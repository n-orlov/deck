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
// fire the detector. The same contract forbids attributing suite-shard work
// (a ci/suite.sh selection or a result stash) to the lanes: only shardBranch
// selects and stashes; lintBranch runs ci/lint.sh and allureSmokeBranch its
// fixture, neither invoking the suite nor stashing. Prose saying "each
// branch ... ci/suite.sh selection and result stash" (the pre-cure SPEC
// 13.2) assigned that work to Lint and Allure smoke too, and fails.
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

// laneShardWorkREs match prose that attributes suite-shard work -- a
// ci/suite.sh selection/invocation or a result stash -- to the Lint or
// Allure smoke lanes, or to "each/every branch" of the map (which includes
// the lanes). The capture group is the span between the subject and the
// work word: a negation inside that span ("neither lane invokes ci/suite.sh
// or stashes results") makes the clause a denial, not an attribution, and
// must not fire.
var laneShardWorkREs = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(?:each|every) branch\b([^.!?]{0,200}?)\b(?:suite\.sh|stash(?:es|ed|ing)?)\b`),
	regexp.MustCompile("(?i)\\b(?:lint|allure smoke)\\b([^.!?]{0,80}?)\\b(?:runs?|invokes?|executes?)\\s+`?ci/suite\\.sh\\b"),
	regexp.MustCompile(`(?i)\b(?:lint|allure smoke)\b([^.!?]{0,80}?)\bstash(?:es|ed|ing)?\b`),
}

var laneWorkNegationRE = regexp.MustCompile(`(?i)\b(?:neither|never|not|no|without|nor)\b`)

// laneShardWorkClaims returns the shard-work attributions in text, with
// line wrapping normalized so a claim split across two lines is still one
// sentence.
func laneShardWorkClaims(text string) []string {
	joined := strings.Join(strings.Fields(text), " ")
	var claims []string
	for _, re := range laneShardWorkREs {
		for _, m := range re.FindAllStringSubmatch(joined, -1) {
			if laneWorkNegationRE.MatchString(m[1]) {
				continue
			}
			claims = append(claims, m[0])
		}
	}
	return claims
}

// TestLintDocsClaimNoShardWork: no live CI doc/spec passage (or lint script
// header) assigns the suite shards' ci/suite.sh selection or result stash
// to the Lint or Allure smoke lanes. Fails at the pre-cure SPEC 13.2, whose
// parallel-map sentence gave "each branch" -- explicitly including the
// lanes -- a "ci/suite.sh selection and result stash in finally".
func TestLintDocsClaimNoShardWork(t *testing.T) {
	for _, rel := range [][]string{
		{"docs", "ci.md"},
		{"SPEC.md"},
		{"ci", "lint.sh"},
		{"ci", "golangci.sh"},
	} {
		text := readRepoFile(t, rel...)
		if claims := laneShardWorkClaims(text); len(claims) > 0 {
			t.Errorf("%s attributes suite-shard work (ci/suite.sh selection or result stash) to the Lint/Allure smoke lanes; only the suite shards select and stash: %q",
				strings.Join(rel, "/"), claims)
		}
	}
}

// TestLaneShardWorkDetector proves the detector itself: the finding's own
// SPEC passage plus attribution shapes it did not list (a direct Lint
// invocation, a Lint stash, an Allure smoke invocation, a reworded
// every-branch claim), and the prose shapes that must NOT fire (the
// corrected SPEC sentence with its explicit denial, shard-scoped prose,
// and a bare denial).
func TestLaneShardWorkDetector(t *testing.T) {
	cases := []struct {
		name string
		text string
		want bool
	}{
		{
			name: "finding's own SPEC passage, wrapped across lines",
			text: "beside every `unit-NN`/`features-NN` shard the plan names and the `Lint` and `Allure smoke` lanes,\n  each branch self-contained on its own\n  `pmos && docker` node -- its own checkout, `git clean -ffdxq`, image build, `ci/suite.sh`\n  selection and result stash in `finally`",
			want: true,
		},
		{
			name: "direct Lint invocation of the suite",
			text: "The Lint lane runs ci/suite.sh with a lint-only package selection.",
			want: true,
		},
		{
			name: "Lint stashing results",
			text: "Lint stashes its ci-results in finally like every suite shard.",
			want: true,
		},
		{
			name: "Allure smoke invoking the suite",
			text: "Allure smoke invokes ci/suite.sh for its fixture pass.",
			want: true,
		},
		{
			name: "reworded every-branch attribution",
			text: "Every branch runs its ci/suite.sh selection and stashes ci-results.",
			want: true,
		},
		{
			name: "corrected SPEC sentence: shard-scoped work plus explicit denial",
			text: "each branch on its own `pmos && docker` node with its own checkout, `git clean -ffdxq` and image build. The suite shards additionally run their `ci/suite.sh` selection and stash their results in `finally`; the `Lint` lane runs `ci/lint.sh` and the `Allure smoke` lane its formatter fixture -- neither lane invokes `ci/suite.sh` or stashes results",
			want: false,
		},
		{
			name: "shard-scoped prose without a lane subject",
			text: "Each suite shard runs its ci/suite.sh selection and stashes ci-results/** in finally.",
			want: false,
		},
		{
			name: "bare denial",
			text: "The lane runs no ci/suite.sh selection and stashes no results -- those belong to the suite shards.",
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := laneShardWorkClaims(tc.text)
			if tc.want && len(got) == 0 {
				t.Errorf("detector missed a shard-work attribution in %q", tc.text)
			}
			if !tc.want && len(got) > 0 {
				t.Errorf("detector fired on non-attribution prose %q: %q", tc.text, got)
			}
		})
	}
}

// TestLintDocsStateLaneHasNoShardWork: both living CI documents say
// explicitly that the lanes run no suite selection and stash no results --
// the positive half of the contract, so the denial cannot simply be
// deleted to silence the detector.
func TestLintDocsStateLaneHasNoShardWork(t *testing.T) {
	spec := strings.Join(strings.Fields(readRepoFile(t, "SPEC.md")), " ")
	if !strings.Contains(spec, "neither lane invokes `ci/suite.sh` or stashes results") {
		t.Errorf("SPEC.md no longer states that the Lint and Allure smoke lanes invoke no ci/suite.sh and stash no results")
	}
	doc := strings.Join(strings.Fields(readRepoFile(t, "docs", "ci.md")), " ")
	for _, want := range []string{
		"The lane runs no `ci/suite.sh` selection and stashes no results",
		"Like Lint, it runs no `ci/suite.sh` and stashes no results",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("docs/ci.md no longer states the lane's no-suite/no-stash contract: missing %q", want)
		}
	}
}
