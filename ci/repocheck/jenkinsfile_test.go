// jenkinsfile_test.go probes the Jenkinsfile (deck/ci) and Jenkinsfile.release
// (deck/release). Rewritten for task 006 (R474 part 1): deck/ci is now
// `agent none` -- Prepare on one phone reads ci/shard-plan.json, ONE parallel
// map fans the plan's shards out beside the Lint and Allure smoke lanes (and
// nightly Stability), and Merge + Quality gates the union ci/merge.sh builds
// from every shard's stash. The covering nodes for the new shape are
// TestJenkinsfileStagesRunInOrder, TestJenkinsfileDeclaresEveryPlanShard,
// TestJenkinsfileShardBranchesSelfContained, TestJenkinsfileStageBounds,
// TestJenkinsfileNodeBlocksRetryOnAnotherNode (the R475-core retry cure: a
// node block that failed on one phone runs once more on another),
// TestJenkinsfileCommitShaFromCheckout (the built sha comes from Prepare's
// checkout return map, never the unset env.GIT_COMMIT) and
// the rewritten TestJenkinsfileNightlyLane; TestJenkinsfileNeverReleases is
// rewritten for the same sha source (its covering node is post { success },
// the release candidate).
// Task 007 (R474 part 2) adds the fixed stage view and ONLY_STAGES: the
// covering nodes are TestJenkinsfileFixedStageView (every stage declared in
// one order, stage() first, skipped bodies naming their reason -- the Gate
// map and the branch factories) and TestJenkinsfileOnlyStagesSelection (the
// parameter, its resolution and the partial-build guards); the plan-shard,
// nightly-lane and stage-bound nodes are rewritten for the same change
// (Stability is now three declared stages, stabilityRunBranch).
// Task 008 (R475) extends the task-006 twoTries (kept, never duplicated): the
// covering nodes are TestJenkinsfileRetryWaitBoundedWithFallback (the bounded
// RETRY_AGENT_MINUTES second-try wait with its plain-label fallback and
// stage-and-both-labels failure), TestJenkinsfileRetryAbortVsTimeoutByCause (a
// user abort rethrown, an ExceededTimeout timeout retried) and
// TestJenkinsfileRetriedStagesReported (the retried-stages record reaching the
// CI summary and the build page); TestJenkinsfileNodeBlocksRetryOnAnotherNode
// keeps the task-006 pins and adds the exactly-one-twoTries assertion.
// The record's publication (R475): the recovery is recorded once, when the
// second try succeeds, and the build's LAST node block -- twoTries('CI
// summary'), post { cleanup } after Telegram -- renders the CI summary page
// once from the settled record (ci/summary-page.sh), archives the record and
// publishes the page: TestJenkinsfileRetriedStagesReported pins the record
// and the one renderer, TestJenkinsfileSummaryPublishedOnceFromSettledRecord
// the single late publication.
// The task-008 cure moves the block's bound INSIDE twoTries, per try, and
// gives the retry's queue wait its own deadline branch racing the node ask:
// TestJenkinsfileRetryWaitBoundedWithFallback pins the independent queue
// window (never queue-plus-execution) and TestJenkinsfileStageBounds is
// rewritten to pin that no stage or factory timeout encloses twoTries.
// Task 009 (R476) adds the per-node IO exclusion: the covering node is
// TestJenkinsfilePerNodeIoSlots (two ephemeral deck-io-<NODE_NAME> slots, the
// exclusive features/stability class holding both in one lock step, the shared
// unit/Lint/Allure-smoke class holding one executor-named slot, the lock taken
// inside the node block on both twoTries tries).
// Task 010 (R477, deck-37) adds the per-node workspace cleanup: the covering
// node is TestJenkinsfileWorkspaceCleanup (both twoTries node bodies carry a
// finally cleanWorkspace -- so every node block, including the top-level
// post's controller nodes, cleans on pass, failure and abort; the deleted
// paths are the block's OWN workspace and its @tmp/@libs siblings -- never
// another block's @2 lease on a shared agent, and never the
// deck-go-cache-jenkins volume or ~/.cache/deck-allure; a cleanup that cannot
// finish echoes that and never fails the build).
// Task 011 (R478) moves the three nightly Stability runs to the HEAD of the
// parallel map, one per DISTINCT phone: the covering node is
// TestJenkinsfileStabilityAtHeadOfMap
// (runs 1-3 are the map's first entries, before the plan's unit-NN/features-NN
// branches; each run owns its node, checkout, image and stash; a failed run
// marks the build FAILURE; Merge + Quality unstashes all three and the CI
// summary lists three verdicts and ONE `stability: N/3 passed` line counted
// from the unstashed ci-results/stability logs), and
// TestJenkinsfileStabilityDistinctPhones (the stabilityNodes claim list,
// claimPhone and nodeLabel: each run claims its phone for the build and every
// stability node ask excludes the claimed phones, so two runs never share one
// phone). TestJenkinsfileFixedStageView
// is rewritten in the same commit for the new declaration order (its covering
// node is the Gate map's declaration loop: Stability runs 1-3, then the plan's
// shards, Lint, Allure smoke).
// Task 012 (R479) pins the unchanged reports/badges/release-candidate/Telegram
// contracts on the new shape, naming their covering nodes: the rewritten
// TestJenkinsfilePublishesReports (the reports node, twoTries('reports'),
// building from the unstashed merged results), TestJenkinsfileNeverReleases
// (post { success }, the release-candidate node: a SUCCESS main build with no
// ONLY_STAGES), TestJenkinsfileDeclaresTheReadmeBadges (the badges declared on
// the reports node) and TestJenkinsfilesNotifyTelegram (exactly one
// notifyTelegram call, in post { cleanup }, sound only for a non-SUCCESS main
// or nightly build). reportsmerged_test.go adds the merged-source pins:
// TestJenkinsfileReportsReadTheUnstashedMergedResults (the unstash -> JUnit ->
// report script -> badges chain) and the ci/summary.sh tests (the merged
// union is the only JUnit source the counts read).
// The task-008 review cure makes the Merge + Quality script exits retryable:
// the covering nodes are the rewritten TestJenkinsfileRunsTheQualityGates
// (no inner catchError; the quality exit captured with returnStatus and
// raised to twoTries) and TestJenkinsfileMergeQualityScriptExitsReachTwoTries
// (both scripts' exits captured without a build result, the merged stash
// before the failure signal inside the twoTries body).
// The task-011 review cure reserves Prepare's phone from every stability
// run: the covering node is TestJenkinsfileStabilityNeverTakesPreparePhone
// (the successful Prepare attempt records env.PREPARE_NODE; nodeLabel
// excludes it on the first try, the retry and the retry's plain-label
// fallback; claimPhone rejects it even after allocation; the sibling claims,
// both IO slots and the time bounds are unchanged).
// The reports node's report command is retryable the same way: the covering
// node is TestJenkinsfileReportExitReachesTwoTries (no inner catchError in
// the reports body; ci/jenkins-report.sh's exit captured with returnStatus,
// the reports/badges/archives retained before the failure signal inside the
// twoTries body).
// Plain text matching; both files are small and declarative.
package repocheck

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var stageRE = regexp.MustCompile(`stage\('([^']+)'\)\s*\{`)

// topStageRE matches only the pipeline's own stages (four-space indent inside
// stages {}), never the scripted stage() calls inside the branch factories.
var topStageRE = regexp.MustCompile(`(?m)^    stage\('([^']+)'\) \{`)

// timeoutRE matches a timeout(time: N, unit: 'MINUTES') bound with a literal
// minute count (the per-try bounds inside twoTries use variables).
var timeoutRE = regexp.MustCompile(`timeout\(time: (\d+), unit: 'MINUTES'\)`)

// jenkinsfileLines returns a Jenkinsfile's lines with // comment lines
// and blank lines dropped.
func jenkinsfileLines(jf string) []string {
	var out []string
	for _, l := range strings.Split(jf, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "//") {
			out = append(out, l)
		}
	}
	return out
}

// jenkinsStages returns the stage names in the order they appear.
func jenkinsStages(jf string) []string {
	var names []string
	for _, m := range stageRE.FindAllStringSubmatch(jf, -1) {
		names = append(names, m[1])
	}
	return names
}

// jenkinsStage returns the body of stage(name), up to its matching brace.
func jenkinsStage(jf, name string) (string, bool) {
	for _, loc := range stageRE.FindAllStringSubmatchIndex(jf, -1) {
		if jf[loc[2]:loc[3]] != name {
			continue
		}
		depth := 0
		for i := loc[1] - 1; i < len(jf); i++ {
			switch jf[i] {
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					return jf[loc[1]:i], true
				}
			}
		}
	}
	return "", false
}

// pipelineStagesBlock returns the pipeline's own stages { ... } block, so
// topStageRE never sees the scripted stage() calls in the branch factories
// below the pipeline (which share its indent).
func pipelineStagesBlock(jf string) string {
	const marker = "\n  stages {"
	i := strings.Index(jf, marker)
	if i < 0 {
		return ""
	}
	depth := 0
	for j := i + len(marker) - 1; j < len(jf); j++ {
		switch jf[j] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return jf[i:j]
			}
		}
	}
	return ""
}

// groovyFunc returns the body of a top-level `def name(...) { ... }` helper
// (the branch factories), up to its matching brace.
func groovyFunc(jf, name string) (string, bool) {
	i := strings.Index(jf, "\ndef "+name+"(")
	if i < 0 {
		return "", false
	}
	start := strings.Index(jf[i:], "{")
	if start < 0 {
		return "", false
	}
	depth := 0
	for j := i + start; j < len(jf); j++ {
		switch jf[j] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return jf[i+start : j], true
			}
		}
	}
	return "", false
}

// TestJenkinsfileStagesRunInOrder: the pipeline is agent none and its own
// stages run Prepare -> Gate (the one parallel map) -> Merge + Quality.
// Prepare checks out, builds the image, reads the plan and decides
// nightly/EXTENDED; Merge + Quality unstashes every shard, merges, counts and gates.
func TestJenkinsfileStagesRunInOrder(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile")
	if !strings.Contains(jf, "agent none") {
		t.Error("the Jenkinsfile is not agent none: stages must own their nodes")
	}
	var got []string
	for _, m := range topStageRE.FindAllStringSubmatch(pipelineStagesBlock(jf), -1) {
		got = append(got, m[1])
	}
	want := []string{"Prepare", "Gate", "Merge + Quality"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("top-level stages = %q, want %q", got, want)
	}
	prep, ok := jenkinsStage(jf, "Prepare")
	if !ok {
		t.Fatal("the Jenkinsfile has no Prepare stage")
	}
	for _, w := range []string{
		"twoTries('Prepare')",
		"checkout scm",
		"params.EXTENDED",
		"TimerTrigger$TimerTriggerCause",
		"ci/shard-plan.json",
		"sh 'ci/jenkins-image.sh'",
	} {
		if !strings.Contains(prep, w) {
			t.Errorf("the Prepare stage lacks %q", w)
		}
	}
	image := readRepoFile(t, "ci", "jenkins-image.sh")
	if !strings.Contains(image, "image=${DECK_CI_IMAGE:-deck-ci:local}") ||
		!strings.Contains(image, `docker build -t "$image" -f ci/Dockerfile ci`) {
		t.Error("ci/jenkins-image.sh does not build $DECK_CI_IMAGE (default deck-ci:local) from ci/Dockerfile")
	}
	gate, ok := jenkinsStage(jf, "Gate")
	if !ok {
		t.Fatal("the Jenkinsfile has no Gate stage")
	}
	if !strings.Contains(gate, "parallel branches") {
		t.Error("the Gate stage does not run one parallel map of branches")
	}
	merge, ok := jenkinsStage(jf, "Merge + Quality")
	if !ok {
		t.Fatal("the Jenkinsfile has no Merge + Quality stage")
	}
	for _, w := range []string{
		"twoTries('Merge + Quality')",
		`unstash "shard-${id}"`,
		"ci/run.sh ci/merge.sh",
		"shards passed",
		`ci/run.sh ci/quality.sh "$DECK_CI_OUT"`,
	} {
		if !strings.Contains(merge, w) {
			t.Errorf("the Merge + Quality stage lacks %q", w)
		}
	}
}

// TestJenkinsfilePrepareImageBeforePlanRead: Prepare builds the CI image
// before it reads the plan. The reader runs through ci/run.sh, which exits 1
// with 'image deck-ci:local not found' when the image is absent -- on a fresh
// agent a plan-first Prepare fails both tries without ever building it. Gate's
// controller-side trustedPlanIds fallback (pinned by
// TestJenkinsfileDeclaresEveryPlanShard) keeps the fixed view complete when
// Prepare fails before the read, so nothing needs the read to come first.
func TestJenkinsfilePrepareImageBeforePlanRead(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile")
	prep, ok := jenkinsStage(jf, "Prepare")
	if !ok {
		t.Fatal("the Jenkinsfile has no Prepare stage")
	}
	img := strings.Index(prep, "sh 'ci/jenkins-image.sh'")
	plan := strings.Index(prep, "ci/run.sh go run ./ci/shardplan -print ci/shard-plan.json")
	if img < 0 || plan < 0 {
		t.Fatalf("Prepare lacks the image build (index %d) or the plan read (index %d)", img, plan)
	}
	if img > plan {
		t.Error("Prepare reads the plan through ci/run.sh before building deck-ci:local: on a fresh agent ci/run.sh exits 1 ('image deck-ci:local not found') and both Prepare tries fail without ever building the image")
	}
}

// TestJenkinsfileDeclaresEveryPlanShard: the Gate map is generated from the
// checked-in plan, never hand-written -- Prepare reads every shard through
// ci/shardplan -print, the Gate loop covers shardPlan.size() entries and keys
// each branch by the plan's own id, so every shard id in ci/shard-plan.json
// gets a branch. No shard id may be hardcoded (or excluded) in the map.
func TestJenkinsfileDeclaresEveryPlanShard(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile")
	var plan struct {
		Shards []struct {
			ID      string   `json:"id"`
			Kind    string   `json:"kind"`
			Members []string `json:"members"`
		} `json:"shards"`
	}
	if err := json.Unmarshal([]byte(readRepoFile(t, "ci", "shard-plan.json")), &plan); err != nil {
		t.Fatalf("parse ci/shard-plan.json: %v", err)
	}
	if len(plan.Shards) == 0 {
		t.Fatal("ci/shard-plan.json names no shards")
	}
	prep, _ := jenkinsStage(jf, "Prepare")
	if !strings.Contains(prep, "ci/run.sh go run ./ci/shardplan -print ci/shard-plan.json") {
		t.Error("Prepare does not read ci/shard-plan.json through ci/shardplan -print")
	}
	gate, _ := jenkinsStage(jf, "Gate")
	for _, w := range []string{
		"def declared = shardPlan",
		"for (int i = 0; i < declared.size(); i++)",
		"branches[declared[i].id] = why ? skippedBranch(declared[i].id, why) : shardBranch(declared[i])",
		"parallel branches",
		"def ids = trustedPlanIds()",
	} {
		if !strings.Contains(gate, w) {
			t.Errorf("the Gate map lacks %q: it must declare one branch per plan shard", w)
		}
	}
	// Even a Prepare that failed before reading the plan leaves every shard
	// stage declared: the ids come from the checked-in plan on the controller.
	trusted, ok := groovyFunc(jf, "trustedPlanIds")
	if !ok || !strings.Contains(trusted, "readTrusted('ci/shard-plan.json')") {
		t.Error("trustedPlanIds does not read the checked-in plan on the controller (readTrusted, no node)")
	}
	branch, ok := groovyFunc(jf, "shardBranch")
	if !ok {
		t.Fatal("the Jenkinsfile has no shardBranch factory")
	}
	if !strings.Contains(branch, "stage(shard.id)") {
		t.Error("a shard branch's stage is not named by the plan's shard id")
	}
	for _, s := range plan.Shards {
		if !strings.HasPrefix(s.ID, s.Kind+"-") || len(s.Members) == 0 {
			t.Errorf("plan shard %q (kind %q, %d members) is malformed", s.ID, s.Kind, len(s.Members))
		}
		if strings.Contains(gate, "'"+s.ID+"'") {
			t.Errorf("the Gate map hardcodes shard %q: branches come from the plan, never by hand", s.ID)
		}
	}
}

