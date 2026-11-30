// jenkinsfile_test.go probes the Jenkinsfile (deck/ci, deck's CI since the
// move off GitHub Actions) and Jenkinsfile.release (deck/release): the CI
// stages run in the documented order, the extended lane is scheduled on main,
// the quality gates and reports stay wired in, only a fully green main build
// leaves a release candidate, and the release job publishes exactly that
// commit without pushing a tag. Plain text matching; both files are small and
// declarative.
package repocheck

import (
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

var stageRE = regexp.MustCompile(`stage\('([^']+)'\)\s*\{`)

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

func stageBefore(jf, first, second string) bool {
	fi, si := -1, -1
	for i, n := range jenkinsStages(jf) {
		if n == first && fi < 0 {
			fi = i
		}
		if n == second && si < 0 {
			si = i
		}
	}
	return fi >= 0 && si >= 0 && fi < si
}

func TestJenkinsfileStagesRunInOrder(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile")
	want := []string{"CI image", "Lint", "Suite", "Allure smoke", "Quality", "Stability"}
	if got := jenkinsStages(jf); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("stages = %q, want %q", got, want)
	}
	image, _ := jenkinsStage(jf, "CI image")
	if !strings.Contains(image, "sh 'ci/jenkins-image.sh'") {
		t.Error("the CI image stage does not run ci/jenkins-image.sh")
	}
	if !strings.Contains(readRepoFile(t, "ci", "jenkins-image.sh"), "docker build -t deck-ci:local -f ci/Dockerfile ci") {
		t.Error("ci/jenkins-image.sh does not build deck-ci:local from ci/Dockerfile")
	}
	suite, _ := jenkinsStage(jf, "Suite")
	if !strings.Contains(suite, "ci/run.sh ci/suite.sh") {
		t.Error("the Suite stage does not run ci/run.sh ci/suite.sh")
	}
}

// TestJenkinsfileNightlyLane: main is built nightly at 03:17, and a nightly
// (or EXTENDED) build adds -race, drops the vulnerability databases and runs
// three stability runs: one on the build's own node and two on any free
// phone executor, in parallel, their logs stashed back for the CI summary.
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
	if !strings.Contains(jf, "env.DECK_CI_GO_EXTRA_FLAGS = nightly ? '-race' : ''") {
		t.Error("a nightly build does not set DECK_CI_GO_EXTRA_FLAGS=-race")
	}
	quality, _ := jenkinsStage(jf, "Quality")
	if !strings.Contains(quality, "rm -rf /go-cache/trivy/db /go-cache/trivy/java-db /go-cache/xdg-cache/govulncheck") {
		t.Error("the nightly lane no longer drops the cached vulnerability databases before the quality gates")
	}
	stability, _ := jenkinsStage(jf, "Stability")
	if !strings.Contains(stability, "environment name: 'CI_NIGHTLY', value: 'true'") {
		t.Error("the Stability stage does not run on nightly builds only")
	}
	for _, want := range []string{
		"'run 1': { stabilityRun(1) }", // run 1 on the build's own node
		"[2, 3].each",                  // runs 2 and 3 ...
		"node('pmos && docker')",       // ... each on any free phone executor
		"parallel runs",
		"stash name: \"stability-${n}\"",
		"unstash \"stability-${n}\"",
		"/3 passed",
	} {
		if !strings.Contains(stability, want) {
			t.Errorf("the Stability stage lacks %q: three parallel runs with their logs brought back", want)
		}
	}
	if !strings.Contains(jf, "DECK_STABILITY_FIRST_RUN=${n} TMPDIR=\"\\$PWD/\\$DECK_CI_OUT/stability\" ci/stability.sh 1") {
		t.Error("stabilityRun does not run one numbered ci/stability.sh run into $DECK_CI_OUT/stability")
	}
}

func TestJenkinsfileRunsTheQualityGates(t *testing.T) {
	quality, ok := jenkinsStage(readRepoFile(t, "Jenkinsfile"), "Quality")
	if !ok {
		t.Fatal("the Jenkinsfile has no Quality stage")
	}
	if !strings.Contains(quality, `ci/run.sh ci/quality.sh "$DECK_CI_OUT"`) {
		t.Error(`the Quality stage does not run ci/run.sh ci/quality.sh "$DECK_CI_OUT"`)
	}
	if !strings.Contains(quality, "catchError(buildResult: 'FAILURE'") {
		t.Error("a failed quality gate no longer fails the build")
	}
}

