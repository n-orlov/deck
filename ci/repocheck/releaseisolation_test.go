package repocheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/testexec"
)

// releaseisolation_test.go probes R502.1 (#154): the release shares neither
// its Go cache volume nor its CI image tag with another build, while deck/ci
// keeps deck-ci:local.

// TestJenkinsfileReleaseOwnVolumeAndImage: the volume's name is predictable,
// so one left by a crashed build or pre-created by another job must be removed
// before the image build (which reuses a volume that exists), not only in
// post; and the image tag carries the build number.
func TestJenkinsfileReleaseOwnVolumeAndImage(t *testing.T) {
	jf := readRepoFile(t, "Jenkinsfile.release")
	const remove = `sh 'docker volume rm -f "$DECK_CI_CACHE_VOLUME"'`
	build, ok := jenkinsStage(jf, "Build")
	if !ok {
		t.Fatal("Jenkinsfile.release has no Build stage")
	}
	lines := jenkinsfileLines(build)
	rm, img := slices.Index(lines, remove), slices.Index(lines, "sh 'ci/jenkins-image.sh'")
	if rm < 0 || img < 0 || rm > img {
		t.Errorf("the Build stage does not run %q (line %d), failing the release if it fails, before the image build (line %d)", remove, rm, img)
	}

	_, post, ok := strings.Cut(jf, "\n  post {")
	if !ok {
		t.Fatal("Jenkinsfile.release has no pipeline-level post { } block")
	}
	always, _, _ := strings.Cut(post, "\n    cleanup {")
	if !slices.Contains(jenkinsfileLines(always), `sh 'docker volume rm -f "$DECK_CI_CACHE_VOLUME" || true'`) {
		t.Error("post { always } does not remove the cache volume by its exact name")
	}

	tag := regexp.MustCompile(`^DECK_CI_IMAGE = "[^":]+:[^":]*\$BUILD_NUMBER"$`)
	var set []string
	for _, l := range jenkinsfileLines(jf) {
		if strings.HasPrefix(l, "DECK_CI_IMAGE") || strings.Contains(l, "env.DECK_CI_IMAGE") {
			set = append(set, l)
		}
		if strings.Contains(l, "deck-ci:local") {
			t.Errorf("Jenkinsfile.release line %q uses the shared image tag", l)
		}
	}
	if len(set) != 1 || !tag.MatchString(set[0]) {
		t.Errorf("Jenkinsfile.release sets DECK_CI_IMAGE with %q, want one tag containing $BUILD_NUMBER", set)
	}
}

// TestJenkinsImageBuildsAndUsesTheNamedImage runs the real ci/jenkins-image.sh
// against a docker that only records its arguments: every build and run takes
// $DECK_CI_IMAGE, or deck-ci:local without it. ci/run.sh takes the same image,
// and deck/ci sets no other, so it keeps deck-ci:local.
func TestJenkinsImageBuildsAndUsesTheNamedImage(t *testing.T) {
	root, err := repositoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		env  []string
		want string
	}{
		"named":    {[]string{"DECK_CI_IMAGE=deck-ci:release-7"}, "deck-ci:release-7"},
		"fallback": {nil, "deck-ci:local"},
	} {
		t.Run(name, func(t *testing.T) {
			bin := t.TempDir()
			log := filepath.Join(bin, "docker.log")
			// stat answers an owner that is never the caller's, so the chown runs too.
			fake := "#!/bin/sh\necho \"$*\" >>\"$DOCKER_LOG\"\ncase \"$*\" in *'--entrypoint stat'*) echo nobody:nobody ;; esac\n"
			if err := testexec.WriteFile(filepath.Join(bin, "docker"), []byte(fake), 0o755); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("sh", "ci/jenkins-image.sh")
			cmd.Dir = root
			cmd.Env = append([]string{"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
				"DOCKER_LOG=" + log, "DECK_CI_CACHE_VOLUME=vol"}, c.env...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("ci/jenkins-image.sh: %v\n%s", err, out)
			}
			raw, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			var builds, runs int
			for _, l := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
				args := strings.Fields(l)
				switch args[0] {
				case "build":
					builds++
				case "run":
					runs++
				default:
					continue
				}
				if !slices.Contains(args, c.want) {
					t.Errorf("docker %s: does not name %s", l, c.want)
				}
			}
			if builds != 1 || runs != 2 {
				t.Errorf("%d builds and %d runs, want 1 and 2 (stat, chown):\n%s", builds, runs, raw)
			}
		})
	}
	if !strings.Contains(readRepoFile(t, "ci", "run.sh"), "image=${DECK_CI_IMAGE:-deck-ci:local}") {
		t.Error("ci/run.sh does not run $DECK_CI_IMAGE (default deck-ci:local)")
	}
	for _, l := range jenkinsfileLines(readRepoFile(t, "Jenkinsfile")) {
		if strings.Contains(l, "DECK_CI_IMAGE") {
			t.Errorf("Jenkinsfile line %q names an image; deck/ci keeps deck-ci:local", l)
		}
	}
}
