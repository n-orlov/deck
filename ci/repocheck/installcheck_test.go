// installcheck_test.go: install.sh verifies the downloaded archive against
// checksums.txt and nothing else: releases are built by Jenkins and carry no
// GitHub build attestation, so the script never asks gh to verify one. The
// tests run the real script with a PATH holding only symlinks to the basic
// tools it needs plus fake gh/curl, so there is no network and a real gh on
// the host never leaks in.
package repocheck

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/testexec"
)

const fakeGH = `#!/bin/sh
echo "gh $*" >> "$FAKE_LOG"
case "$1 $2" in
  "auth status") [ "${FAKE_GH_AUTH:-1}" = 1 ]; exit $? ;;
  "release download")
    while [ $# -gt 0 ]; do
      case "$1" in -p) name=$2; shift ;; -D) dest=$2; shift ;; esac
      shift
    done
    cp "$FAKE_RELEASE/$name" "$dest/$name"; exit $? ;;
esac
exit 2
`

// fakeCurl is the download path and a local stub of the GitHub API: a URL
// under https://api.github.com/repos/n-orlov/deck/releases/ is answered from
// $FAKE_API/<path under releases/>.json (a missing file is a failed request),
// anything else is a release asset copied from $FAKE_RELEASE.
const fakeCurl = `#!/bin/sh
echo "curl $*" >> "$FAKE_LOG"
out=
while [ $# -gt 0 ]; do
  case "$1" in -o) out=$2; shift ;; https://*) url=$1 ;; esac
  shift
done
case "$url" in
  https://api.github.com/repos/n-orlov/deck/releases/*)
    f="$FAKE_API/${url#https://api.github.com/repos/n-orlov/deck/releases/}.json"
    [ -f "$f" ] || exit 22
    cat "$f"; exit 0 ;;
esac
cp "$FAKE_RELEASE/${url##*/}" "$out"
`

type installRun struct {
	out    string
	err    error
	dir    string   // DECK_INSTALL_DIR
	gh     []string // gh calls other than `auth status` and `release download`
	log    string
	binary bool
}

