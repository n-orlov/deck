package repocheck

import (
	"html"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// releasetip_test.go probes R502.2 (#153): deck/release ships only the tip of
// main, and the CI build URL, read from a file a CI agent wrote, is escaped
// where it goes into HTML. R518.5 (#217): the commit from that file is kept,
// and so reaches that HTML, only once it has passed the full-sha check.

// TestJenkinsfileReleaseRefusesNotTipOfMain runs the Checkout stage's real
// shell script, under sh -xe as Jenkins does, in a clone of a repository whose
// main has two commits: only the tip is released.
func TestJenkinsfileReleaseRefusesNotTipOfMain(t *testing.T) {
	stage, ok := jenkinsStage(readRepoFile(t, "Jenkinsfile.release"), "Checkout")
	if !ok {
		t.Fatal("Jenkinsfile.release has no Checkout stage")
	}
	_, rest, ok := strings.Cut(stage, "sh '''")
	script, _, closed := strings.Cut(rest, "'''")
	if !ok || !closed {
		t.Fatal("the Checkout stage has no sh ''' ''' script")
	}

	env := append(os.Environ(), "HOME="+t.TempDir(), "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Env = dir, env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	commit := func(dir, msg string) string {
		t.Helper()
		git(dir, "commit", "--quiet", "--allow-empty", "-m", msg)
		return git(dir, "rev-parse", "HEAD")
	}
	origin := t.TempDir()
	git(origin, "init", "--quiet", "-b", "main")
	older := commit(origin, "older")
	tip := commit(origin, "tip")
	git(origin, "checkout", "--quiet", "-b", "side")
	side := commit(origin, "side")
	git(origin, "checkout", "--quiet", "main")

	for name, c := range map[string]struct {
		head, release string
		refused       bool
	}{
		"tip":          {tip, tip, false},
		"older commit": {tip, older, true},
		"not on main":  {tip, side, true},
		// A checkout that is itself behind main does not make its HEAD the tip.
		"checkout behind main": {older, older, true},
	} {
		t.Run(name, func(t *testing.T) {
			work := t.TempDir()
			git(work, "clone", "--quiet", origin, ".")
			git(work, "checkout", "--quiet", "--detach", c.head)
			cmd := exec.Command("sh", "-xe", "-c", script)
			cmd.Dir, cmd.Env = work, append(slices.Clone(env), "RELEASE_SHA="+c.release)
			out, err := cmd.CombinedOutput()
			if !c.refused {
				if err != nil {
					t.Fatalf("the tip of main is refused: %v\n%s", err, out)
				}
				if got := git(work, "rev-parse", "HEAD"); got != c.release {
					t.Errorf("checked out %s, want %s", got, c.release)
				}
				return
			}
			if err == nil {
				t.Fatalf("released %s although the tip of main is %s\n%s", c.release, tip, out)
			}
			if want := c.release + " is not the tip of main"; !strings.Contains(string(out), want) {
				t.Errorf("the refusal does not say %q:\n%s", want, out)
			}
			if got := git(work, "rev-parse", "HEAD"); got != c.head {
				t.Errorf("a refused release still checked out %s", got)
			}
		})
	}
}

// The lines of post { always } that put the CI build URL into the summary: a
// link only under this Jenkins's own https URL, else the same escaped text.
const (
	releaseBuildURLEscaped = `htmlEscape(env.CI_BUILD_URL ?: '')`
	releaseBuildURLIsOurs  = `if (jenkinsBase.startsWith('https://') && (env.CI_BUILD_URL ?: '').startsWith(jenkinsBase)) {`
)

var releaseSummaryBuildURL = []string{
	`def jenkinsURL = env.JENKINS_URL ?: ''`,
	`def jenkinsBase = jenkinsURL.replaceAll('/+$', '') + '/'`,
	`def buildURL = ` + releaseBuildURLEscaped,
	`def ciBuild = 'CI build ' + buildURL`,
	releaseBuildURLIsOurs,
	`ciBuild = '<a href="' + buildURL + '">CI build</a>'`,
	`}`,
	`def text = params.VERSION + ' from ' + env.RELEASE_SHA + ' (' + ciBuild + ')'`,
}

// TestJenkinsfileReleaseEscapesBuildURL: every use of CI_BUILD_URL is its
// assignment, the console echo, the condition that decides on the link (which
// yields only true or false) or an htmlEscape call, and htmlEscape's
// replacements, applied in their order, leave nothing that ends an attribute
// or opens a tag.
func TestJenkinsfileReleaseEscapesBuildURL(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile.release")
	uses := 0
	for _, l := range jenkinsfileLines(jf) {
		if strings.HasPrefix(l, "env.CI_BUILD_URL = sh(") || l == releaseBuildURLIsOurs ||
			l == `echo 'Releasing ' + env.RELEASE_SHA + ' from ' + env.CI_BUILD_URL` {
			continue
		}
		uses += strings.Count(l, releaseBuildURLEscaped)
		if strings.Contains(strings.ReplaceAll(l, releaseBuildURLEscaped, ""), "CI_BUILD_URL") {
			t.Errorf("Jenkinsfile.release line %q uses the raw CI_BUILD_URL", l)
		}
	}
	_, post, ok := strings.Cut(jf, "\n  post {")
	if !ok {
		t.Fatal("Jenkinsfile.release has no pipeline-level post { } block")
	}
	if uses != 1 || !strings.Contains(post, `def buildURL = `+releaseBuildURLEscaped) ||
		!strings.Contains(post, "text: text)") {
		t.Errorf("the addSummary text does not carry the escaped build URL (%d escaped uses)", uses)
	}

	body, ok := groovyFunc(jf, "htmlEscape")
	if !ok {
		t.Fatal("Jenkinsfile.release defines no htmlEscape")
	}
	const hostile = `https://ci/1?a=&amp;"><img src=x onerror='alert(1)'>`
	out := hostile
	quoted := `('[^'\\]'|'\\''|"'")`
	for _, m := range regexp.MustCompile(`\.replace\(`+quoted+`, '([^']*)'\)`).FindAllStringSubmatch(body, -1) {
		from := m[1][1 : len(m[1])-1]
		out = strings.ReplaceAll(out, strings.TrimPrefix(from, `\`), m[2])
	}
	if strings.ContainsAny(out, `<>"'`) || html.UnescapeString(out) != hostile {
		t.Errorf("htmlEscape turns %q into %q", hostile, out)
	}
}

// TestJenkinsfileReleaseKeepsOnlyACheckedSha: post { always } puts
// env.RELEASE_SHA into the summary's HTML whether or not Candidate passed, so
// the one write to it follows directly on the full-sha check that error()s out
// of the stage, and the value checked is the value written.
func TestJenkinsfileReleaseKeepsOnlyACheckedSha(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile.release")
	write := regexp.MustCompile(`(^|[^$\w{])RELEASE_SHA['"]?\]?\s*=($|[^=~])|setProperty\([^)]*RELEASE_SHA`)
	var writes []string
	for _, l := range jenkinsfileLines(jf) {
		if write.MatchString(l) {
			writes = append(writes, l)
		}
	}
	if want := []string{"env.RELEASE_SHA = sha"}; !slices.Equal(writes, want) {
		t.Fatalf("Jenkinsfile.release writes RELEASE_SHA with %q, want only %q", writes, want)
	}

	stage, ok := jenkinsStage(jf, "Candidate")
	if !ok {
		t.Fatal("Jenkinsfile.release has no Candidate stage")
	}
	lines := jenkinsfileLines(stage)
	at := slices.Index(lines, writes[0])
	if at < 3 {
		t.Fatalf("the Candidate stage does not check the sha before %q", writes[0])
	}
	check := regexp.MustCompile(`^if \(!\(sha ==~ /(.*)/\)\) \{$`).FindStringSubmatch(lines[at-3])
	if check == nil || !strings.HasPrefix(lines[at-2], "error(") || lines[at-1] != "}" {
		t.Fatalf("%q does not follow a full-sha check that error()s: %q", writes[0], lines[at-3:at])
	}
	// ==~ matches the whole string, so the pattern is anchored here too.
	full := regexp.MustCompile(`^(?:` + check[1] + `)$`)
	sha := strings.Repeat("0123456789", 4)
	if !full.MatchString(sha) {
		t.Errorf("the check %q refuses the full sha %s", check[1], sha)
	}
	for _, bad := range []string{"", sha[:39], sha + "0", sha + "\n<b>", `<a href="https://evil.invalid">x</a>`, sha[:39] + "<"} {
		if full.MatchString(bad) {
			t.Errorf("the check %q accepts %q", check[1], bad)
		}
	}
}

// TestJenkinsfileReleaseLinksOnlyToJenkins: R530.3 (#225). The summary links
// the build URL only when JENKINS_URL, read so that unset is empty, is an
// https URL and the build URL starts with it ending in one '/'; otherwise the
// URL is the escaped plain text the summary starts from.
func TestJenkinsfileReleaseLinksOnlyToJenkins(t *testing.T) {
	_, post, ok := strings.Cut(readRepoFile(t, "Jenkinsfile.release"), "\n  post {")
	if !ok {
		t.Fatal("Jenkinsfile.release has no pipeline-level post { } block")
	}
	lines := jenkinsfileLines(post)
	want := releaseSummaryBuildURL
	at := slices.Index(lines, want[0])
	if at < 0 || len(lines) < at+len(want) || !slices.Equal(lines[at:at+len(want)], want) {
		t.Fatalf("post { } does not build the summary's build URL as\n%s", strings.Join(want, "\n"))
	}
	// Nothing outside those lines sets their values again or writes a second
	// link to the build.
	rest := slices.Concat(lines[:at], lines[at+len(want):])
	again := regexp.MustCompile(`\b(jenkinsURL|jenkinsBase|buildURL|ciBuild)\b|>CI build<`)
	for _, l := range rest {
		if again.MatchString(l) {
			t.Errorf("post { } line %q touches the build URL again", l)
		}
	}
}

// releaseSummaryLinks evaluates post { always }'s own decision on the link for
// one JENKINS_URL ("" is unset) and one CI_BUILD_URL: the jenkins* values it
// defines from env.JENKINS_URL and the if that compares them with the build
// URL. It reads the few Groovy forms those lines use, so no Groovy is needed.
func releaseSummaryLinks(t *testing.T, jenkinsURL, buildURL string) bool {
	t.Helper()
	_, post, ok := strings.Cut(readRepoFile(t, "Jenkinsfile.release"), "\n  post {")
	if !ok {
		t.Fatal("Jenkinsfile.release has no pipeline-level post { } block")
	}
	def := regexp.MustCompile(`^def (jenkins\w*) = (?:env\.JENKINS_URL \?: ''|(\w+)\.replaceAll\('([^'\\]*)', '([^'\\]*)'\) \+ '([^'\\]*)')$`)
	cond := regexp.MustCompile(`^if \((\w+)\.startsWith\('([^'\\]*)'\) && \(env\.CI_BUILD_URL \?: ''\)\.startsWith\((\w+)\)\) \{$`)
	values := map[string]string{}
	value := func(name string) string {
		v, ok := values[name]
		if !ok {
			t.Fatalf("post { } compares %q before defining it", name)
		}
		return v
	}
	for _, l := range jenkinsfileLines(post) {
		if m := def.FindStringSubmatch(l); m != nil {
			if m[2] == "" {
				values[m[1]] = jenkinsURL
			} else {
				values[m[1]] = regexp.MustCompile(m[3]).ReplaceAllString(value(m[2]), m[4]) + m[5]
			}
		} else if strings.HasPrefix(l, "def jenkins") {
			t.Fatalf("post { } line %q is not a form this test can evaluate", l)
		} else if m := cond.FindStringSubmatch(l); m != nil {
			return strings.HasPrefix(value(m[1]), m[2]) && strings.HasPrefix(buildURL, value(m[3]))
		}
	}
	t.Fatal("post { } has no condition on CI_BUILD_URL that this test can evaluate")
	return false
}

// TestJenkinsfileReleaseComparesWholeJenkinsAddress: R548 (#232). The build
// URL is compared with JENKINS_URL as a whole address, set with or without its
// final '/', so a host that only begins like this Jenkins's is not linked.
func TestJenkinsfileReleaseComparesWholeJenkinsAddress(t *testing.T) {
	const (
		good = "https://jenkins.example/job/deck/job/ci/job/main/1/"
		evil = "https://jenkins.example.evil/"
	)
	for _, c := range []struct {
		name, jenkinsURL, buildURL string
		link                       bool
	}{
		{"without slash, its own build", "https://jenkins.example", good, true},
		{"without slash, lookalike host", "https://jenkins.example", evil, false},
		{"with slash, its own build", "https://jenkins.example/", good, true},
		{"with slash, lookalike host", "https://jenkins.example/", evil, false},
		{"unset", "", good, false},
		{"not https", "http://jenkins.example/", "http://jenkins.example/job/deck/1/", false},
		{"scheme only", "https://", good, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := releaseSummaryLinks(t, c.jenkinsURL, c.buildURL); got != c.link {
				t.Errorf("with JENKINS_URL %q, build URL %q is linked: %v, want %v", c.jenkinsURL, c.buildURL, got, c.link)
			}
		})
	}
}