// TestJenkinsfileShardBranchesSelfContained: every shard branch carries its
// own node (through twoTries), checkout, clean, image build, selection and
// result stash in finally -- no branch relies on another stage's node or
// workspace. The Lint and Allure smoke lanes are self-contained the same way.
func TestJenkinsfileShardBranchesSelfContained(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile")
	branch, ok := groovyFunc(jf, "shardBranch")
	if !ok {
		t.Fatal("the Jenkinsfile has no shardBranch factory")
	}
	for _, w := range []string{
		"twoTries(shard.id)",
		"checkout scm",
		"sh 'git clean -ffdxq'",
		"sh 'ci/jenkins-image.sh'",
		"sh 'ci/run.sh ci/suite.sh'",
		`stash name: "shard-${shard.id}", includes: 'ci-results/**'`,
	} {
		if !strings.Contains(branch, w) {
			t.Errorf("a shard branch lacks %q", w)
		}
	}
	fi, si := strings.Index(branch, "finally {"), strings.Index(branch, "stash name:")
	if fi < 0 || si < fi {
		t.Error("a shard branch does not stash its results in finally")
	}
	sel, ok := groovyFunc(jf, "shardSelection")
	if !ok {
		t.Fatal("the Jenkinsfile has no shardSelection helper")
	}
	for _, w := range []string{
		"'DECK_CI_GO_PACKAGES=' + shard.members.join(' ')",
		"'DECK_CI_FEATURES_PATHS=none'",
		"'DECK_CI_GO_PACKAGES=none'",
		`replaceFirst(/^features\//, '')`,
		"'DECK_CI_FEATURES_PATHS=' + paths.join(',')",
	} {
		if !strings.Contains(sel, w) {
			t.Errorf("shardSelection lacks %q", w)
		}
	}
	for _, lane := range []struct{ name, run, retry string }{
		{"lintBranch", "sh 'ci/run.sh ci/lint.sh'", "twoTries('Lint')"},
		{"allureSmokeBranch", "ci/allure-smoke.sh", "twoTries('Allure smoke')"},
	} {
		body, ok := groovyFunc(jf, lane.name)
		if !ok {
			t.Errorf("the Jenkinsfile has no %s factory", lane.name)
			continue
		}
		for _, w := range []string{lane.retry, "checkout scm", "sh 'git clean -ffdxq'", "sh 'ci/jenkins-image.sh'", lane.run} {
			if !strings.Contains(body, w) {
				t.Errorf("%s lacks %q: a lane is self-contained like a shard", lane.name, w)
			}
		}
	}
}

// TestJenkinsfileNodeBlocksRetryOnAnotherNode (R475 core; task 006's red-lane
// cure for the phone whose broken network failed the image build): every
// node block of the build runs through twoTries -- at most two tries, the
// second try's label excluding the first try's node so the retry lands on a
// DIFFERENT phone, an abort never retried (retry() lets it through) and a
// first try that never acquired a node never given a second. No bare node()
// call and no declarative agent survives outside the helper. Task 011 (R478)
// rewrote the label pins: both tries now ask through nodeLabel (the covering
// node of the base label and the failed-node exclusion), which also excludes
// the stability runs' claimed phones -- pinned by
// TestJenkinsfileStabilityDistinctPhones.
func TestJenkinsfileNodeBlocksRetryOnAnotherNode(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile")
	body, ok := groovyFunc(jf, "twoTries")
	if !ok {
		t.Fatal("the Jenkinsfile has no twoTries helper")
	}
	for _, w := range []string{
		"retry(count: 2)",
		"node(nodeLabel(name, ''))",
		"nodeLabel(name, quotedLabelAtom(failedNode))",
		"node(label)",
		"failedNode = env.NODE_NAME",
		"passedNode = env.NODE_NAME",
		"' passed on its second try on ' + passedNode",
		"never acquired a node",
	} {
		if !strings.Contains(body, w) {
			t.Errorf("twoTries lacks %q", w)
		}
	}
	label, ok := groovyFunc(jf, "nodeLabel")
	if !ok {
		t.Fatal("the Jenkinsfile has no nodeLabel helper")
	}
	for _, w := range []string{
		"def label = 'pmos && docker'",
		"label = '(pmos && docker) && !' + exclude",
	} {
		if !strings.Contains(label, w) {
			t.Errorf("nodeLabel lacks %q: the base ask and the failed-node exclusion", w)
		}
	}
	// The helper's own node(label) is the only node( call in the file.
	if n, m := strings.Count(jf, "node("), strings.Count(body, "node("); n != m {
		t.Errorf("%d node( calls outside twoTries: every node block retries on another node", n-m)
	}
	// Exactly one twoTries definition owns every node block (task 008 keeps
	// the task-006 helper and extends it; never a second, duplicated helper).
	if n := strings.Count(jf, "def twoTries("); n != 1 {
		t.Errorf("%d twoTries definitions: exactly one helper owns every node block", n)
	}
	if strings.Contains(jf, "agent { label") {
		t.Error("a declarative agent allocates a node outside twoTries")
	}
	for _, caller := range []string{
		"twoTries('Prepare')",
		"twoTries('Merge + Quality')",
		"twoTries(shard.id)",
		"twoTries('Lint')",
		"twoTries('Allure smoke')",
		`twoTries("stability run ${run}")`,
		"twoTries('reports')",
		"twoTries('release candidate')",
		"twoTries('Telegram')",
		"twoTries('CI summary')",
	} {
		if !strings.Contains(jf, caller) {
			t.Errorf("no %s: that node block does not retry on another node", caller)
		}
	}
	atom, ok := groovyFunc(jf, "quotedLabelAtom")
	if !ok || !strings.Contains(atom, `name.replace('\\', '\\\\').replace('"', '\\"')`) {
		t.Error("quotedLabelAtom does not quote and escape the node name for the label expression")
	}
}

// TestJenkinsfileRetryWaitBoundedWithFallback (task 008, R475): the second
// try's wait for a node has its OWN deadline -- RETRY_AGENT_MINUTES = 20 of
// queue wait, independent of the block's execution bound (blockBoundMinutes).
// A queue-deadline branch races the node ask (parallel, failFast): its timeout
// wraps only the wait for the acquired flag, never node() or the body, so an
// unschedulable exclusion label falls back after exactly the queue window --
// never queue-plus-execution -- and the body keeps the block's own bound
// inside the node once acquired. The exclusion label is tried first and falls
// back once to the plain label; if neither can be scheduled the helper fails
// naming the stage and both labels. The acquired flag tells a schedule
// timeout (never got a node) from a body that ran past the bound, so no
// second-try node() wait is unbounded. The covering node is the twoTries
// helper's second-try loop and blockBoundMinutes. Task 011 (R478) rewrote the
// labels pin: both labels are built by nodeLabel, which for a stability run
// also excludes its siblings' claimed phones
// (TestJenkinsfileStabilityDistinctPhones).
func TestJenkinsfileRetryWaitBoundedWithFallback(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile")
	if !strings.Contains(jf, "RETRY_AGENT_MINUTES = 20") {
		t.Error("RETRY_AGENT_MINUTES is not 20")
	}
	body, ok := groovyFunc(jf, "twoTries")
	if !ok {
		t.Fatal("the Jenkinsfile has no twoTries helper")
	}
	for _, w := range []string{
		"def bound = blockBoundMinutes(name)",
		"failFast: true",
		"node(label)",
		"def acquired = false",
		"acquired = true",
		"def labels = [nodeLabel(name, quotedLabelAtom(failedNode)), nodeLabel(name, '')]",
		"falling back to ' + labels[li + 1]",
		"error(name + ': no agent could be scheduled for the second try within ' + RETRY_AGENT_MINUTES + ' min on either ' + labels[0] + ' or ' + labels[1])",
		"if (acquired || !isTimeoutInterruption(err)) {",
	} {
		if !strings.Contains(body, w) {
			t.Errorf("twoTries lacks %q: the second-try node wait must be bounded with a plain-label fallback", w)
		}
	}
	// The queue window is never the execution bound plus the wait: the old
	// combined bound encloses node() and the body, so an unschedulable label
	// falls back only after queue-plus-execution minutes.
	if strings.Contains(body, "RETRY_AGENT_MINUTES + blockBoundMinutes") {
		t.Error("twoTries still combines the queue allowance with the execution bound: the queue wait needs its own deadline")
	}
	// The ask branch acquires the node and bounds only the body's execution;
	// the deadline branch bounds only the wait for the acquired flag.
	iAsk := strings.Index(body, "'node-ask':")
	iDeadline := strings.Index(body, "'queue-deadline':")
	if iAsk < 0 || iDeadline < 0 || iAsk >= iDeadline {
		t.Fatal("twoTries' second try does not race a node-ask branch against a queue-deadline branch")
	}
	ask := body[iAsk:iDeadline]
	for _, w := range []string{"node(label)", "acquired = true", "timeout(time: bound, unit: 'MINUTES')"} {
		if !strings.Contains(ask, w) {
			t.Errorf("the node-ask branch lacks %q", w)
		}
	}
	if strings.Index(ask, "acquired = true") >= strings.Index(ask, "timeout(time: bound, unit: 'MINUTES')") {
		t.Error("the execution bound must sit inside the node body, after acquisition -- it bounds execution, not the queue wait")
	}
	deadline := body[iDeadline:]
	if i := strings.Index(deadline, "done = true"); i >= 0 {
		deadline = deadline[:i]
	}
	for _, w := range []string{"timeout(time: RETRY_AGENT_MINUTES, unit: 'MINUTES')", "while (!acquired)", "sleep("} {
		if !strings.Contains(deadline, w) {
			t.Errorf("the queue-deadline branch lacks %q: it must bound the wait for a node alone", w)
		}
	}
	if strings.Contains(deadline, "node(") {
		t.Error("the queue deadline encloses a node ask: it must race the ask branch, never wrap it, so the queue window is RETRY_AGENT_MINUTES alone")
	}
	bound, ok := groovyFunc(jf, "blockBoundMinutes")
	if !ok {
		t.Fatal("the Jenkinsfile has no blockBoundMinutes helper")
	}
	for _, w := range []string{"return 120", "return 15", "return 30"} {
		if !strings.Contains(bound, w) {
			t.Errorf("blockBoundMinutes lacks %q: it mirrors the per-block infrastructure bounds", w)
		}
	}
}

// TestJenkinsfileRetryAbortVsTimeoutByCause (task 008, R475): Jenkins raises
// FlowInterruptedException for a user abort, a step timeout AND a lost
// agent, so the helper tells them apart by the interruption's cause -- a
// timeout (TimeoutStepExecution.ExceededTimeout) and a lost agent
// (ExecutorStepExecution.RemovedNodeCause) are retried, a user abort passes
// through unretried on both tries. getCauses() is not whitelisted in the
// default Groovy sandbox (RejectedAccessException), so the cause is read
// through getMessage(), which FlowInterruptedException overrides to join its
// causes' short descriptions (Throwable.getMessage IS whitelisted): the
// retryable causes' descriptions are fixed strings in the workflow plugins.
// The first error line is recorded BEFORE the abort decision, so a
// lost-agent interruption still lands in the retried-stages record. The
// covering nodes are retryableInterruption, isTimeoutInterruption,
// isUserAbort and the twoTries catch paths.
func TestJenkinsfileRetryAbortVsTimeoutByCause(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile")
	if strings.Contains(jf, ".getCauses()") {
		t.Error("the Jenkinsfile calls getCauses(): not whitelisted in the default Groovy sandbox (RejectedAccessException); read the cause through getMessage()")
	}
	body, ok := groovyFunc(jf, "twoTries")
	if !ok {
		t.Fatal("the Jenkinsfile has no twoTries helper")
	}
	if n := strings.Count(body, "if (isUserAbort(err)) {"); n < 2 {
		t.Errorf("twoTries rethrows a user abort on %d tries, want both", n)
	}
	if !strings.Contains(body, "error(name + ': its first try was interrupted (' + firstError + ')')") {
		t.Error("twoTries does not convert a first-try interruption (timeout or lost agent) into a retryable failure")
	}
	// A spent-try interruption (the second try's execution timeout or a lost
	// agent) becomes a normal block failure too: retry() and the final
	// reporting nodes' catchError(catchInterruptions: false) let a raw
	// interruption through, which would abort the build AFTER the Telegram
	// notification and the release candidate already reflect the green result.
	iSpent := strings.Index(body, "if (acquired || !isTimeoutInterruption(err)) {")
	iConv := strings.Index(body, "error(name + ': its second try was interrupted (' + firstLine(err) + ')')")
	if iSpent < 0 || iConv < 0 || iConv < iSpent {
		t.Error("twoTries does not convert a spent second-try interruption (execution timeout or lost agent) into a normal block failure inside the acquired/no-fallback branch: it would abort the build past the final reporting nodes' catchError")
	}
	// The first error is recorded before the abort decision: rethrowing a
	// lost-agent interruption first would leave the record's firstError empty.
	iFirst := strings.Index(body, "firstError = firstLine(err)")
	iAbort := strings.Index(body, "if (isUserAbort(err)) {")
	if iFirst < 0 || iAbort < 0 || iFirst >= iAbort {
		t.Error("twoTries decides the abort before recording firstError: a lost-agent retry would reach the record with an empty first error")
	}
	ri, ok := groovyFunc(jf, "retryableInterruption")
	if !ok {
		t.Fatal("the Jenkinsfile has no retryableInterruption helper")
	}
	for _, w := range []string{
		"org.jenkinsci.plugins.workflow.steps.FlowInterruptedException",
		"err.getMessage()",
		"'Timeout has been exceeded'",
		"'Agent was removed'",
		"'Timeout waiting for agent to come back'",
	} {
		if !strings.Contains(ri, w) {
			t.Errorf("retryableInterruption lacks %q: it must read the cause sandbox-safe and retry a timeout and a lost agent", w)
		}
	}
	to, ok := groovyFunc(jf, "isTimeoutInterruption")
	if !ok {
		t.Fatal("the Jenkinsfile has no isTimeoutInterruption helper")
	}
	for _, w := range []string{"err.getMessage()", "'Timeout has been exceeded'"} {
		if !strings.Contains(to, w) {
			t.Errorf("isTimeoutInterruption lacks %q: only an ExceededTimeout schedule timeout falls back to the plain label", w)
		}
	}
	ua, ok := groovyFunc(jf, "isUserAbort")
	if !ok || !strings.Contains(ua, "!retryableInterruption(err)") {
		t.Error("isUserAbort does not pass through only interruptions with no retryable cause")
	}
}

