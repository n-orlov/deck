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

// TestJenkinsfileReleaseEscapesBuildURL: every use of CI_BUILD_URL is its
// assignment, the console echo, or an htmlEscape call, and htmlEscape's
// replacements, applied in their order, leave nothing that ends an attribute
// or opens a tag.
func TestJenkinsfileReleaseEscapesBuildURL(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile.release")
	const escaped = `htmlEscape(env.CI_BUILD_URL ?: '')`
	uses := 0
	for _, l := range jenkinsfileLines(jf) {
		if strings.HasPrefix(l, "env.CI_BUILD_URL = sh(") ||
			l == `echo 'Releasing ' + env.RELEASE_SHA + ' from ' + env.CI_BUILD_URL` {
			continue
		}
		uses += strings.Count(l, escaped)
		if strings.Contains(strings.ReplaceAll(l, escaped, ""), "CI_BUILD_URL") {
			t.Errorf("Jenkinsfile.release line %q uses the raw CI_BUILD_URL", l)
		}
	}
	_, post, ok := strings.Cut(jf, "\n  post {")
	if !ok {
		t.Fatal("Jenkinsfile.release has no pipeline-level post { } block")
	}
	if uses != 1 || !strings.Contains(post, `' (<a href="' + `+escaped+` + '">CI build</a>)'`) ||
		!strings.Contains(post, "text: text)") {
		t.Errorf("the addSummary text does not link the escaped build URL (%d escaped uses)", uses)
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