// TestJenkinsfileNeverReleases: deck/ci builds branches only; releasing is
// deck/release's job. A main build that ends SUCCESS (post success {}, which
// runs after always {}, so an UNSTABLE build never qualifies) archives the
// release candidate, and deck/release may copy it.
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
		"writeFile file: 'ci-results/release-candidate.json'",
		`'{"commit": "' + env.GIT_COMMIT`,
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

// TestJenkinsfilePublishesReports: test results, the Allure report and the
// CI summary are on every build's page, red or green.
func TestJenkinsfilePublishesReports(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile")
	_, post, ok := strings.Cut(jf, "\n  post {")
	if !ok {
		t.Fatal("Jenkinsfile has no pipeline-level post { } block")
	}
	for _, want := range []string{
		"junit testResults: 'ci-results/junit-merged/*.xml'",
		"ci/jenkins-report.sh",
		"reportName: 'Allure'",
		"reportName: 'CI summary'",
		"addSummary(",
	} {
		if !strings.Contains(post, want) {
			t.Errorf("post { always } lacks %q", want)
		}
	}
}

// TestJenkinsfileDeclaresTheReadmeBadges: every badge the README shows from
// the public badge proxy is the plugin's "build" or declared by the
// Jenkinsfile, so none of them renders as "not run" forever, and each links
// to the run or report behind it.
func TestJenkinsfileDeclaresTheReadmeBadges(t *testing.T) {
	const prefix = "https://int21h.mooo.com/jenkins-static/deck/ci/main/"
	// Links open the run or report; they work on the tailnet only.
	// Per build: with keepAll, the job-level report URL has no files and errors.
	const jobURL = "https://jenkins.wisent-owl.ts.net/job/deck/job/ci/job/main/lastCompletedBuild/"
	readme := readRepoFile(t, "README.md")
	jf := readRepoFile(t, "Jenkinsfile")
	seen := 0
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
		if !strings.Contains(jf, "addEmbeddableBadgeConfiguration(id: '"+id+"'") {
			t.Errorf("README shows badge %q but the Jenkinsfile never declares it", id)
		}
	}
	if seen == 0 {
		t.Errorf("README shows no badges from %s", prefix)
	}
}

// TestJenkinsfilesNotifyTelegram: both jobs load the homelab shared library
// and post their result to Telegram from post { cleanup }, which runs after
// every other post condition, so the message carries the final result.
func TestJenkinsfilesNotifyTelegram(t *testing.T) {
	for _, name := range []string{"Jenkinsfile", "Jenkinsfile.release"} {
		jf := readRepoFile(t, name)
		lib := strings.Index(jf, "@Library('homelab') _")
		if lib < 0 || lib > strings.Index(jf, "\npipeline {") {
			t.Errorf("%s does not load @Library('homelab') before the pipeline", name)
		}
		_, post, ok := strings.Cut(jf, "\n  post {")
		if !ok {
			t.Errorf("%s has no pipeline-level post { } block", name)
			continue
		}
		_, cleanup, ok := strings.Cut(post, "\n    cleanup {")
		if !ok || !strings.Contains(cleanup, "notifyTelegram(notifyOn: 'ALL'") {
			t.Errorf("%s does not call notifyTelegram(notifyOn: 'ALL', ...) in post { cleanup }", name)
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

// TestJenkinsReportEscapesQuotesInLinks: ci/jenkins-report.sh's markdown_html
// puts bare URLs into href="…"; a double quote in the URL must not end the
// attribute (R467). Runs the script's real markdown_html under sh and awk.
func TestJenkinsReportEscapesQuotesInLinks(t *testing.T) {
	script := readRepoFile(t, "ci/jenkins-report.sh")
	_, rest, ok := strings.Cut(script, "\nmarkdown_html() {")
	if !ok {
		t.Fatal("ci/jenkins-report.sh has no markdown_html function")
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
		t.Errorf("an unescaped quote reached the HTML: %q", out)
	}
}