// TestJenkinsfileRetriedStagesReported (R475): a stage that passes only on
// its second try is recorded ONCE, when that try succeeds (stage, failed
// node, passed node, first error line), added to the build page, and written
// for the CI summary's Retried stages section -- not only a console echo.
// The second try's body receives that recovery as its argument, so the
// build's last node block ('CI summary'), which renders and archives the
// record inside its body, writes its OWN recovery into the record it
// publishes (retriedStagesText(ownRetry)). The covering nodes are twoTries'
// record append, body argument and addSummary, the post nodes' writeFile,
// retriedStagesText, and ci/retried-stages.sh (the one renderer
// ci/summary-page.sh embeds).
func TestJenkinsfileRetriedStagesReported(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile")
	if !strings.Contains(jf, "@Field def retriedStages = []") {
		t.Error("the Jenkinsfile has no retriedStages record")
	}
	body, ok := groovyFunc(jf, "twoTries")
	if !ok {
		t.Fatal("the Jenkinsfile has no twoTries helper")
	}
	if !strings.Contains(body, "retriedStages << [stage: name, failedNode: failedNode, passedNode: passedNode, firstError: firstError]") {
		t.Error("twoTries does not record the retried stage with its failed/passed nodes and first error")
	}
	// The append sits AFTER the second try's body succeeds: only a try that
	// passes is a recovery, and it is recorded once.
	iBody := strings.LastIndex(body, "ioExclusion(name) { body([stage: name")
	iAppend := strings.Index(body, "retriedStages << [stage: name")
	if iBody < 0 || iAppend < 0 || iAppend <= iBody {
		t.Error("twoTries does not append the recovery after the second try's body succeeds: a failed retry would leave a false recovery")
	}
	// The second try's body receives the recovery as its argument (the first
	// try's receives null): the 'CI summary' node renders and archives the
	// record inside its body, so its own recovery reaches the published page
	// and the archived record through that argument, not a second pass.
	if !strings.Contains(body, "ioExclusion(name) { body([stage: name, failedNode: failedNode, passedNode: passedNode, firstError: firstError]) }") {
		t.Error("twoTries does not hand the second try's body its own recovery (stage, failed node, passed node, first error): the publishing block's recovery would never reach the page it renders")
	}
	if !strings.Contains(body, "ioExclusion(name) { body(null) }") {
		t.Error("twoTries does not pass null to the first try's body: a first try is no recovery")
	}
	if !strings.Contains(body, "addSummary(") {
		t.Error("twoTries does not add the retried stage to the build page")
	}
	_, post, ok := strings.Cut(jf, "\n  post {")
	if !ok {
		t.Fatal("Jenkinsfile has no pipeline-level post { } block")
	}
	if !strings.Contains(post, "writeFile file: 'ci-results/retried-stages.txt', text: retriedStagesText()") {
		t.Error("no post node writes the retried-stages record for the CI summary")
	}
	txt, ok := groovyFunc(jf, "retriedStagesText")
	if !ok {
		t.Fatal("the Jenkinsfile has no retriedStagesText helper")
	}
	if !strings.Contains(txt, "r.stage + '\\t' + r.failedNode + '\\t' + r.passedNode + '\\t' + r.firstError") {
		t.Error("retriedStagesText does not emit stage/failed/passed/first-error fields")
	}
	if !strings.Contains(jf, "def retriedStagesText(Map ownRetry = null)") || !strings.Contains(txt, "retriedStages + [ownRetry]") {
		t.Error("retriedStagesText does not emit the calling block's own second-try recovery beside the settled list: the publishing block's recovery would be missing from the record it renders and archives")
	}
	renderer := readRepoFile(t, "ci", "retried-stages.sh")
	for _, w := range []string{"<h2>Retried stages</h2>", "(none: every stage passed on its first try)"} {
		if !strings.Contains(renderer, w) {
			t.Errorf("ci/retried-stages.sh lacks %q: the retried-stages record must reach the CI summary", w)
		}
	}
	page := readRepoFile(t, "ci", "summary-page.sh")
	if !strings.Contains(page, `sh "$here/retried-stages.sh" "$outdir/retried-stages.txt"`) {
		t.Error("ci/summary-page.sh does not render the Retried stages section through ci/retried-stages.sh: the section must have one renderer")
	}
}

// TestJenkinsfileSummaryPublishedOnceFromSettledRecord (R475): the CI summary
// page is generated ONCE, from the settled retried-stages record, by the
// build's LAST node block -- twoTries('CI summary') in post { cleanup },
// after Telegram -- which unstashes the merged results and the reports
// node's ci-summary inputs, writes the settled record plus its own
// second-try recovery (the ownRetry argument twoTries hands the body),
// renders the page (ci/summary-page.sh), archives the record and publishes
// the page. The reports node builds the inputs and archives the record as it
// stands at reports time; it never publishes the CI summary. There is no
// publish-then-refresh second pass. The covering nodes are post { cleanup }'s
// 'CI summary' block, the reports node's writeFile and stash, and
// ci/summary-page.sh.
func TestJenkinsfileSummaryPublishedOnceFromSettledRecord(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile")
	if n := strings.Count(jf, "reportName: 'CI summary'"); n != 1 {
		t.Errorf("%d CI-summary publications: the page is published once, from the settled record", n)
	}
	_, post, ok := strings.Cut(jf, "\n  post {")
	if !ok {
		t.Fatal("Jenkinsfile has no pipeline-level post { } block")
	}
	always, _, ok := strings.Cut(post, "\n    success {")
	if !ok {
		t.Fatal("post { always } is not followed by post { success }")
	}
	if strings.Contains(always, "reportName: 'CI summary'") {
		t.Error("the reports node publishes the CI summary: the page must be generated once, after every node block settles")
	}
	if !strings.Contains(always, "writeFile file: 'ci-results/retried-stages.txt', text: retriedStagesText()") {
		t.Error("the reports node does not write the record it archives: a build whose later publishing nodes fail still carries an archived retry record")
	}
	if !strings.Contains(always, "stash name: 'ci-summary', includes: 'ci-summary/**'") {
		t.Error("the reports node does not stash ci-summary: the final node would have no report inputs to render the page from")
	}
	_, cleanup, ok := strings.Cut(post, "\n    cleanup {")
	if !ok {
		t.Fatal("Jenkinsfile has no post { cleanup } block")
	}
	// Bound the block: post runs to EOF, and the helpers after the pipeline
	// mention these steps in their own comments.
	cleanup, _, ok = strings.Cut(cleanup, "\n    }\n  }\n}")
	if !ok {
		t.Fatal("post { cleanup } is not closed before the pipeline's end")
	}
	iTelegram := strings.Index(cleanup, "twoTries('Telegram')")
	iSummary := strings.Index(cleanup, "twoTries('CI summary')")
	if iTelegram < 0 || iSummary < 0 {
		t.Fatal("post { cleanup } lacks the Telegram message or the CI-summary node")
	}
	if iTelegram >= iSummary {
		t.Error("the CI summary node must run after Telegram: the record is settled only once every other node block finishes")
	}
	if strings.Contains(cleanup, "} finally {") {
		t.Error("post { cleanup } wraps a node in a finally: the publication is a plain node block after Telegram, not a failure-path hook")
	}
	summary := cleanup[iSummary:]
	for _, w := range []string{
		"twoTries('CI summary') { ownRetry ->",
		"unstash 'merged'",
		"unstash 'ci-summary'",
		"writeFile file: 'ci-results/retried-stages.txt', text: retriedStagesText(ownRetry)",
		`sh 'ci/summary-page.sh "$DECK_CI_OUT" ci-summary'`,
		"archiveArtifacts artifacts: 'ci-results/retried-stages.txt, ci-summary/**'",
		"reportName: 'CI summary'",
	} {
		if !strings.Contains(summary, w) {
			t.Errorf("the CI-summary node lacks %q: it must render the page once from the settled record plus its own recovery, archive the record and publish", w)
		}
	}
	report := readRepoFile(t, "ci", "jenkins-report.sh")
	if strings.Contains(report, "index.html") {
		t.Error("ci/jenkins-report.sh renders the CI summary page: the page is generated once, by ci/summary-page.sh from the settled record")
	}
}

// TestJenkinsfileFinalReportingNodesKeepTheResultFinal (R479/R480, cure-01-02-2):
// the one Telegram notification and the release candidate must agree with the
// FINAL build result, even when the final summary work cannot run or complete.
// The release candidate is decided in post { success }; the Telegram message
// and the CI summary are the build's final reporting nodes in post { cleanup },
// after it. Each is wrapped in catchError(buildResult: 'SUCCESS',
// catchInterruptions: false) so a failure of either is reported but can never
// worsen the result -- nothing after post { success } changes it, so the
// candidate's eligibility and the notification both reflect the final result.
// An execution timeout or lost agent on a spent try reaches these wrappers as
// a normal block failure (twoTries converts it, see
// TestJenkinsfileRetryAbortVsTimeoutByCause), so catchInterruptions: false
// lets only a user abort through. The settled
// order (Telegram before CI summary) is preserved so the summary still renders
// once from the settled record. The covering nodes are post { success }'s
// release candidate and post { cleanup }'s twoTries('Telegram') and
// twoTries('CI summary') catchError wrappers.
func TestJenkinsfileFinalReportingNodesKeepTheResultFinal(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile")
	_, post, ok := strings.Cut(jf, "\n  post {")
	if !ok {
		t.Fatal("Jenkinsfile has no pipeline-level post { } block")
	}
	// The release-candidate decision sits in post { success }, before cleanup.
	_, afterSuccess, ok := strings.Cut(post, "\n    success {")
	if !ok {
		t.Fatal("post { always } is not followed by post { success }")
	}
	successBlock, _, ok := strings.Cut(afterSuccess, "\n    cleanup {")
	if !ok {
		t.Fatal("post { success } is not followed by post { cleanup }")
	}
	if !strings.Contains(successBlock, "twoTries('release candidate')") {
		t.Error("the release candidate is not decided in post { success }: its eligibility must be fixed before the final reporting nodes run")
	}
	_, cleanup, ok := strings.Cut(post, "\n    cleanup {")
	if !ok {
		t.Fatal("Jenkinsfile has no post { cleanup } block")
	}
	cleanup, _, ok = strings.Cut(cleanup, "\n    }\n  }\n}")
	if !ok {
		t.Fatal("post { cleanup } is not closed before the pipeline's end")
	}
	// Each final reporting node is wrapped in a catchError that cannot worsen
	// the result and lets a user abort through.
	for _, node := range []string{"twoTries('Telegram')", "twoTries('CI summary')"} {
		i := strings.Index(cleanup, node)
		if i < 0 {
			t.Fatalf("post { cleanup } lacks %s", node)
		}
		j := strings.LastIndex(cleanup[:i], "catchError(")
		if j < 0 {
			t.Errorf("%s is not wrapped in catchError: its failure could change the final result after the release candidate was decided and the notification sent", node)
			continue
		}
		wrap := cleanup[j:i]
		if !strings.Contains(wrap, "buildResult: 'SUCCESS'") {
			t.Errorf("%s's catchError does not keep buildResult SUCCESS: a failure of the final reporting node could worsen the result the notification and candidate already reflect", node)
		}
		if !strings.Contains(wrap, "catchInterruptions: false") {
			t.Errorf("%s's catchError does not set catchInterruptions: false: a user abort must pass through, not be swallowed into a green result", node)
		}
	}
	// The settled order is preserved: Telegram before the CI summary, so the
	// summary still renders once from the settled record.
	iT := strings.Index(cleanup, "twoTries('Telegram')")
	iS := strings.Index(cleanup, "twoTries('CI summary')")
	if iT >= iS {
		t.Error("the CI summary node must still run after Telegram: the record is settled only once every other node block finishes")
	}
}

// TestJenkinsfileStageBounds: infrastructure bounds cap the harness, never a
// test's assertion -- at most 30 min per gate shard and per Lint / Allure
// smoke lane, 30 on Prepare and Merge + Quality, 120 on Stability, and the
// pipeline ceiling of 200. The per-block bound lives INSIDE twoTries and
// applies to each try separately (blockBoundMinutes): no stage or factory
// timeout encloses the helper, so an outer bound can never interrupt the
// retry before its own queue window (RETRY_AGENT_MINUTES) and execution bound
// are spent. The only literal-minute timeout left in the file is the ceiling.
func TestJenkinsfileStageBounds(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile")
	if !strings.Contains(jf, "timeout(time: 200, unit: 'MINUTES')") {
		t.Error("the pipeline ceiling is not 200 minutes")
	}
	bound, ok := groovyFunc(jf, "blockBoundMinutes")
	if !ok {
		t.Fatal("the Jenkinsfile has no blockBoundMinutes helper")
	}
	for _, w := range []string{"return 120", "return 15", "return 30"} {
		if !strings.Contains(bound, w) {
			t.Errorf("blockBoundMinutes lacks %q: the per-block bounds are 120 Stability / 15 Allure smoke / 30 else", w)
		}
	}
	two, ok := groovyFunc(jf, "twoTries")
	if !ok {
		t.Fatal("the Jenkinsfile has no twoTries helper")
	}
	if n := strings.Count(two, "timeout(time: bound, unit: 'MINUTES')"); n < 2 {
		t.Errorf("twoTries applies the block's own bound on %d tries, want both", n)
	}
	for _, f := range []string{"shardBranch", "lintBranch", "allureSmokeBranch", "stabilityRunBranch"} {
		body, ok := groovyFunc(jf, f)
		if !ok {
			t.Errorf("the Jenkinsfile has no %s factory", f)
			continue
		}
		if strings.Contains(body, "timeout(") {
			t.Errorf("%s wraps twoTries in its own timeout: an outer bound would interrupt the retry before its own deadline; the block's bound lives inside twoTries, per try", f)
		}
	}
	for _, s := range []string{"Prepare", "Merge + Quality"} {
		body, ok := jenkinsStage(jf, s)
		if !ok {
			t.Errorf("the Jenkinsfile has no %s stage", s)
			continue
		}
		if strings.Contains(body, "timeout(") {
			t.Errorf("the %s stage wraps twoTries in its own timeout: an outer bound would interrupt the retry before its own deadline", s)
		}
	}
	for _, m := range timeoutRE.FindAllStringSubmatch(jf, -1) {
		if m[1] != "200" {
			t.Errorf("a literal %s-minute timeout survives outside twoTries' per-try bounds and the 200-minute ceiling", m[1])
		}
	}
}

