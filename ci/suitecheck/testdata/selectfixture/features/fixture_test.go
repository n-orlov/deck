// Package features is the selectfixture's stand-in for the real Godog
// entry point (task 003, R472). Its TestFeatures honours the same
// environment contract features/godog_test.go does, so the shard-selection
// tests can run the repository's real ci/suite.sh against it:
//
//   - DECK_GODOG_PATHS: a comma-separated list of feature files (each
//     optionally carrying a :line suffix, like the real per-scenario rerun
//     selector); unset or empty means every *.feature in the package
//     directory. "Executing" a file here means reading it -- a named file
//     that does not exist fails the pass, and the executed list is recorded
//     to <SELECT_PROBE_DIR>/features-executed so the test can assert ONLY
//     the named files ran.
//   - DECK_GODOG_JUNIT: writes a minimal well-formed Godog-style JUnit file
//     with one passing testcase per executed file, so ci/suite.sh's merge
//     step (the real ci/junitflaky) has a primary input to fold.
//   - DECK_GODOG_ALLURE: writes one native *-result.json per executed file
//     under parentSuite "features", like the real formatter.
//
// It also records the raw DECK_GODOG_PATHS value it saw
// (<SELECT_PROBE_DIR>/features-paths-env) and whether a seeded DECK_SEED_PROBE
// leak reached it (<SELECT_PROBE_DIR>/features-deck-seed).
package features

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestFeatures(t *testing.T) {
	dir := os.Getenv("SELECT_PROBE_DIR")
	paths := os.Getenv("DECK_GODOG_PATHS")
	if dir != "" {
		if err := os.WriteFile(filepath.Join(dir, "features-paths-env"), []byte(paths), 0o644); err != nil {
			t.Fatalf("write features-paths-env probe: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, "features-deck-seed"), []byte(os.Getenv("DECK_SEED_PROBE")), 0o644); err != nil {
			t.Fatalf("write features-deck-seed probe: %v", err)
		}
	}

	var files []string
	if strings.TrimSpace(paths) == "" {
		matches, err := filepath.Glob("*.feature")
		if err != nil {
			t.Fatalf("glob feature files: %v", err)
		}
		files = matches
	} else {
		for _, candidate := range strings.Split(paths, ",") {
			candidate = strings.TrimSpace(candidate)
			if candidate == "" {
				continue
			}
			// The real selector also accepts <file>:<line> (the solo
			// scenario rerun); the line part names a scenario inside the
			// file, so the executed unit is still the file itself.
			if i := strings.LastIndex(candidate, ":"); i >= 0 {
				candidate = candidate[:i]
			}
			files = append(files, candidate)
		}
	}
	sort.Strings(files)
	for _, f := range files {
		if _, err := os.ReadFile(f); err != nil {
			t.Fatalf("selected feature file %s could not be executed: %v", f, err)
		}
	}
	if dir != "" {
		if err := os.WriteFile(filepath.Join(dir, "features-executed"), []byte(strings.Join(files, "\n")), 0o644); err != nil {
			t.Fatalf("write features-executed probe: %v", err)
		}
	}

	if junit := os.Getenv("DECK_GODOG_JUNIT"); junit != "" {
		var b strings.Builder
		b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n")
		fmt.Fprintf(&b, "<testsuites tests=\"%d\" failures=\"0\" errors=\"0\" time=\"0\">\n", len(files))
		fmt.Fprintf(&b, "\t<testsuite name=\"SelectFixture\" tests=\"%d\" failures=\"0\" errors=\"0\" time=\"0\">\n", len(files))
		for _, f := range files {
			fmt.Fprintf(&b, "\t\t<testcase name=%q status=\"passed\" time=\"0\"></testcase>\n", f)
		}
		b.WriteString("\t</testsuite>\n</testsuites>\n")
		if err := os.WriteFile(junit, []byte(b.String()), 0o644); err != nil {
			t.Fatalf("write DECK_GODOG_JUNIT %s: %v", junit, err)
		}
	}

	if allure := os.Getenv("DECK_GODOG_ALLURE"); allure != "" {
		if err := os.MkdirAll(allure, 0o755); err != nil {
			t.Fatalf("mkdir DECK_GODOG_ALLURE %s: %v", allure, err)
		}
		for i, f := range files {
			body := fmt.Sprintf(`{"uuid":"select-%d","historyId":"SelectFixture:%s","name":%q,"status":"passed","stage":"finished","start":%d,"stop":%d,"labels":[{"name":"parentSuite","value":"features"}],"steps":[],"attachments":[]}`,
				i, f, f, 10+i, 15+i)
			if err := os.WriteFile(filepath.Join(allure, fmt.Sprintf("select-%d-result.json", i)), []byte(body), 0o644); err != nil {
				t.Fatalf("write native Allure result for %s: %v", f, err)
			}
		}
	}
}