func tarball(t *testing.T) []byte {
	t.Helper()
	script := []byte("#!/bin/sh\necho deck vtest\n")
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "deck", Mode: 0o755, Size: int64(len(script))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(script); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// runInstall runs install.sh. withGH puts the fake gh on PATH; badSum publishes
// a checksums.txt that does not match the archive; env adds FAKE_*/DECK_*
// variables.
func runInstall(t *testing.T, withGH, badSum bool, env ...string) installRun {
	t.Helper()
	return runInstallAPI(t, withGH, badSum, immutableAPI("vtest", "true"), env...)
}

// immutableAPI is the stub API's answers for a release tag whose "immutable"
// member is the given JSON literal (an empty literal leaves the member out):
// releases/latest names tag, releases/tags/<tag> is the release.
func immutableAPI(tag, immutable string) map[string]string {
	member := ""
	if immutable != "" {
		member = fmt.Sprintf("  \"immutable\": %s,\n", immutable)
	}
	release := fmt.Sprintf("{\n  \"id\": 1,\n  \"tag_name\": %q,\n%s  \"draft\": false\n}\n", tag, member)
	return map[string]string{"latest": release, "tags/" + tag: release}
}

// hostAwks lists every distinct awk on the host (the one-true-awk that macOS
// ships as nawk/original-awk, mawk, gawk, busybox's), so install.sh's JSON
// reading is exercised under each one found, not only the default awk.
func hostAwks(t *testing.T) []string {
	t.Helper()
	var found []string
	seen := map[string]bool{}
	for _, name := range []string{"awk", "nawk", "original-awk", "mawk", "gawk", "busybox"} {
		p, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		resolved, err := filepath.EvalSymlinks(p)
		if err != nil || seen[resolved] {
			continue
		}
		seen[resolved] = true
		if name == "busybox" {
			if exec.Command(p, "awk", "BEGIN{}").Run() != nil {
				continue
			}
			found = append(found, "#!/bin/sh\nexec "+fmt.Sprintf("%q", p)+" awk \"$@\"\n")
			continue
		}
		found = append(found, "#!/bin/sh\nexec "+fmt.Sprintf("%q", p)+" \"$@\"\n")
	}
	if len(found) == 0 {
		t.Fatal("no awk on PATH")
	}
	return found
}

// runInstallAPI is runInstall with the stub GitHub API serving api: a map from
// the path under releases/ to the JSON answer. A path not in it fails the request.
func runInstallAPI(t *testing.T, withGH, badSum bool, api map[string]string, env ...string) installRun {
	t.Helper()
	return runInstallAwk(t, hostAwks(t)[0], withGH, badSum, api, env...)
}

// runInstallAwk is runInstallAPI with awk being the script awkScript (a
// wrapper that runs one particular awk implementation).
func runInstallAwk(t *testing.T, awkScript string, withGH, badSum bool, api map[string]string, env ...string) installRun {
	t.Helper()
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" || runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		t.Skipf("install.sh does not support %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	root, err := repositoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	release, bin, home := filepath.Join(tmp, "release"), filepath.Join(tmp, "bin"), filepath.Join(tmp, "home")
	apiDir := filepath.Join(tmp, "api")
	for _, d := range []string{release, bin, home, filepath.Join(apiDir, "tags")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	asset := fmt.Sprintf("deck_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	archive := tarball(t)
	sum := sha256.Sum256(archive)
	if badSum {
		sum = sha256.Sum256([]byte("not the archive"))
	}
	for name, data := range map[string][]byte{asset: archive, "checksums.txt": []byte(fmt.Sprintf("%x  %s\n", sum, asset))} {
		if err := os.WriteFile(filepath.Join(release, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for path, answer := range api {
		if err := os.WriteFile(filepath.Join(apiDir, path+".json"), []byte(answer), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, tool := range []string{"sh", "uname", "tr", "mktemp", "rm", "grep", "sha256sum", "shasum", "tar", "mkdir", "cp", "chmod", "mv", "cat", "gzip"} {
		if p, err := exec.LookPath(tool); err == nil {
			if err := os.Symlink(p, filepath.Join(bin, tool)); err != nil {
				t.Fatal(err)
			}
		}
	}
	fakes := map[string]string{"curl": fakeCurl, "awk": awkScript}
	if withGH {
		fakes["gh"] = fakeGH
	}
	for name, body := range fakes {
		if err := testexec.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	logPath := filepath.Join(tmp, "calls.log")
	dir := filepath.Join(tmp, "install")
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(sh, filepath.Join(root, "install.sh"))
	cmd.Env = append([]string{"PATH=" + bin, "HOME=" + home, "DECK_INSTALL_DIR=" + dir, "FAKE_RELEASE=" + release, "FAKE_API=" + apiDir, "FAKE_LOG=" + logPath}, env...)
	out, runErr := cmd.CombinedOutput()
	logged, _ := os.ReadFile(logPath)
	res := installRun{out: string(out), err: runErr, dir: dir, log: string(logged)}
	_, statErr := os.Stat(filepath.Join(dir, "deck"))
	res.binary = statErr == nil
	for _, line := range strings.Split(res.log, "\n") {
		if strings.HasPrefix(line, "gh ") && !strings.HasPrefix(line, "gh auth status") && !strings.HasPrefix(line, "gh release download") {
			res.gh = append(res.gh, line)
		}
	}
	return res
}

func TestInstallScriptChecksumOnly(t *testing.T) {
	t.Run("an authenticated gh downloads and nothing else", func(t *testing.T) {
		r := runInstall(t, true, false)
		if r.err != nil || !r.binary {
			t.Fatalf("want a successful install, err=%v binary=%v\n%s", r.err, r.binary, r.out)
		}
		if !strings.Contains(r.log, "gh release download") {
			t.Errorf("with an authenticated gh the downloads go through gh:\n%s", r.log)
		}
		for _, line := range strings.Split(r.log, "\n") {
			if strings.HasPrefix(line, "curl ") && !strings.Contains(line, "https://api.github.com/repos/n-orlov/deck/releases/") {
				t.Errorf("with an authenticated gh curl only reads the release API, got %q", line)
			}
		}
		if len(r.gh) != 0 {
			t.Errorf("want no gh call beyond auth status and release download, got %q", r.gh)
		}
	})
	t.Run("no gh downloads through curl", func(t *testing.T) {
		r := runInstall(t, false, false)
		if r.err != nil || !r.binary {
			t.Fatalf("want a successful install, err=%v binary=%v\n%s", r.err, r.binary, r.out)
		}
		if !strings.Contains(r.log, "curl ") {
			t.Errorf("without gh the downloads go through curl:\n%s", r.log)
		}
	})
	t.Run("an unauthenticated gh counts as no gh", func(t *testing.T) {
		r := runInstall(t, true, false, "FAKE_GH_AUTH=0")
		if r.err != nil || !r.binary || len(r.gh) != 0 || !strings.Contains(r.log, "curl ") {
			t.Fatalf("want a curl install and no other gh call, err=%v binary=%v gh=%q\n%s", r.err, r.binary, r.gh, r.log)
		}
	})
	t.Run("a checksum mismatch exits non-zero and installs nothing", func(t *testing.T) {
		for _, withGH := range []bool{true, false} {
			r := runInstall(t, withGH, true)
			if r.err == nil || r.binary {
				t.Fatalf("gh=%v: want a non-zero exit and no deck installed, err=%v binary=%v\n%s", withGH, r.err, r.binary, r.out)
			}
			if _, err := os.Stat(r.dir); err == nil {
				t.Errorf("gh=%v: install dir %s was created", withGH, r.dir)
			}
		}
	})
	t.Run("the script has no attestation step", func(t *testing.T) {
		root, err := repositoryRoot()
		if err != nil {
			t.Fatal(err)
		}
		body, err := os.ReadFile(filepath.Join(root, "install.sh"))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.ToLower(string(body)), "attest") {
			t.Error("install.sh mentions attestation; releases carry none and the checksum is the only check")
		}
	})
}

// curlURLs are the URLs install.sh's curl calls asked for, in order.
func curlURLs(log string) []string {
	var urls []string
	for _, line := range strings.Split(log, "\n") {
		if !strings.HasPrefix(line, "curl ") {
			continue
		}
		for _, f := range strings.Fields(line) {
			if strings.HasPrefix(f, "https://") {
				urls = append(urls, f)
			}
		}
	}
	return urls
}

const apiBase = "https://api.github.com/repos/n-orlov/deck/releases/"

func TestInstallScriptRequiresAnImmutableRelease(t *testing.T) {
	for _, withGH := range []bool{true, false} {
		mode := map[bool]string{true: "gh", false: "curl"}[withGH]
		t.Run(mode+": a release reporting immutable false is refused with nothing installed", func(t *testing.T) {
			for _, version := range []string{"latest", "v1.2.3"} {
				var env []string
				if version != "latest" {
					env = []string{"DECK_VERSION=" + version}
				}
				r := runInstallAPI(t, withGH, false, immutableAPI("v1.2.3", "false"), env...)
				if r.err == nil || r.binary {
					t.Fatalf("%s: want a non-zero exit and no deck installed, err=%v binary=%v\n%s", version, r.err, r.binary, r.out)
				}
				if _, err := os.Stat(r.dir); err == nil {
					t.Errorf("%s: install dir %s was created", version, r.dir)
				}
				if !strings.Contains(r.out, "immutable") || !strings.Contains(r.out, "DECK_REQUIRE_IMMUTABLE=0") {
					t.Errorf("%s: the refusal should say the release is not immutable and name the opt-out:\n%s", version, r.out)
				}
				if strings.Contains(r.log, "release download") || strings.Contains(r.log, "releases/download/") {
					t.Errorf("%s: nothing is downloaded from a refused release:\n%s", version, r.log)
				}
			}
		})
		t.Run(mode+": a release reporting immutable true is installed, latest resolved to its tag", func(t *testing.T) {
			r := runInstallAPI(t, withGH, false, immutableAPI("v1.2.3", "true"))
			if r.err != nil || !r.binary {
				t.Fatalf("want a successful install, err=%v binary=%v\n%s", r.err, r.binary, r.out)
			}
			urls := curlURLs(r.log)
			if len(urls) < 2 || urls[0] != apiBase+"latest" || urls[1] != apiBase+"tags/v1.2.3" {
				t.Errorf("want releases/latest then releases/tags/v1.2.3 queried first, got %q", urls)
			}
			if withGH && !strings.Contains(r.log, "gh release download v1.2.3 ") {
				t.Errorf("the download should name the resolved tag:\n%s", r.log)
			}
			if !withGH && !strings.Contains(r.log, "/releases/download/v1.2.3/") {
				t.Errorf("the download should name the resolved tag:\n%s", r.log)
			}
		})
	}
	t.Run("GitHub's answer shapes are read: pretty-printed, minified, immutable last", func(t *testing.T) {
		// GitHub pretty-prints for curl (one member per line) and minifies for
		// other clients; "immutable" may close the object. A comma or quoted
		// "immutable" inside a string value (escaped there) is not the member.
		pretty := "{\n  \"id\": 1,\n  \"tag_name\": \"v1.2.3\",\n  \"name\": \"a, \\\"immutable\\\": false\",\n  \"draft\": false,\n  \"immutable\": true,\n  \"assets\": [{\"id\": 2, \"name\": \"x\"}]\n}\n"
		minified := `{"id":1,"tag_name":"v1.2.3","name":"a, \"immutable\": false","draft":false,"immutable":true,"assets":[{"id":2}]}`
		last := "{\n  \"tag_name\": \"v1.2.3\",\n  \"immutable\": true\n}\n"
		lastMin := `{"tag_name":"v1.2.3","immutable":true}`
		for _, awk := range hostAwks(t) {
			for name, release := range map[string]string{"pretty": pretty, "minified": minified, "immutable last": last, "immutable last, minified": lastMin} {
				r := runInstallAwk(t, awk, false, false, map[string]string{"latest": release, "tags/v1.2.3": release})
				if r.err != nil || !r.binary {
					t.Errorf("%s (%s): want a successful install, err=%v binary=%v\n%s", name, awk, r.err, r.binary, r.out)
				}
				refused := strings.Replace(release, `"immutable": true`, `"immutable": false`, 1)
				refused = strings.Replace(refused, `"immutable":true`, `"immutable":false`, 1)
				r = runInstallAwk(t, awk, false, false, map[string]string{"latest": refused, "tags/v1.2.3": refused})
				if r.err == nil || r.binary {
					t.Errorf("%s (%s) with immutable false: want a refusal, err=%v binary=%v\n%s", name, awk, r.err, r.binary, r.out)
				}
			}
		}
	})
	t.Run("only the top-level members count: a nested immutable or tag_name is not the release's", func(t *testing.T) {
		// A member of the same name inside a nested object or array (an
		// asset's, the author's, any metadata) says nothing about the release,
		// whether it comes before or after the top-level one.
		nestedFalseFirst := "{\n  \"metadata\": {\"immutable\": false, \"tag_name\": \"v9.9.9\"},\n  \"tag_name\": \"v1.2.3\",\n  \"immutable\": true\n}\n"
		nestedFalseFirstMin := `{"metadata":{"immutable":false,"tag_name":"v9.9.9"},"assets":[{"immutable":false}],"tag_name":"v1.2.3","immutable":true}`
		nestedTrueOnly := `{"author":{"immutable":true},"assets":[{"immutable":true,"tag_name":"v1.2.3"}],"tag_name":"v1.2.3"}`
		nestedTrueTopFalse := `{"author":{"login":"x","immutable":true},"tag_name":"v1.2.3","immutable":false,"assets":[{"immutable":true}]}`
		for _, awk := range hostAwks(t) {
			for name, release := range map[string]string{"nested false first": nestedFalseFirst, "nested false first, minified": nestedFalseFirstMin} {
				r := runInstallAwk(t, awk, false, false, map[string]string{"latest": release, "tags/v1.2.3": release})
				if r.err != nil || !r.binary {
					t.Errorf("%s (%s): want a successful install, err=%v binary=%v\n%s", name, awk, r.err, r.binary, r.out)
				}
				if urls := curlURLs(r.log); len(urls) < 2 || urls[1] != apiBase+"tags/v1.2.3" {
					t.Errorf("%s (%s): latest should resolve to the top-level tag v1.2.3, got %q", name, awk, urls)
				}
			}
			for name, release := range map[string]string{"nested true only": nestedTrueOnly, "nested true, top-level false": nestedTrueTopFalse} {
				r := runInstallAwk(t, awk, false, false, map[string]string{"latest": release, "tags/v1.2.3": release})
				if r.err == nil || r.binary {
					t.Errorf("%s (%s): want a refusal, err=%v binary=%v\n%s", name, awk, r.err, r.binary, r.out)
				}
			}
		}
	})
	t.Run("a pinned version queries only releases/tags/<tag>", func(t *testing.T) {
		r := runInstallAPI(t, false, false, immutableAPI("v1.2.3", "true"), "DECK_VERSION=v1.2.3")
		if r.err != nil || !r.binary {
			t.Fatalf("want a successful install, err=%v binary=%v\n%s", r.err, r.binary, r.out)
		}
		if urls := curlURLs(r.log); len(urls) == 0 || urls[0] != apiBase+"tags/v1.2.3" || strings.Contains(r.log, apiBase+"latest") {
			t.Errorf("want releases/tags/v1.2.3 queried and not releases/latest, got %q", urls)
		}
	})
	t.Run("an unusable answer refuses: field missing, not a boolean, request failing", func(t *testing.T) {
		cases := map[string]map[string]string{
			"field missing":         immutableAPI("v1.2.3", ""),
			"a string, not true":    immutableAPI("v1.2.3", `"true"`),
			"null":                  immutableAPI("v1.2.3", "null"),
			"no answer for the tag": {"latest": immutableAPI("v1.2.3", "true")["latest"]},
			"no answer for latest":  {},
		}
		for name, api := range cases {
			r := runInstallAPI(t, false, false, api)
			if r.err == nil || r.binary {
				t.Errorf("%s: want a non-zero exit and no deck installed, err=%v binary=%v\n%s", name, r.err, r.binary, r.out)
			}
		}
	})
	t.Run("an answer naming a tag that is not a tag is refused", func(t *testing.T) {
		api := immutableAPI("v1.2.3", "true")
		api["latest"] = strings.Replace(api["latest"], "v1.2.3", "../x", 1)
		r := runInstallAPI(t, false, false, api)
		if r.err == nil || r.binary {
			t.Fatalf("want a refusal, err=%v binary=%v\n%s", r.err, r.binary, r.out)
		}
	})
	t.Run("DECK_REQUIRE_IMMUTABLE=0 skips the check with a warning", func(t *testing.T) {
		for _, withGH := range []bool{true, false} {
			r := runInstallAPI(t, withGH, false, immutableAPI("v1.2.3", "false"), "DECK_REQUIRE_IMMUTABLE=0")
			if r.err != nil || !r.binary {
				t.Fatalf("gh=%v: want a successful install, err=%v binary=%v\n%s", withGH, r.err, r.binary, r.out)
			}
			if !strings.Contains(r.out, "warning") || !strings.Contains(r.out, "DECK_REQUIRE_IMMUTABLE=0") {
				t.Errorf("gh=%v: want a warning naming the opt-out:\n%s", withGH, r.out)
			}
			if strings.Contains(r.log, "api.github.com") {
				t.Errorf("gh=%v: the opt-out asks the API nothing:\n%s", withGH, r.log)
			}
		}
	})
	t.Run("only the exact value 0 opts out", func(t *testing.T) {
		for _, v := range []string{"", "1", "false", "00", " 0"} {
			r := runInstallAPI(t, false, false, immutableAPI("v1.2.3", "false"), "DECK_REQUIRE_IMMUTABLE="+v)
			if r.err == nil || r.binary {
				t.Errorf("DECK_REQUIRE_IMMUTABLE=%q: want a refusal, err=%v binary=%v", v, r.err, r.binary)
			}
		}
	})
}