// TestJenkinsfilePerNodeIoSlots (task 009, R476): per-node contention
// exclusion. Two ephemeral lockable slots per node (deck-io-<NODE_NAME>-0/-1),
// named by NODE_NAME and never build-wide, shared across builds and jobs. The
// exclusive class -- the plan's features-NN shards and Stability runs 1-3 --
// holds BOTH slots in one lock step; the shared class -- the plan's unit-NN
// shards, Lint and Allure smoke -- holds ONE (the slot its executor names, so
// two shared stages still share a phone). The lock is taken inside the node
// block: ioExclusion wraps the body on both twoTries tries. The covering nodes
// are ioSlotCount, ioExclusion and the twoTries node bodies.
func TestJenkinsfilePerNodeIoSlots(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile")
	if !strings.Contains(jf, "IO_SLOTS = 2") {
		t.Error("IO_SLOTS is not 2: the per-node exclusion has two slots")
	}
	count, ok := groovyFunc(jf, "ioSlotCount")
	if !ok {
		t.Fatal("the Jenkinsfile has no ioSlotCount helper")
	}
	excl, ok := groovyFunc(jf, "ioExclusion")
	if !ok {
		t.Fatal("the Jenkinsfile has no ioExclusion helper")
	}
	// The exclusive branch returns IO_SLOTS (both slots) for features shards
	// and stability runs; the shared branch returns 1 for unit shards, Lint
	// and Allure smoke.
	iExcl := strings.Index(count, "return IO_SLOTS")
	iShared := strings.Index(count, "return 1")
	if iExcl < 0 || iShared < 0 || iExcl >= iShared {
		t.Fatal("ioSlotCount does not return IO_SLOTS for the exclusive class before 1 for the shared class")
	}
	for _, w := range []string{"/features-[0-9]+/", "/stability run [0-9]+/"} {
		if !strings.Contains(count[:iExcl], w) {
			t.Errorf("ioSlotCount's exclusive branch lacks %q: features shards and stability runs hold both slots", w)
		}
	}
	for _, w := range []string{"/unit-[0-9]+/", "'Lint'", "'Allure smoke'"} {
		if !strings.Contains(count[iExcl:iShared], w) {
			t.Errorf("ioSlotCount's shared branch lacks %q: unit shards, Lint and Allure smoke hold one slot", w)
		}
	}
	// The plan's real shard ids fall in the right class, and Stability runs
	// 1-3 match the exclusive pattern.
	var plan struct {
		Shards []struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
		} `json:"shards"`
	}
	if err := json.Unmarshal([]byte(readRepoFile(t, "ci", "shard-plan.json")), &plan); err != nil {
		t.Fatalf("parse ci/shard-plan.json: %v", err)
	}
	featRE := regexp.MustCompile(`^features-[0-9]+$`)
	unitRE := regexp.MustCompile(`^unit-[0-9]+$`)
	nFeat, nUnit := 0, 0
	for _, s := range plan.Shards {
		switch s.Kind {
		case "features":
			nFeat++
			if !featRE.MatchString(s.ID) {
				t.Errorf("plan features shard %q does not match the exclusive pattern features-[0-9]+", s.ID)
			}
		case "unit":
			nUnit++
			if !unitRE.MatchString(s.ID) {
				t.Errorf("plan unit shard %q does not match the shared pattern unit-[0-9]+", s.ID)
			}
		}
	}
	if nFeat == 0 || nUnit == 0 {
		t.Errorf("ci/shard-plan.json names %d features and %d unit shards: both classes must be present", nFeat, nUnit)
	}
	stabRE := regexp.MustCompile(`^stability run [0-9]+$`)
	for _, n := range []string{"1", "2", "3"} {
		if !stabRE.MatchString("stability run " + n) {
			t.Errorf("stability run %s does not match the exclusive pattern stability run [0-9]+", n)
		}
	}
	if !strings.Contains(jf, `twoTries("stability run ${run}")`) {
		t.Error("stabilityRunBranch does not call twoTries with the stability-run name ioSlotCount classifies")
	}
	// The slots are named by NODE_NAME, never build-wide.
	if !strings.Contains(excl, "'deck-io-' + env.NODE_NAME + '-'") {
		t.Error("ioExclusion does not name the slots deck-io-<NODE_NAME>-: they must be per-node")
	}
	if strings.Contains(excl, "BUILD_NUMBER") || strings.Contains(excl, "BUILD_TAG") {
		t.Error("ioExclusion names the slots by BUILD_NUMBER/BUILD_TAG: they must be per-node, never build-wide")
	}
	// Exclusive: both slots in ONE lock step (slot 0 plus the rest via extra).
	if !strings.Contains(excl, "lock(resource: slot + 0, extra: rest)") {
		t.Error("the exclusive class does not lock both slots in one lock step (resource + extra)")
	}
	if !strings.Contains(excl, "rest << [resource: slot + i]") {
		t.Error("ioExclusion does not build the extra slots from the same per-node prefix")
	}
	// Shared: a single slot, the one the executor names.
	if !strings.Contains(excl, "lock(resource: slot + (((env.EXECUTOR_NUMBER ?: '0') as int) % IO_SLOTS))") {
		t.Error("the shared class does not lock a single executor-named slot")
	}
	// The lock is taken inside the node block: ioExclusion wraps the body on
	// both tries of twoTries, and reads NODE_NAME (set only inside a node).
	two, ok := groovyFunc(jf, "twoTries")
	if !ok {
		t.Fatal("the Jenkinsfile has no twoTries helper")
	}
	if n := strings.Count(two, "ioExclusion(name) { body("); n != 2 {
		t.Errorf("twoTries wraps the body in ioExclusion on %d tries, want both: the lock is taken inside the node block", n)
	}
	if !strings.Contains(excl, "env.NODE_NAME") {
		t.Error("ioExclusion does not read NODE_NAME: the lock must be taken inside the node block")
	}
}

// TestJenkinsfileWorkspaceCleanup (task 010, R477, deck-37): every node
// block leaves no workspace behind, and never touches another block's. Both
// twoTries node bodies wrap the stage body in try/finally and the finally
// calls cleanWorkspace(name), so the cleanup runs on pass, failure and abort
// alike -- on the first try's node and on the retry's node. That covers
// every node the build allocates, including the top-level post's controller
// nodes (reports, release candidate, Telegram, CI summary), which run through the same
// helper and ask for no node of their own. cleanWorkspace deletes ONLY this
// block's own allocation: $WORKSPACE is exactly the workspace Jenkins leased
// to it (the base name, or @2/@3 when a concurrent block on the same agent
// holds the base), so a block whose own lease is @2 already has it in
// $WORKSPACE. The @libs sibling goes through one sh step and then the
// workspace itself and its @tmp sibling through deleteDir() file operations
// AFTER that step completed -- the durable-task controller fails a running
// sh step whose workspace directory disappears mid-step ("missing
// workspace"), so no shell step may delete the workspace it runs in. It must
// NEVER delete $WORKSPACE@2 or $WORKSPACE@2@tmp: on a shared agent that
// sibling is another concurrent node block's live workspace (build #187:
// unit-03's cleanup removed features-03's deck_ci_main@2 mid-run). The
// per-agent caches (the deck-go-cache-jenkins Docker volume,
// ~/.cache/deck-allure) are never named, and a cleanup that cannot finish
// echoes that and never fails the build. The covering nodes are
// cleanWorkspace and the twoTries node bodies' finally.
func TestJenkinsfileWorkspaceCleanup(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile")
	clean, ok := groovyFunc(jf, "cleanWorkspace")
	if !ok {
		t.Fatal("the Jenkinsfile has no cleanWorkspace helper: no node block cleans its workspace")
	}
	// The deleted paths are this block's OWN allocation: the @libs sibling
	// through sh, the workspace itself and @tmp through deleteDir() file
	// operations, in that order -- the sh step must complete before the
	// workspace it runs in is deleted. $WORKSPACE is exactly the lease Jenkins
	// gave this block (base, or @2/@3 on a shared agent), so its own @2 lease
	// is already covered by deleteDir().
	iSh := strings.Index(clean, `sh 'rm -rf "$WORKSPACE@libs"'`)
	iDel := strings.Index(clean, "deleteDir()")
	iTmp := strings.Index(clean, "dir(env.WORKSPACE + '@tmp') {")
	if iSh < 0 {
		t.Error(`cleanWorkspace lacks the sh removal of "$WORKSPACE@libs": the block's own @libs sibling must go`)
	}
	// Ownership (the build #187 regression): $WORKSPACE@2 and $WORKSPACE@2@tmp
	// are a DIFFERENT lease on a shared agent -- another concurrent node
	// block's live workspace. The cleanup must never name or delete them.
	if strings.Contains(clean, "$WORKSPACE@2") {
		t.Error("cleanWorkspace deletes $WORKSPACE@2: on a shared agent that sibling is another node block's live workspace and must be preserved; a block whose own lease is @2 already has it in $WORKSPACE")
	}
	if iDel < 0 || !strings.Contains(clean[iDel:], "deleteDir()") {
		t.Error("cleanWorkspace does not deleteDir() the workspace itself")
	}
	if iTmp < 0 || !strings.Contains(clean[iTmp:], "deleteDir()") {
		t.Error("cleanWorkspace does not deleteDir() the workspace's @tmp sibling (dir(env.WORKSPACE + '@tmp'))")
	}
	if iSh < 0 || iDel < 0 || iTmp < 0 || iSh >= iDel || iDel >= iTmp {
		t.Error("the cleanup order is wrong: the sh step removes the siblings first, then deleteDir() the workspace, then @tmp -- a running sh step whose workspace disappears mid-step fails (missing workspace)")
	}
	// Every rm target is this block's own workspace-derived sibling: no
	// cache, home or absolute path is ever deleted, no shell step deletes the
	// workspace it is running in, and no target is the @2 sibling another
	// block may lease.
	for _, m := range regexp.MustCompile(`rm -rf ([^\n']+)`).FindAllStringSubmatch(clean, -1) {
		for _, f := range strings.Fields(m[1]) {
			if !strings.HasPrefix(f, `"$WORKSPACE@`) {
				t.Errorf("cleanWorkspace's sh deletes %q: only the block's own workspace siblings may go through sh; the workspace itself goes through deleteDir() after the step completes", f)
			}
			if strings.Contains(f, "@2") {
				t.Errorf("cleanWorkspace's sh deletes %q: the @2 sibling may be another node block's live workspace on a shared agent and must be preserved", f)
			}
		}
	}
	// The per-agent caches live outside the workspace and survive: the
	// cleanup never names the Go cache volume or the Allure cache.
	for _, bad := range []string{"deck-go-cache-jenkins", ".cache/deck-allure", "docker volume"} {
		if strings.Contains(clean, bad) {
			t.Errorf("cleanWorkspace mentions %q: the per-agent caches are never removed", bad)
		}
	}
	// A cleanup that cannot finish says so and never fails the build.
	if !strings.Contains(clean, "} catch (err) {") || !strings.Contains(clean, "could not clean its workspace") {
		t.Error("cleanWorkspace does not catch its failure and echo it: a cleanup that cannot finish must never fail the build")
	}
	// Both twoTries node bodies carry the cleanup in finally, after the body:
	// the first try's node and the retry's node, pass, fail or abort.
	two, ok := groovyFunc(jf, "twoTries")
	if !ok {
		t.Fatal("the Jenkinsfile has no twoTries helper")
	}
	fiRE := regexp.MustCompile(`finally \{\s*cleanWorkspace\(name\)\s*\}`)
	fis := fiRE.FindAllStringIndex(two, -1)
	if len(fis) != 2 {
		t.Fatalf("twoTries carries %d finally cleanWorkspace blocks, want both node bodies (first try and retry)", len(fis))
	}
	iFirstNode := strings.Index(two, "node(nodeLabel(name, '')) {")
	iSecondNode := strings.Index(two, "node(label) {")
	if iFirstNode < 0 || iSecondNode < 0 || iFirstNode >= fis[0][0] || fis[0][1] >= iSecondNode || iSecondNode >= fis[1][0] {
		t.Error("the finally cleanWorkspace blocks are not inside the two node bodies: each node block must clean its own workspace")
	}
	// The cleanup follows the stage body (ioExclusion) on each try, so a
	// shard's stash / the reports' archives happen before the deletion.
	bodies := regexp.MustCompile(`ioExclusion\(name\) \{ body\(`).FindAllStringIndex(two, -1)
	if len(bodies) != 2 || bodies[0][1] >= fis[0][0] || bodies[1][1] >= fis[1][0] || bodies[1][0] <= iSecondNode {
		t.Error("a node body does not run ioExclusion before its finally cleanWorkspace: the cleanup must follow the body")
	}
	// The top-level post's controller nodes carry the same cleanup: they run
	// through twoTries (whose finally cleans) and ask for no node of their own.
	// Brace-match the post block itself: the helpers below the pipeline
	// (twoTries) own node() calls that are not post's.
	iPost := strings.Index(jf, "\n  post {")
	if iPost < 0 {
		t.Fatal("Jenkinsfile has no pipeline-level post { } block")
	}
	depth := 0
	end := -1
	for j := iPost + len("\n  post "); j < len(jf); j++ {
		switch jf[j] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				end = j
			}
		}
		if end >= 0 {
			break
		}
	}
	if end < 0 {
		t.Fatal("the post block has no closing brace")
	}
	post := jf[iPost:end]
	for _, caller := range []string{"twoTries('reports')", "twoTries('release candidate')", "twoTries('Telegram')", "twoTries('CI summary')"} {
		if !strings.Contains(post, caller) {
			t.Errorf("the top-level post lacks %s: that controller node does not carry the workspace cleanup", caller)
		}
	}
	if strings.Contains(post, "node(") {
		t.Error("a post node bypasses twoTries: it would not carry the finally cleanup")
	}
}

// TestJenkinsfileFixedStageView (task 007, R474 part 2): every stage any
// build can run is declared in one fixed order -- Prepare, the plan's shards
// in plan order, Lint, Allure smoke, Stability runs 1-3, Merge + Quality --
// on every build, stage() each branch's first step before it asks for a
// node, and a stage outside this build's scope (Prepare failed, the extended
// lane off, ONLY_STAGES) still appears with a body that echoes why it was
// skipped. The covering node is the Gate map and the branch factories.
func TestJenkinsfileFixedStageView(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile")
	gate, ok := jenkinsStage(jf, "Gate")
	if !ok {
		t.Fatal("the Jenkinsfile has no Gate stage")
	}
	// One fixed declaration order (task 011, R478): the three Stability runs
	// at the head, then the plan's shards, then Lint, then Allure smoke --
	// never reordered by scope. The covering node is the Gate map's
	// declaration loop.
	shards := strings.Index(gate, "for (int i = 0; i < declared.size(); i++)")
	lint := strings.Index(gate, "branches['Lint'] =")
	smoke := strings.Index(gate, "branches['Allure smoke'] =")
	stab := strings.Index(gate, "for (int n = 1; n <= 3; n++)")
	if shards < 0 || lint < 0 || smoke < 0 || stab < 0 || stab >= shards || shards >= lint || lint >= smoke {
		t.Errorf("the Gate map does not declare Stability runs 1-3, shards, Lint, Allure smoke in that fixed order (indices %d %d %d %d)", stab, shards, lint, smoke)
	}
	// Every lane and run is declared unconditionally: scope decides only
	// whether the branch runs or skips, never whether it is declared.
	for _, w := range []string{
		"branches['Lint'] = whyLint ? skippedBranch('Lint', whyLint) : lintBranch()",
		"branches['Allure smoke'] = whySmoke ? skippedBranch('Allure smoke', whySmoke) : allureSmokeBranch()",
		`branches["Stability run ${n}".toString()] = whyRun ? skippedBranch("Stability run ${n}".toString(), whyRun) : stabilityRunBranch(n)`,
	} {
		if !strings.Contains(gate, w) {
			t.Errorf("the Gate map lacks the unconditional declaration %q", w)
		}
	}
	// stage() is every branch's first step, before catchError, timeout or the
	// node ask, so the stages are created in the map's order, never in the
	// order agents come free.
	firstStep := regexp.MustCompile(`return \{\s*stage\(`)
	for _, f := range []string{"shardBranch", "lintBranch", "allureSmokeBranch", "stabilityRunBranch", "skippedBranch"} {
		body, ok := groovyFunc(jf, f)
		if !ok {
			t.Errorf("the Jenkinsfile has no %s factory", f)
			continue
		}
		if !firstStep.MatchString(body) {
			t.Errorf("%s does not reach stage() as its first step", f)
		}
		if strings.Contains(body, "node(") {
			t.Errorf("%s asks for a node itself; twoTries owns the node ask after stage()", f)
		}
	}
	// A skipped stage's body names its reason.
	skip, ok := groovyFunc(jf, "skippedBranch")
	if !ok || !strings.Contains(skip, "echo 'skipped: not in this build\\'s scope (' + why + ')'") {
		t.Error("a skipped stage's body does not echo why it was skipped")
	}
	oos, ok := groovyFunc(jf, "outOfScope")
	if !ok {
		t.Fatal("the Jenkinsfile has no outOfScope helper")
	}
	for _, w := range []string{"'Prepare failed'", "'the extended lane is off (nightly or EXTENDED)'", "'ONLY_STAGES does not select it'"} {
		if !strings.Contains(oos, w) {
			t.Errorf("outOfScope never names the skip reason %s", w)
		}
	}
	// Merge + Quality echoes its skip reason before it asks for a node.
	merge, _ := jenkinsStage(jf, "Merge + Quality")
	iPrep := strings.Index(merge, "echo 'skipped: Prepare failed, nothing to merge'")
	iOnly := strings.Index(merge, "echo 'skipped: ONLY_STAGES selects a partial build")
	iNode := strings.Index(merge, "twoTries('Merge + Quality')")
	if iPrep < 0 || iOnly < 0 || iNode < 0 || iPrep > iNode || iOnly > iNode {
		t.Error("Merge + Quality does not echo its skip reason before asking for a node")
	}
}

// TestJenkinsfileOnlyStagesSelection (task 007, R474 part 2): ONLY_STAGES
// (comma/space separated) selects shard ids, the selections unit/features,
// lane ids and the groups gate/extended; a name no stage answers to fails
// the build naming it; and a partial build never merges, never gates and
// never writes release-candidate.json. The resolution cases below run the
// pinned stageSelected algorithm (empty selects all, else any answered name
// matches) over the names the Gate map declares for each stage, modelling
// Groovy's String/GString distinction: List.contains uses String.equals,
// which never matches an interpolated GString, so a lane id declared
// without .toString() selects nothing however ONLY_STAGES spells it.
func TestJenkinsfileOnlyStagesSelection(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile")
	if !strings.Contains(jf, "string(name: 'ONLY_STAGES', defaultValue: ''") {
		t.Error("the ONLY_STAGES string parameter is missing or not empty by default")
	}
	split, ok := groovyFunc(jf, "splitWords")
	if !ok || !strings.Contains(split, `v.split(/[\s,]+/)`) {
		t.Error("splitWords does not split ONLY_STAGES on commas and spaces")
	}
	only, ok := groovyFunc(jf, "onlyStages")
	if !ok || !strings.Contains(only, "splitWords(params.ONLY_STAGES ?: '')") {
		t.Error("onlyStages does not read the ONLY_STAGES parameter")
	}
	sel, ok := groovyFunc(jf, "stageSelected")
	if !ok {
		t.Fatal("the Jenkinsfile has no stageSelected helper")
	}
	for _, w := range []string{"if (only.isEmpty()) {", "only.contains(names[i])"} {
		if !strings.Contains(sel, w) {
			t.Errorf("stageSelected lacks %q: empty selects all, else any answered name matches", w)
		}
	}
	// The names each stage answers to, exactly as the Gate map declares them.
	gate, _ := jenkinsStage(jf, "Gate")
	for _, w := range []string{
		"outOfScope([declared[i].id, declared[i].kind, 'gate'], false)",
		"outOfScope(['lint', 'gate'], false)",
		"outOfScope(['allure-smoke', 'gate'], false)",
		`outOfScope(["stability-${n}".toString(), 'stability', 'extended'], true)`,
	} {
		if !strings.Contains(gate, w) {
			t.Errorf("the Gate map lacks the selection names %q", w)
		}
	}
	// Read the stability id token the Gate map actually declares: only a
	// plain String (interpolation closed by .toString()) can match a parsed
	// selector through List.contains. The resolution cases below carry this
	// as a GString flag, so an interpolated id without .toString() fails
	// them exactly as it fails at runtime.
	stabTok := regexp.MustCompile(`outOfScope\(\[("stability-\$\{n\}"(?:\.toString\(\))?), 'stability', 'extended'\], true\)`).FindStringSubmatch(gate)
	if stabTok == nil {
		t.Fatal("the Gate map does not declare the stability runs' selection names")
	}
	stabPlain := strings.HasSuffix(stabTok[1], ".toString()")
	var plan struct {
		Shards []struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
		} `json:"shards"`
	}
	if err := json.Unmarshal([]byte(readRepoFile(t, "ci", "shard-plan.json")), &plan); err != nil {
		t.Fatalf("parse ci/shard-plan.json: %v", err)
	}
	if len(plan.Shards) == 0 {
		t.Fatal("ci/shard-plan.json names no shards")
	}
	type selName struct {
		text    string
		gstring bool // interpolated without .toString(): contains never matches
	}
	type stage struct {
		name  string
		names []selName
	}
	var stages []stage
	var unitIDs, featureIDs, gateNames []string
	for _, s := range plan.Shards {
		stages = append(stages, stage{s.ID, []selName{{text: s.ID}, {text: s.Kind}, {text: "gate"}}})
		gateNames = append(gateNames, s.ID)
		if s.Kind == "unit" {
			unitIDs = append(unitIDs, s.ID)
		} else {
			featureIDs = append(featureIDs, s.ID)
		}
	}
	stages = append(stages, stage{"Lint", []selName{{text: "lint"}, {text: "gate"}}}, stage{"Allure smoke", []selName{{text: "allure-smoke"}, {text: "gate"}}})
	gateNames = append(gateNames, "Lint", "Allure smoke")
	var extNames []string
	for n := 1; n <= 3; n++ {
		name := fmt.Sprintf("Stability run %d", n)
		stages = append(stages, stage{name, []selName{{text: fmt.Sprintf("stability-%d", n), gstring: !stabPlain}, {text: "stability"}, {text: "extended"}}})
		extNames = append(extNames, name)
	}
	// The pinned stageSelected algorithm, applied to the declared names.
	resolve := func(only string) []string {
		words := strings.Fields(strings.ReplaceAll(only, ",", " "))
		var got []string
		for _, s := range stages {
			if len(words) == 0 {
				got = append(got, s.name)
				continue
			}
			for _, n := range s.names {
				if !n.gstring && slices.Contains(words, n.text) {
					got = append(got, s.name)
					break
				}
			}
		}
		return got
	}
	for _, c := range []struct {
		only string
		want []string
	}{
		{"unit", unitIDs},
		{"features", featureIDs},
		{"gate", gateNames},
		{"extended", extNames},
		{plan.Shards[0].ID, []string{plan.Shards[0].ID}},
		{"lint", []string{"Lint"}},
		{plan.Shards[0].ID + ",lint", []string{plan.Shards[0].ID, "Lint"}},
		{"stability-1", []string{"Stability run 1"}},
		{"stability-2", []string{"Stability run 2"}},
		{"stability-3", []string{"Stability run 3"}},
		{"stability", extNames},
	} {
		if got := resolve(c.only); !slices.Equal(got, c.want) {
			t.Errorf("ONLY_STAGES=%q selects %v, want %v", c.only, got, c.want)
		}
	}
	// A name no stage answers to fails the build naming it, in Prepare.
	prep, _ := jenkinsStage(jf, "Prepare")
	for _, w := range []string{
		"def known = ['unit', 'features', 'gate', 'extended', 'lint', 'allure-smoke', 'stability', 'stability-1', 'stability-2', 'stability-3']",
		"known << shardPlan[i].id",
		"error('ONLY_STAGES names ' + unknown",
	} {
		if !strings.Contains(prep, w) {
			t.Errorf("Prepare lacks %q: an unknown ONLY_STAGES name must fail the build naming it", w)
		}
	}
	// Naming the extended group or a stability run turns the extended lane on.
	ext, ok := groovyFunc(jf, "onlyStagesNamesExtended")
	if !ok || !strings.Contains(ext, "only[i] == 'extended'") || !strings.Contains(ext, "only[i] ==~ /stability-[123]/") {
		t.Error("onlyStagesNamesExtended does not turn the extended lane on for extended/stability selections")
	}
	if !strings.Contains(prep, "params.EXTENDED || onlyStagesNamesExtended() ||") {
		t.Error("Prepare's nightly decision ignores an ONLY_STAGES that names the extended lane")
	}
	// A partial build never merges or gates, and never writes a release candidate.
	merge, _ := jenkinsStage(jf, "Merge + Quality")
	if !strings.Contains(merge, "!onlyStages().isEmpty()") {
		t.Error("Merge + Quality merges and gates a partial (ONLY_STAGES) build")
	}
	_, post, ok := strings.Cut(jf, "\n  post {")
	if !ok {
		t.Fatal("Jenkinsfile has no pipeline-level post { } block")
	}
	_, success, ok := strings.Cut(post, "\n    success {")
	if !ok || !strings.Contains(success, "env.BRANCH_NAME == 'main' && onlyStages().isEmpty()") {
		t.Error("an ONLY_STAGES build can write ci-results/release-candidate.json")
	}
}

// TestJenkinsfileNightlyLane: main is built nightly at 03:17, and a nightly
// (or EXTENDED) build sets DECK_CI_GO_EXTRA_FLAGS=-race pipeline-globally in
// Prepare, so every shard's ci/run.sh ci/suite.sh inherits it; Merge +
// Quality drops the cached vulnerability databases before ci/quality.sh and
// brings the three stability runs' logs back for the N/3 verdict. The three
// Stability runs are the map's own declared stages (task 007's fixed view),
// each on its own node with its own checkout, image and stash, running only
// in the extended lane's scope.
func TestJenkinsfileNightlyLane(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile")
	if !strings.Contains(jf, `cron(env.BRANCH_NAME == 'main' ? '17 3 * * *' : '')`) {
		t.Error("the Jenkinsfile does not schedule main nightly at 17 3 * * *")
	}
	if !strings.Contains(jf, "TimerTrigger$TimerTriggerCause") || !strings.Contains(jf, "params.EXTENDED") {
		t.Error("the extended lane is not selected from the timer cause and the EXTENDED parameter")
	}
	if !strings.Contains(jf, "booleanParam(name: 'EXTENDED', defaultValue: false") {
		t.Error("the EXTENDED parameter is missing or not off by default")
	}
	prep, _ := jenkinsStage(jf, "Prepare")
	if !strings.Contains(prep, "env.DECK_CI_GO_EXTRA_FLAGS = nightly ? '-race' : ''") {
		t.Error("a nightly build does not set DECK_CI_GO_EXTRA_FLAGS=-race in Prepare")
	}
	branch, _ := groovyFunc(jf, "shardBranch")
	if !strings.Contains(branch, "sh 'ci/run.sh ci/suite.sh'") {
		t.Error("a shard branch does not run ci/run.sh ci/suite.sh")
	}
	if strings.Contains(branch, "DECK_CI_GO_EXTRA_FLAGS") {
		t.Error("a shard branch overrides DECK_CI_GO_EXTRA_FLAGS: every shard inherits Prepare's -race")
	}
	merge, _ := jenkinsStage(jf, "Merge + Quality")
	drop := strings.Index(merge, "rm -rf /go-cache/trivy/db /go-cache/trivy/java-db /go-cache/xdg-cache/govulncheck")
	quality := strings.Index(merge, `ci/run.sh ci/quality.sh "$DECK_CI_OUT"`)
	if drop < 0 || quality < 0 || drop > quality {
		t.Error("Merge + Quality does not drop the cached vulnerability databases before the quality gates on a nightly build")
	}
	gate, _ := jenkinsStage(jf, "Gate")
	if !strings.Contains(gate, "for (int n = 1; n <= 3; n++)") ||
		!strings.Contains(gate, `branches["Stability run ${n}".toString()] = whyRun ? skippedBranch("Stability run ${n}".toString(), whyRun) : stabilityRunBranch(n)`) {
		t.Error("the three Stability runs are not declared as the map's own stages on every build")
	}
	if !strings.Contains(gate, `outOfScope(["stability-${n}".toString(), 'stability', 'extended'], true)`) {
		t.Error("a Stability run is not scoped to the extended lane (nightly/EXTENDED)")
	}
	stability, ok := groovyFunc(jf, "stabilityRunBranch")
	if !ok {
		t.Fatal("the Jenkinsfile has no stabilityRunBranch factory")
	}
	for _, w := range []string{
		`stage("Stability run ${run}")`,
		`twoTries("stability run ${run}")`,
		"stabilityRun(run)",
		`stash name: "stability-${run}"`,
	} {
		if !strings.Contains(stability, w) {
			t.Errorf("the Stability run branch lacks %q: three runs, each on its own node, logs stashed back", w)
		}
	}
	for _, w := range []string{`unstash "stability-${n}"`, "/3 passed"} {
		if !strings.Contains(merge, w) {
			t.Errorf("Merge + Quality lacks %q: the three stability verdicts are reported from the unstashed logs", w)
		}
	}
	if !strings.Contains(jf, "DECK_STABILITY_FIRST_RUN=${n} TMPDIR=\"\\$PWD/\\$DECK_CI_OUT/stability\" ci/stability.sh 1") {
		t.Error("stabilityRun does not run one numbered ci/stability.sh run into $DECK_CI_OUT/stability")
	}
}

// TestJenkinsfileStabilityAtHeadOfMap (task 011, R478): the three nightly
// Stability runs are the FIRST entries of the Gate parallel map -- declared
// before the plan's unit-NN/features-NN gate branches (the plan is parsed
// from ci/shard-plan.json) and before Lint and Allure smoke, so they start
// at the head with no dependency on the gate. Run 1 never reuses Prepare's
// node: each run goes through twoTries (whose node ask goes through nodeLabel
// and claimPhone, so the three runs land on three DISTINCT phones --
// TestJenkinsfileStabilityDistinctPhones) with its own checkout scm, git clean, ci/jenkins-image.sh, ONE numbered
// ci/stability.sh 1 run (DECK_STABILITY_FIRST_RUN, a whole suite, never
// sharded) and a stash of ci-results/stability/** in finally; catchError
// marks a failed run's build FAILURE. Merge + Quality unstashes all three
// stashes, and the CI summary page (ci/summary-page.sh) lists a verdict for
// EACH of the three expected runs -- a run that wrote no summary.log gets a
// FAIL (no results) row -- and ONE `stability: N/3 passed` line counted per
// run from the unstashed ci-results/stability logs -- never one line per
// run. The covering nodes are
// the Gate map's declaration order, stabilityRunBranch/stabilityRun, the
// Merge unstash loop and summary-page.sh's stability section.
func TestJenkinsfileStabilityAtHeadOfMap(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile")
	gate, ok := jenkinsStage(jf, "Gate")
	if !ok {
		t.Fatal("the Jenkinsfile has no Gate stage")
	}
	// The gate branches the runs must precede come from the checked-in plan.
	var plan struct {
		Shards []struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
		} `json:"shards"`
	}
	if err := json.Unmarshal([]byte(readRepoFile(t, "ci", "shard-plan.json")), &plan); err != nil {
		t.Fatalf("parse ci/shard-plan.json: %v", err)
	}
	nUnit, nFeat := 0, 0
	for _, s := range plan.Shards {
		switch s.Kind {
		case "unit":
			nUnit++
		case "features":
			nFeat++
		}
	}
	if nUnit == 0 || nFeat == 0 {
		t.Fatalf("ci/shard-plan.json names %d unit and %d features shards: both classes must be present", nUnit, nFeat)
	}
	if !strings.Contains(gate, "def declared = shardPlan") || !strings.Contains(gate, "branches[declared[i].id]") {
		t.Fatal("the Gate map does not key its shard branches by the plan's own ids")
	}
	// Head placement: the FIRST branches[ assignment in the map is the
	// Stability declaration, before the plan-driven shard loop and the lanes.
	stab := strings.Index(gate, `branches["Stability run ${n}".toString()]`)
	shards := strings.Index(gate, "branches[declared[i].id]")
	lint := strings.Index(gate, "branches['Lint'] =")
	smoke := strings.Index(gate, "branches['Allure smoke'] =")
	first := strings.Index(gate, "branches[")
	if stab < 0 || shards < 0 || lint < 0 || smoke < 0 {
		t.Fatalf("the Gate map lacks a branch assignment (indices %d %d %d %d)", stab, shards, lint, smoke)
	}
	if first != stab {
		t.Error("the Stability runs are not the first entries of the parallel map: the first branch assigned is not a Stability run")
	}
	if stab >= shards || shards >= lint || lint >= smoke {
		t.Errorf("the Gate map does not declare Stability runs 1-3 before the plan's unit-NN/features-NN branches, Lint and Allure smoke (indices %d %d %d %d)", stab, shards, lint, smoke)
	}
	// Each run owns its node: twoTries asks 'pmos && docker', the branch
	// never asks a node itself and never relies on Prepare's workspace.
	stability, ok := groovyFunc(jf, "stabilityRunBranch")
	if !ok {
		t.Fatal("the Jenkinsfile has no stabilityRunBranch factory")
	}
	for _, w := range []string{
		`twoTries("stability run ${run}")`,
		"checkout scm",
		"sh 'git clean -ffdxq'",
		"sh 'ci/jenkins-image.sh'",
		"stabilityRun(run)",
		`stash name: "stability-${run}", includes: 'ci-results/stability/**'`,
	} {
		if !strings.Contains(stability, w) {
			t.Errorf("the Stability run branch lacks %q: each run owns its node, checkout, image and stash", w)
		}
	}
	if strings.Contains(stability, "node(") {
		t.Error("stabilityRunBranch asks for a node itself; twoTries owns the node ask")
	}
	two, ok := groovyFunc(jf, "twoTries")
	if !ok || !strings.Contains(two, "node(nodeLabel(name, ''))") || !strings.Contains(two, "claimPhone(name)") {
		t.Error("twoTries does not ask its node through nodeLabel and claimPhone: each Stability run must get its own DISTINCT phone")
	}
	fi, si := strings.Index(stability, "finally {"), strings.Index(stability, "stash name:")
	if fi < 0 || si < fi {
		t.Error("a Stability run does not stash its logs in finally")
	}
	// A failed run makes the build FAILURE: catchError wraps the whole
	// twoTries block, so both tries failing marks the build red.
	ce := strings.Index(stability, "catchError(buildResult: 'FAILURE', stageResult: 'FAILURE')")
	tt := strings.Index(stability, `twoTries("stability run ${run}")`)
	if ce < 0 || tt < ce {
		t.Error("a failed Stability run does not mark the build FAILURE (catchError must wrap twoTries)")
	}
	// One whole numbered ci/stability.sh run, never sharded.
	run, ok := groovyFunc(jf, "stabilityRun")
	if !ok {
		t.Fatal("the Jenkinsfile has no stabilityRun helper")
	}
	if !strings.Contains(run, "DECK_STABILITY_FIRST_RUN=${n}") || !strings.Contains(run, "ci/stability.sh 1") {
		t.Error("stabilityRun does not run one ci/stability.sh 1 run numbered by DECK_STABILITY_FIRST_RUN")
	}
	for _, w := range []string{"ci/suite.sh", "DECK_CI_GO_PACKAGES", "DECK_CI_FEATURES_PATHS"} {
		if strings.Contains(stability, w) || strings.Contains(run, w) {
			t.Errorf("a Stability run names %q: each run is a whole suite, never sharded", w)
		}
	}
	// Merge + Quality unstashes all three stashes and echoes N/3 from the
	// unstashed logs.
	merge, _ := jenkinsStage(jf, "Merge + Quality")
	if !strings.Contains(merge, `unstash "stability-${n}"`) {
		t.Error("Merge + Quality does not unstash the three stability stashes")
	}
	if !strings.Contains(merge, `"$DECK_CI_OUT"/stability/*/summary.log`) || !strings.Contains(merge, "/3 passed") {
		t.Error("Merge + Quality does not count the N/3 verdict from the unstashed ci-results/stability logs")
	}
	// The CI summary lists a verdict for EACH of the three expected runs and
	// ONE N/3 line computed per run from the same unstashed logs (the merged
	// stash carries ci-results/stability). A nightly build (CI_NIGHTLY true,
	// ONLY_STAGES empty) expects runs 1, 2 and 3 even when no log survived:
	// a run that wrote no summary.log gets a FAIL (no results) row and counts
	// against N/3 -- the table never silently shrinks to the runs with logs.
	// Behaviour pinned by ci/repocheck/stabilityreport_test.go, which runs
	// the real script over fixture logs.
	report := readRepoFile(t, "ci", "summary-page.sh")
	if !strings.Contains(report, `"$outdir"/stability/*/summary.log`) {
		t.Error("ci/summary-page.sh does not read the unstashed ci-results/stability logs")
	}
	for _, w := range []string{
		`if [ "${CI_NIGHTLY:-false}" = "true" ] && [ -z "${ONLY_STAGES:-}" ]; then`,
		"for n in 1 2 3; do",
		`grep -E "^=== RUN $n: (PASS|FAIL)"`,
		"(no results: run %s wrote no summary.log)",
		"stab_pass=$((stab_pass + 1))",
	} {
		if !strings.Contains(report, w) {
			t.Errorf("ci/summary-page.sh's stability section lacks %q: three verdicts (a missing log is a FAIL, no-results verdict) and one per-run PASS count", w)
		}
	}
	if n := strings.Count(report, "stability: %s/3 passed"); n != 1 {
		t.Errorf("ci/summary-page.sh prints the `stability: N/3 passed` line %d times, want exactly one computed from the logs", n)
	}
}

// TestJenkinsfileStabilityDistinctPhones (task 011, R478): the three nightly
// Stability runs land on three DISTINCT phones -- never two runs allocated to
// one phone and merely serialized there by the IO lock (the IO lock is taken
// only AFTER allocation, so it cannot make the phones distinct). The covering
// nodes are the stabilityNodes claim list, claimPhone, nodeLabel and both
// twoTries node asks: a stability run claims its phone at allocation (an
// atomic check-and-append -- plain Groovy with no pipeline step between check
// and append, and parallel branches interleave only at step boundaries, so
// two runs never both claim one phone), keeps the claim for the whole build,
// and every stability node ask -- the first try, the retry's exclusion label
// and the retry's fallback -- excludes every claimed phone. An ask that still
// lands on a sibling's claimed phone (the claim raced the label evaluation)
// releases the node and re-asks with fresh exclusions, on both tries; the
// retry's re-ask stays inside its own queue window (acquired stays false
// until a phone is claimed). Gate shards and lanes never claim: nodeLabel
// gives them the plain label and claimPhone always passes them, so R476's IO
// slots keep arbitrating their sharing.
func TestJenkinsfileStabilityDistinctPhones(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile")
	if !strings.Contains(jf, "@Field def stabilityNodes = []") {
		t.Fatal("the Jenkinsfile has no build-wide stabilityNodes claim list")
	}
	claim, ok := groovyFunc(jf, "claimPhone")
	if !ok {
		t.Fatal("the Jenkinsfile has no claimPhone helper")
	}
	for _, w := range []string{
		"/stability run [0-9]+/",
		"stabilityNodes.contains(env.NODE_NAME)",
		"stabilityNodes << env.NODE_NAME",
	} {
		if !strings.Contains(claim, w) {
			t.Errorf("claimPhone lacks %q: a stability run claims its phone for the build", w)
		}
	}
	// The check and the append are adjacent plain Groovy: no pipeline step
	// between them, so the claim is atomic against the sibling branches.
	iCheck := strings.Index(claim, "stabilityNodes.contains(env.NODE_NAME)")
	iAppend := strings.Index(claim, "stabilityNodes << env.NODE_NAME")
	if iCheck < 0 || iAppend < iCheck {
		t.Fatal("claimPhone does not check-then-append the claimed phone")
	}
	between := claim[iCheck:iAppend]
	for _, step := range []string{"sh ", "echo ", "node(", "lock(", "sleep(", "timeout("} {
		if strings.Contains(between, step) {
			t.Errorf("claimPhone has a %q step between the check and the append: parallel branches interleave at steps, so the claim would race", step)
		}
	}
	label, ok := groovyFunc(jf, "nodeLabel")
	if !ok {
		t.Fatal("the Jenkinsfile has no nodeLabel helper")
	}
	for _, w := range []string{
		"def label = 'pmos && docker'",
		"/stability run [0-9]+/",
		"stabilityNodes.size()",
		"quotedLabelAtom(stabilityNodes[i])",
	} {
		if !strings.Contains(label, w) {
			t.Errorf("nodeLabel lacks %q: a stability ask excludes every claimed phone", w)
		}
	}
	two, ok := groovyFunc(jf, "twoTries")
	if !ok {
		t.Fatal("the Jenkinsfile has no twoTries helper")
	}
	// First try: ask through nodeLabel, claim the phone BEFORE the body, and
	// re-ask when a sibling already claimed the allocated phone.
	iAsk := strings.Index(two, "node(nodeLabel(name, ''))")
	iClaim := strings.Index(two, "if (claimPhone(name))")
	iBody := strings.Index(two, "ioExclusion(name) { body(null) }")
	if iAsk < 0 || iClaim < iAsk || iBody < iClaim {
		t.Error("the first try does not ask through nodeLabel and claim the phone before running the body")
	}
	if !strings.Contains(two, "while (!claimed)") {
		t.Error("a stability ask that lands on a claimed phone does not release it and re-ask")
	}
	if !strings.Contains(two, "already claimed by a sibling run") {
		t.Error("a claim collision is not surfaced on the console")
	}
	// Second try: BOTH labels go through nodeLabel (so the retry and its
	// fallback exclude the claimed phones too), and a collision re-asks with
	// fresh exclusions inside the same queue window.
	if !strings.Contains(two, "def labels = [nodeLabel(name, quotedLabelAtom(failedNode)), nodeLabel(name, '')]") {
		t.Error("the second try's labels do not go through nodeLabel: a retry could land on a sibling's claimed phone")
	}
	if !strings.Contains(two, "label = nodeLabel(name, li == 0 ? quotedLabelAtom(failedNode) : '')") {
		t.Error("the second try does not re-ask with fresh claimed-phone exclusions after a collision")
	}
	// The runs still go through the ONE twoTries helper, never a private node.
	stability, ok := groovyFunc(jf, "stabilityRunBranch")
	if !ok || !strings.Contains(stability, `twoTries("stability run ${run}")`) || strings.Contains(stability, "node(") {
		t.Error("stabilityRunBranch does not run through twoTries alone: the claim must live in the one helper every node block uses")
	}
}

// TestJenkinsfileStabilityNeverTakesPreparePhone (task-011 review cure,
// R478): Prepare's phone is reserved for the build -- no stability run may
// land on it. The covering nodes are the Prepare twoTries body (the
// successful attempt records its physical node as env.PREPARE_NODE),
// nodeLabel (every stability ask -- first try, retry and the retry's
// plain-label fallback, all built by this one helper -- excludes that node)
// and claimPhone (an allocation that lands on Prepare's phone anyway is
// rejected after allocation and re-asked). The sibling claims, both IO slots
// and the time bounds stay as they were: this test pins the reservation
// beside them, never instead of them.
func TestJenkinsfileStabilityNeverTakesPreparePhone(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile")
	prepare, ok := jenkinsStage(jf, "Prepare")
	if !ok {
		t.Fatal("the Jenkinsfile has no Prepare stage")
	}
	iTwo := strings.Index(prepare, "twoTries('Prepare')")
	iRecord := strings.Index(prepare, "env.PREPARE_NODE = env.NODE_NAME")
	if iTwo < 0 || iRecord < iTwo {
		t.Error("the successful Prepare attempt does not record its physical node (env.PREPARE_NODE = env.NODE_NAME inside the twoTries body): the build has no Prepare phone to exclude")
	}
	label, ok := groovyFunc(jf, "nodeLabel")
	if !ok {
		t.Fatal("the Jenkinsfile has no nodeLabel helper")
	}
	iStab := strings.Index(label, "/stability run [0-9]+/")
	iPrep := strings.Index(label, "quotedLabelAtom(env.PREPARE_NODE)")
	if iStab < 0 || iPrep < iStab {
		t.Error("nodeLabel does not exclude Prepare's phone from a stability ask: the first try, the retry and the plain-label fallback could all schedule there")
	}
	if !strings.Contains(label, "if (env.PREPARE_NODE)") {
		t.Error("nodeLabel's Prepare exclusion is not guarded by the recorded node: an unset record must leave the label alone")
	}
	claim, ok := groovyFunc(jf, "claimPhone")
	if !ok {
		t.Fatal("the Jenkinsfile has no claimPhone helper")
	}
	iReject := strings.Index(claim, "env.NODE_NAME == env.PREPARE_NODE")
	iAppend := strings.Index(claim, "stabilityNodes << env.NODE_NAME")
	if iReject < 0 || iAppend < iReject {
		t.Error("claimPhone does not reject Prepare's phone after allocation: a stability body could run on the Prepare node")
	}
	// The rejection is a false return BEFORE the claim append, and no pipeline
	// step sits between the sibling check and the append (the claim stays
	// atomic against the sibling branches).
	if iReject >= 0 {
		iFalse := strings.Index(claim[iReject:], "return false")
		if iFalse < 0 || iReject+iFalse > iAppend {
			t.Error("the Prepare rejection does not return false before the claim append")
		}
	}
	// Both second-try labels go through nodeLabel, so the retry AND its
	// fallback carry the Prepare exclusion; a collision re-asks through it too.
	two, ok := groovyFunc(jf, "twoTries")
	if !ok {
		t.Fatal("the Jenkinsfile has no twoTries helper")
	}
	if !strings.Contains(two, "def labels = [nodeLabel(name, quotedLabelAtom(failedNode)), nodeLabel(name, '')]") {
		t.Error("the retry and its fallback labels are not both built by nodeLabel: one of them could drop the Prepare exclusion")
	}
	if !strings.Contains(two, "label = nodeLabel(name, li == 0 ? quotedLabelAtom(failedNode) : '')") {
		t.Error("a claim collision on the retry does not re-ask through nodeLabel: the re-ask could drop the Prepare exclusion")
	}
	// The reservation changes no bound and no slot: stability keeps its 120
	// minutes and BOTH IO slots, and the retry keeps its own queue window.
	bound, ok := groovyFunc(jf, "blockBoundMinutes")
	if !ok || !strings.Contains(bound, "return 120") {
		t.Error("the stability execution bound is no longer 120 minutes")
	}
	if !strings.Contains(jf, "RETRY_AGENT_MINUTES = 20") {
		t.Error("the retry queue window is no longer RETRY_AGENT_MINUTES = 20")
	}
	slots, ok := groovyFunc(jf, "ioSlotCount")
	if !ok || !strings.Contains(slots, "name ==~ /stability run [0-9]+/") || !strings.Contains(slots, "return IO_SLOTS") {
		t.Error("a stability run no longer holds both IO slots")
	}
}

// TestJenkinsfileRunsTheQualityGates: the gates run on the merged union in
// Merge + Quality (the covering node of the former Quality stage), and a
// failed gate still fails the build -- through twoTries, never an inner
// catchError. Rewritten for the task-008 review cure: the covering node is
// the Merge + Quality twoTries body, whose script exits are captured with
// returnStatus (no build result set on the first attempt) and signalled to
// the helper AFTER the merged stash, so a transient script failure retries
// on another phone and a persistent one leaves the build red with the final
// attempt's diagnostics.
func TestJenkinsfileRunsTheQualityGates(t *testing.T) {
	quality, ok := jenkinsStage(readRepoFile(t, "Jenkinsfile"), "Merge + Quality")
	if !ok {
		t.Fatal("the Jenkinsfile has no Merge + Quality stage")
	}
	if !strings.Contains(quality, `ci/run.sh ci/quality.sh "$DECK_CI_OUT"`) {
		t.Error(`Merge + Quality does not run ci/run.sh ci/quality.sh "$DECK_CI_OUT"`)
	}
	code := strings.Join(jenkinsfileLines(quality), "\n")
	if strings.Contains(code, "catchError") {
		t.Error("Merge + Quality wraps its scripts in catchError: a script failure is swallowed and marks the build red before twoTries can retry it")
	}
	if !strings.Contains(code, `sh(script: 'ci/run.sh ci/quality.sh "$DECK_CI_OUT"', returnStatus: true)`) {
		t.Error("ci/quality.sh's exit is not captured without setting a build result (sh returnStatus)")
	}
	if !strings.Contains(code, "error('Merge + Quality scripts failed: ci/merge.sh exited ' + mergeStatus + ', ci/quality.sh exited ' + qualityStatus)") {
		t.Error("a nonzero script exit is not raised to twoTries naming both scripts and their exits")
	}
}

// TestJenkinsfileMergeQualityScriptExitsReachTwoTries (task-008 review cure,
// R475): a nonzero exit from EITHER Merge + Quality script reaches the
// existing twoTries without setting a terminal build result on the first
// attempt. The covering node is the Merge + Quality twoTries body: both
// scripts run under sh(returnStatus: true), the attempt's available
// diagnostics are stashed under 'merged' BEFORE the failure is signalled, and
// the signal is a plain error() inside the helper's body -- so a transient
// failure retries once on another phone (the retry's stash replaces the
// first's) and a persistent failure leaves the build red with the final
// attempt's diagnostics. Abort and timeout handling is untouched: no
// catchError swallows an interruption, and sh(returnStatus: true) still
// raises FlowInterruptedException for the helper's cause classification.
// Fails at the parent commit, whose inner catchError steps swallowed both
// scripts' exits and marked the build FAILURE on the first attempt.
func TestJenkinsfileMergeQualityScriptExitsReachTwoTries(t *testing.T) {
	merge, ok := jenkinsStage(readRepoFile(t, "Jenkinsfile"), "Merge + Quality")
	if !ok {
		t.Fatal("the Jenkinsfile has no Merge + Quality stage")
	}
	merge = strings.Join(jenkinsfileLines(merge), "\n")
	if strings.Contains(merge, "catchError") {
		t.Error("the Merge + Quality stage still contains catchError: a script exit never reaches twoTries and the build result is set on the first attempt")
	}
	for _, want := range []string{
		`def mergeStatus = sh(script: 'ci/run.sh ci/merge.sh "$DECK_CI_OUT" ' + dirs.join(' '), returnStatus: true)`,
		`def qualityStatus = sh(script: 'ci/run.sh ci/quality.sh "$DECK_CI_OUT"', returnStatus: true)`,
	} {
		if !strings.Contains(merge, want) {
			t.Errorf("Merge + Quality lacks %q: the script's exit must be captured without setting a build result", want)
		}
	}
	iTwoTries := strings.Index(merge, "twoTries('Merge + Quality')")
	iMerge := strings.Index(merge, "def mergeStatus =")
	iStash := strings.Index(merge, "stash name: 'merged'")
	iSignal := strings.Index(merge, "if (mergeStatus != 0 || qualityStatus != 0) {")
	if iTwoTries < 0 || iMerge < 0 || iStash < 0 || iSignal < 0 {
		t.Fatal("Merge + Quality lacks the twoTries body, the captured script exits, the merged stash or the failure signal")
	}
	if iTwoTries >= iMerge || iMerge >= iStash || iStash >= iSignal {
		t.Error("the failure signal must sit inside twoTries AFTER the merged stash: the attempt's diagnostics are stashed before the retry can replace them, and a persistent failure publishes the final attempt's")
	}
	if !strings.Contains(merge, "env.QUALITY_RESULT = 'failing'") || !strings.Contains(merge, "if (qualityStatus == 0) {\nenv.QUALITY_RESULT = 'passing'\n}") {
		t.Error("QUALITY_RESULT must read 'passing' only when ci/quality.sh exited 0")
	}
}

// TestJenkinsfileReportExitReachesTwoTries (cure-01-01-3 review cure,
// R475): a nonzero exit from the reports node's ci/jenkins-report.sh
// reaches the existing twoTries without setting a build result on the first
// attempt. The covering node is the reports twoTries body: the report
// command runs under sh(returnStatus: true), the attempt's available
// diagnostics (HTML reports, badges, archives) are produced BEFORE the
// failure is signalled, and the signal is a plain error() inside the
// helper's body -- so a transient failure retries once on another phone
// (an otherwise-green build stays successful) and a persistent failure is
// exposed only after the retry, with the final attempt's diagnostics
// archived. Abort and timeout handling is untouched: no catchError
// swallows an interruption, and sh(returnStatus: true) still raises
// FlowInterruptedException for the helper's cause classification.
// Fails at the parent commit, whose inner catchError(buildResult:
// 'UNSTABLE') swallowed the report exit and marked the build unstable on
// the first attempt, with one checkout, one report call and no retry.
func TestJenkinsfileReportExitReachesTwoTries(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile")
	_, post, ok := strings.Cut(jf, "\n  post {")
	if !ok {
		t.Fatal("Jenkinsfile has no pipeline-level post { } block")
	}
	always, _, ok := strings.Cut(post, "\n    success {")
	if !ok {
		t.Fatal("post { always } is not followed by post { success }")
	}
	_, reports, ok := strings.Cut(always, "twoTries('reports')")
	if !ok {
		t.Fatal("post { always } has no reports node (twoTries('reports'))")
	}
	reports = strings.Join(jenkinsfileLines(reports), "\n")
	if strings.Contains(reports, "catchError") {
		t.Error("the reports node still contains catchError: the report command's exit never reaches twoTries and a build result is set on the first attempt")
	}
	const capture = `def reportStatus = sh(script: 'ALLURE_CACHE_DIR="$HOME/.cache/deck-allure" ci/jenkins-report.sh "$DECK_CI_OUT" previous/allure-history', returnStatus: true)`
	if !strings.Contains(reports, capture) {
		t.Errorf("the reports node lacks %q: the report command's exit must be captured without setting a build result", capture)
	}
	iCapture := strings.Index(reports, "def reportStatus =")
	iHTML := strings.Index(reports, "publishHTML(")
	iArchive := strings.Index(reports, "archiveArtifacts artifacts:")
	iSignal := strings.Index(reports, "if (reportStatus != 0) {")
	if iCapture < 0 || iHTML < 0 || iArchive < 0 || iSignal < 0 {
		t.Fatal("the reports node lacks the captured report exit, the HTML reports, the archives or the failure signal")
	}
	if iCapture >= iHTML || iHTML >= iArchive || iArchive >= iSignal {
		t.Error("the failure signal must sit inside twoTries AFTER the reports, badges and archives: the attempt's available diagnostics are retained before the retry can replace them, and a persistent failure publishes the final attempt's")
	}
	if !strings.Contains(reports, "error('reports: ci/jenkins-report.sh exited ' + reportStatus)") {
		t.Error("a nonzero report exit is not raised to twoTries naming the script and its exit")
	}
}

// TestJenkinsfileNeverReleases: deck/ci builds branches only; releasing is
// deck/release's job. A main build that ends SUCCESS (post success {}, which
// runs after always {}, so an UNSTABLE build never qualifies) with no
// ONLY_STAGES archives the release candidate, and deck/release may copy it.
// Rewritten for task 012 (R479): the covering node is post { success }'s
// release-candidate block (twoTries('release candidate')), and a partial
// (ONLY_STAGES) build never qualifies, however green it ends.
func TestJenkinsfileNeverReleases(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile")
	for _, l := range jenkinsfileLines(jf) {
		for _, bad := range []string{"TAG_NAME", "tag pattern", "gh release", "release-build.sh", "git push"} {
			if strings.Contains(l, bad) {
				t.Errorf("Jenkinsfile line %q mentions %q: deck/ci must not release", l, bad)
			}
		}
	}
	_, post, ok := strings.Cut(jf, "\n  post {")
	if !ok {
		t.Fatal("Jenkinsfile has no pipeline-level post { } block")
	}
	_, success, ok := strings.Cut(post, "\n    success {")
	if !ok {
		t.Fatal("the release candidate is not written in post { success { } }")
	}
	for _, want := range []string{
		"env.BRANCH_NAME == 'main'",
		"onlyStages().isEmpty()",
		"twoTries('release candidate')",
		"writeFile file: 'ci-results/release-candidate.json'",
		`'{"commit": "' + env.DECK_CI_SHA`,
		`"build_url": "' + env.BUILD_URL`,
		`"build_number": ' + env.BUILD_NUMBER`,
		"archiveArtifacts artifacts: 'ci-results/release-candidate.json'",
	} {
		if !strings.Contains(success, want) {
			t.Errorf("post { success } lacks %q", want)
		}
	}
	if !strings.Contains(jf, "copyArtifactPermission('/deck/release,/deck/ci/*')") {
		t.Error("deck/release (candidate) and deck/ci (Allure history) are not both allowed to copy artifacts")
	}
}

// TestJenkinsfileCommitShaFromCheckout pins where the built commit's sha
// comes from: under `agent none` Jenkins never sets env.GIT_COMMIT, so
// Prepare must capture the checkout scm return map on its node and set
// env.DECK_CI_SHA from it, the release candidate (post { success }) reads
// that and refuses anything that is not a full 40-hex sha, and no line of
// the Jenkinsfile reads env.GIT_COMMIT. Fails at the commit before this
// pin, whose green build archived release-candidate.json with the string
// "null" as commit.
func TestJenkinsfileCommitShaFromCheckout(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile")
	for _, l := range jenkinsfileLines(jf) {
		if strings.Contains(l, "env.GIT_COMMIT") {
			t.Errorf("Jenkinsfile line %q reads env.GIT_COMMIT: agent none leaves it unset", l)
		}
	}
	prep, ok := jenkinsStage(jf, "Prepare")
	if !ok {
		t.Fatal("Jenkinsfile has no Prepare stage")
	}
	m := regexp.MustCompile(`def (\w+) = checkout scm`).FindStringSubmatch(prep)
	if m == nil {
		t.Fatal("Prepare does not capture the checkout scm return map on its node")
	}
	if !strings.Contains(prep, "env.DECK_CI_SHA = "+m[1]+".GIT_COMMIT") {
		t.Errorf("Prepare does not set env.DECK_CI_SHA from %s.GIT_COMMIT", m[1])
	}
	_, post, ok := strings.Cut(jf, "\n  post {")
	if !ok {
		t.Fatal("Jenkinsfile has no pipeline-level post { } block")
	}
	_, success, ok := strings.Cut(post, "\n    success {")
	if !ok {
		t.Fatal("the release candidate is not written in post { success { } }")
	}
	for _, want := range []string{
		`env.DECK_CI_SHA ==~ /^[0-9a-f]{40}$/`,
		`'{"commit": "' + env.DECK_CI_SHA`,
	} {
		if !strings.Contains(success, want) {
			t.Errorf("post { success } lacks %q", want)
		}
	}
}

// TestJenkinsfileReleasePublishesTheCandidate: deck/release takes the commit
// from a green deck/ci main build's release candidate, refuses an existing
// tag, requires immutable releases, builds through ci/release-build.sh and
// lets gh create the tag at that commit when the draft is published; it never
// pushes a tag itself.
func TestJenkinsfileReleasePublishesTheCandidate(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile.release")
	want := []string{"Candidate", "Checkout", "Version check", "Build", "Publish"}
	if got := jenkinsStages(jf); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("release stages = %q, want %q", got, want)
	}
	checks := map[string][]string{
		"Candidate": {
			`params.VERSION ==~ /^v\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$/`,
			"projectName: '/deck/ci/main', filter: 'ci-results/release-candidate.json'",
			"specific(params.CI_BUILD) : lastSuccessful(stable: true)",
			`env.RELEASE_SHA ==~ /^[0-9a-f]{40}$/`,
		},
		"Checkout": {"checkout scm", `git checkout --quiet --detach "$RELEASE_SHA"`},
		"Version check": {
			"export GH_PROMPT_DISABLED=1",
			`gh api --paginate "repos/n-orlov/deck/git/matching-refs/tags/$VERSION"`,
			"could not list the tags on GitHub; not releasing",
			"already exists on GitHub",
			"gh api repos/n-orlov/deck/immutable-releases --jq .enabled",
			`if [ "$enabled" != true ]`,
		},
		"Build": {"sh 'ci/jenkins-image.sh'", `ci/run.sh ci/release-build.sh "$VERSION"`},
		// Draft first, assets attached, then publish (immutable releases
		// freeze a release at publication), then read it back.
		"Publish": {
			"!params.DRY_RUN",
			`gh release create "$VERSION" dist/* --repo n-orlov/deck --target "$RELEASE_SHA"`,
			"--generate-notes --draft $pre",
			`gh api --method PATCH "repos/n-orlov/deck/releases/$id"`,
			"-F draft=false",
			"[.draft, .immutable, ([.assets[].name] | sort | join(\" \"))]",
			`want="false|true|`,
		},
	}
	for stage, wants := range checks {
		body, ok := jenkinsStage(jf, stage)
		if !ok {
			t.Errorf("Jenkinsfile.release has no %s stage", stage)
			continue
		}
		for _, w := range wants {
			if !strings.Contains(body, w) {
				t.Errorf("the %s stage lacks %q", stage, w)
			}
		}
	}
	for _, l := range jenkinsfileLines(jf) {
		if strings.Contains(l, "git push") || strings.Contains(l, "git tag") {
			t.Errorf("Jenkinsfile.release line %q creates or pushes a tag itself; gh release create --target does that", l)
		}
		if strings.Contains(l, "echo") && strings.Contains(l, "GH_TOKEN") {
			t.Errorf("Jenkinsfile.release line %q echoes the token", l)
		}
	}
	rb := readRepoFile(t, "ci", "release-build.sh")
	if !strings.Contains(rb, `want="deck ${version} linux/amd64"`) {
		t.Error("ci/release-build.sh no longer smoke-checks deck --version")
	}
	// deck update refuses a binary whose build info does not carry the
	// release tag, so the build tags HEAD locally and checks every binary.
	for _, w := range []string{`git tag "$version" HEAD`, `go version -m "dist/${os}_${arch}/deck"`, `if [ "$embedded" != "$version" ]`} {
		if !strings.Contains(rb, w) {
			t.Errorf("ci/release-build.sh lacks %q: its binaries may not embed the release tag deck update requires", w)
		}
	}
}

// TestJenkinsfilePublishesReports (R479): test results and the Allure report
// are on every build's page, red or green, built in post { always } from the
// unstashed merged results; the CI summary page is published by the build's
// last node block (post { cleanup }, after Telegram) from the same results
// and the settled retry record. The covering nodes are twoTries('reports')
// and twoTries('CI summary') -- each a node of its own, no stage relies on
// another's workspace.
func TestJenkinsfilePublishesReports(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile")
	_, post, ok := strings.Cut(jf, "\n  post {")
	if !ok {
		t.Fatal("Jenkinsfile has no pipeline-level post { } block")
	}
	always, _, ok := strings.Cut(post, "\n    success {")
	if !ok {
		t.Fatal("post { always } is not followed by post { success }")
	}
	if !strings.Contains(always, "twoTries('reports')") {
		t.Error("the reports do not run on their own node through twoTries('reports')")
	}
	for _, want := range []string{
		"junit testResults: 'ci-results/junit-merged/*.xml'",
		"ci/jenkins-report.sh",
		"reportName: 'Allure'",
		"addSummary(",
	} {
		if !strings.Contains(always, want) {
			t.Errorf("post { always } lacks %q", want)
		}
	}
	_, cleanup, ok := strings.Cut(post, "\n    cleanup {")
	if !ok {
		t.Fatal("Jenkinsfile has no post { cleanup } block")
	}
	if !strings.Contains(cleanup, "twoTries('CI summary')") || !strings.Contains(cleanup, "reportName: 'CI summary'") {
		t.Error("the CI summary page is not published by the build's last node block (twoTries('CI summary'), post { cleanup })")
	}
}

// TestJenkinsfileDeclaresTheReadmeBadges: every badge the README shows from
// the public badge proxy is the plugin's "build" or declared by the
// Jenkinsfile, so none of them renders as "not run" forever, and each links
// to the run or report behind it. Rewritten for task 012 (R479): the covering
// node is the reports block (twoTries('reports')) -- the badges are declared
// there, from the unstashed merged results' counts, on every build.
func TestJenkinsfileDeclaresTheReadmeBadges(t *testing.T) {
	const prefix = "https://int21h.mooo.com/jenkins-static/deck/ci/main/"
	// Links open the run or report; they work on the tailnet only.
	// Per build: with keepAll, the job-level report URL has no files and errors.
	const jobURL = "https://jenkins.wisent-owl.ts.net/job/deck/job/ci/job/main/lastCompletedBuild/"
	readme := readRepoFile(t, "README.md")
	jf := readRepoFile(t, "Jenkinsfile")
	seen := 0
	_, post, ok := strings.Cut(jf, "\n  post {")
	if !ok {
		t.Fatal("Jenkinsfile has no pipeline-level post { } block")
	}
	reports, _, ok := strings.Cut(post, "\n    success {")
	if !ok {
		t.Fatal("post { always } is not followed by post { success }")
	}
	_, reports, ok = strings.Cut(reports, "twoTries('reports')")
	if !ok {
		t.Fatal("post { always } has no reports node (twoTries('reports'))")
	}
	for _, l := range strings.Split(readme, "\n") {
		_, rest, ok := strings.Cut(l, "("+prefix)
		if !ok {
			continue
		}
		id, _, ok := strings.Cut(rest, ".svg)")
		if !ok {
			t.Errorf("README badge line %q is not <prefix><id>.svg", l)
			continue
		}
		seen++
		if !strings.HasPrefix(l, "[") || !strings.Contains(l, "]("+jobURL) {
			t.Errorf("README badge %q does not link to its report under %s", id, jobURL)
		}
		if id == "build" {
			continue
		}
		if !strings.Contains(reports, "addEmbeddableBadgeConfiguration(id: '"+id+"'") {
			t.Errorf("README shows badge %q but the reports node never declares it", id)
		}
	}
	if seen == 0 {
		t.Errorf("README shows no badges from %s", prefix)
	}
}

// TestJenkinsfilesNotifyTelegram (rewritten for task 012, R479): both jobs
// load the homelab shared library and post EXACTLY ONE notifyTelegram message
// from post { cleanup }, which runs after every other post condition, so the
// message carries the final result. deck/ci's covering node is the Telegram
// block (twoTries('Telegram')); its sound policy is `silent: watched ? null :
// true` with watched = main or nightly -- an unwatched build is always silent,
// and a watched one leaves the sound to the library, which sounds only a
// non-SUCCESS result. deck/release posts every result with sound.
func TestJenkinsfilesNotifyTelegram(t *testing.T) {
	for _, name := range []string{"Jenkinsfile", "Jenkinsfile.release"} {
		jf := readRepoFile(t, name)
		lib := strings.Index(jf, "@Library('homelab') _")
		if lib < 0 || lib > strings.Index(jf, "\npipeline {") {
			t.Errorf("%s does not load @Library('homelab') before the pipeline", name)
		}
		if n := strings.Count(jf, "notifyTelegram("); n != 1 {
			t.Errorf("%s calls notifyTelegram %d times, want exactly one message per build", name, n)
		}
		_, post, ok := strings.Cut(jf, "\n  post {")
		if !ok {
			t.Errorf("%s has no pipeline-level post { } block", name)
			continue
		}
		before, cleanup, ok := strings.Cut(post, "\n    cleanup {")
		if !ok || !strings.Contains(cleanup, "notifyTelegram(notifyOn: 'ALL'") {
			t.Errorf("%s does not call notifyTelegram(notifyOn: 'ALL', ...) in post { cleanup }", name)
		}
		if strings.Contains(before, "notifyTelegram(") {
			t.Errorf("%s calls notifyTelegram outside post { cleanup }: the message must carry the final result", name)
		}
		if name == "Jenkinsfile" {
			if !strings.Contains(cleanup, "twoTries('Telegram')") {
				t.Error("the Telegram message does not run on its own node through twoTries('Telegram')")
			}
			for _, want := range []string{
				"def watched = env.BRANCH_NAME == 'main' || env.CI_NIGHTLY == 'true'",
				"silent: watched ? null : true",
			} {
				if !strings.Contains(cleanup, want) {
					t.Errorf("post { cleanup } lacks %q: only a non-SUCCESS main or nightly build may make a sound", want)
				}
			}
		} else if !strings.Contains(cleanup, "silent: false") {
			t.Error("deck/release no longer posts every result with sound")
		}
		if strings.Contains(jf, "100.71.162.65") {
			t.Errorf("%s still talks to the notifier itself; notifyTelegram owns that", name)
		}
	}
}

// TestJenkinsfileReleaseCacheAndToken (R465, #131, #132): deck/release builds
// on its own per-build Go cache volume, removed when the build ends, never on
// the shared deck-go-cache-jenkins volume; and its tag check hands GitHub the
// token through the environment, never in a URL (a URL is a command's argv,
// which any process on the agent can read). No step may expand the token or
// the user at all: Jenkins runs a shebang-less sh step with -x, so any shell
// line that expands them (or a credential computed from them) is traced, in
// full, into the agent's raw jenkins-log.txt before console masking applies.
func TestJenkinsfileReleaseCacheAndToken(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile.release")
	lines := jenkinsfileLines(jf)
	for _, l := range lines {
		if strings.Contains(l, "DECK_CI_CACHE_VOLUME") && strings.Contains(l, "deck-go-cache-jenkins") {
			t.Errorf("Jenkinsfile.release line %q builds on the shared cache volume", l)
		}
		for _, bad := range []string{"${GH_TOKEN}@", "$GH_TOKEN@", "${GH_USER}:", "$GH_USER:"} {
			if strings.Contains(l, bad) {
				t.Errorf("Jenkinsfile.release line %q puts credentials in a URL (%q): pass the token through the environment", l, bad)
			}
		}
		for _, bad := range []string{"$GH_TOKEN", "${GH_TOKEN", "$GH_USER", "${GH_USER"} {
			if strings.Contains(l, bad) {
				t.Errorf("Jenkinsfile.release line %q expands a credential (%q): sh -x traces it into the raw build log; let gh read GH_TOKEN from its environment", l, bad)
			}
		}
	}
	if !strings.Contains(jf, `DECK_CI_CACHE_VOLUME = "deck-release-$BUILD_NUMBER"`) {
		t.Error(`Jenkinsfile.release does not set DECK_CI_CACHE_VOLUME = "deck-release-$BUILD_NUMBER"`)
	}
	_, post, ok := strings.Cut(jf, "\n  post {")
	if !ok {
		t.Fatal("Jenkinsfile.release has no pipeline-level post { } block")
	}
	always, _, _ := strings.Cut(post, "\n    cleanup {")
	if !strings.Contains(always, `docker volume rm -f "$DECK_CI_CACHE_VOLUME"`) {
		t.Error("post { always } does not remove the per-build cache volume")
	}
	check, ok := jenkinsStage(jf, "Version check")
	if !ok {
		t.Fatal("Jenkinsfile.release has no Version check stage")
	}
	for _, w := range []string{`gh api --paginate "repos/n-orlov/deck/git/matching-refs/tags/$VERSION"`,
		`select(.ref == "refs/tags/" + env.VERSION)`} {
		if !strings.Contains(check, w) {
			t.Errorf("the Version check stage lacks %q: the tag lookup is gh api, which reads the token from GH_TOKEN in its environment", w)
		}
	}
	if strings.Contains(check, "ls-remote") {
		t.Error("the Version check stage still runs git ls-remote: an authenticated ls-remote needs the token in a URL or a header the shell builds")
	}
}

// TestJenkinsReportEscapesQuotesInLinks: ci/summary-page.sh's markdown_html
// puts bare URLs into href="…"; a double quote in the URL must not end the
// attribute (R467). Runs the script's real markdown_html under sh and awk.
func TestJenkinsReportEscapesQuotesInLinks(t *testing.T) {
	script := readRepoFile(t, "ci", "summary-page.sh")
	_, rest, ok := strings.Cut(script, "\nmarkdown_html() {")
	if !ok {
		t.Fatal("ci/summary-page.sh has no markdown_html function")
	}
	body, _, ok := strings.Cut(rest, "\n}\n")
	if !ok {
		t.Fatal("markdown_html has no closing brace")
	}
	if n := strings.Count(script, `gsub(/"/, "\\&quot;", s)`); n != 2 {
		t.Errorf("both esc() definitions must escape the double quote; %d do", n)
	}
	if n := strings.Count(script, `gsub("\047", "\\&#39;", s)`); n != 2 {
		t.Errorf("both esc() definitions must escape the single quote; %d do", n)
	}
	cmd := exec.Command("sh", "-c", "markdown_html() {"+body+"\n}\nmarkdown_html")
	cmd.Stdin = strings.NewReader("see https://a\"onfocus=alert(1) and 'x' here\n")
	raw, err := cmd.Output()
	if err != nil {
		t.Fatalf("markdown_html: %v", err)
	}
	out := string(raw)
	hrefs := regexp.MustCompile(`href="([^"]*)"`).FindAllStringSubmatch(out, -1)
	if len(hrefs) != 1 {
		t.Fatalf("want one well-formed href, got %d in %q", len(hrefs), out)
	}
	if got := hrefs[0][1]; got != "https://a&quot;onfocus=alert(1)" {
		t.Errorf("href = %q, want the quote escaped inside it", got)
	}
	if strings.Contains(out, `"onfocus`) || strings.Contains(out, "'x'") {
		t.Error("an unescaped quote reached the HTML: " + out)
	}
}
