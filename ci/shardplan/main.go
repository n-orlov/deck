// Package main implements ci/shardplan, R471's shard planner.
//
//	go run ./ci/shardplan -junit ci-results/junit-merged -target 90 -o ci/shard-plan.json
//
// It is stdlib-only. Run from the repository root, it partitions the suite
// into weighted shards and writes the plan as JSON:
//
//   - unit shards partition every package `go list ./...` names (including
//     features/, for its non-TestFeatures functions), a package heavier than
//     the target cut into parts of its own tests (part.go);
//   - features shards partition every features/*.feature file present.
//
// Weights are recorded seconds from a merged whole-suite JUnit directory
// (-junit): junit-go.xml times its testsuites by package path, and
// junit-features.xml times its testsuites by the Feature: title line (godog
// names the suite after the feature's title, not its path), so each file's
// weight is looked up through its own Feature: line. A package or file the
// JUnit never saw is still placed, with weight 0.
//
// Each kind is cut toward -target seconds (default 90) by longest-processing-
// time greedy assignment into ceil(total/target) shards, so no shard exceeds
// the target by more than its largest single member. The output is
// deterministic for the same input: members are ordered by weight then name,
// equal-load ties go to the shard with the fewest members (so zero-weight
// members spread over the empty shards and every shard is nonempty), and
// members inside a shard are sorted by name. Weights are estimates for
// scheduling, never a gate.
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func main() {
	if err := runFlags(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "shardplan:", err)
		os.Exit(1)
	}
}

// runFlags parses args and dispatches: -tests names a part's tests, -print
// reads a plan, anything else plans. It returns errors instead of exiting, so the dispatch is testable
// in-process; main owns the exit.
func runFlags(args []string) error {
	fs := flag.NewFlagSet("shardplan", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	junitDir := fs.String("junit", "", "directory holding junit-go.xml and junit-features.xml of a merged whole-suite run")
	target := fs.Float64("target", 90, "target shard weight in recorded seconds")
	out := fs.String("o", "", "output JSON file (the shard plan)")
	printPath := fs.String("print", "", "print the named plan JSON as TSV lines (id, kind, comma-separated members) and exit; the Jenkinsfile's Prepare stage reads the plan this way")
	tests := fs.String("tests", "", "print the go test -run pattern of one package part (<package>#<i>/<n>) and exit; ci/suite.sh and ci/stability.sh select a part this way")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *tests != "" {
		pattern, err := partPattern(*tests)
		if err != nil {
			return err
		}
		fmt.Println(pattern)
		return nil
	}
	if *printPath != "" {
		return printPlan(*printPath)
	}
	return run(*junitDir, *target, *out)
}

func run(junitDir string, target float64, out string) error {
	if err := validatePlanArgs(junitDir, target, out); err != nil {
		return err
	}
	pkgs, err := listPackages()
	if err != nil {
		return err
	}
	feats, err := listFeatures("features")
	if err != nil {
		return err
	}
	unitWeights, err := readSuiteWeights(filepath.Join(junitDir, "junit-go.xml"))
	if err != nil {
		return err
	}
	featureWeights, err := readSuiteWeights(filepath.Join(junitDir, "junit-features.xml"))
	if err != nil {
		return err
	}
	data, err := renderPlan(buildPlan(pkgs, feats, unitWeights, featureWeights, target))
	if err != nil {
		return err
	}
	return os.WriteFile(out, data, 0o644) //nolint:gosec // G306: the plan is checked in and read by other tools, so it is world-readable by design
}

// validatePlanArgs checks the planning flags before any work runs.
func validatePlanArgs(junitDir string, target float64, out string) error {
	if junitDir == "" || out == "" {
		return errors.New("usage: shardplan -junit <dir> [-target <seconds>] -o <file>")
	}
	if math.IsNaN(target) || math.IsInf(target, 0) || target <= 0 {
		return fmt.Errorf("-target must be a positive number of seconds, got %v", target)
	}
	return nil
}

// listPackages names every package of the module the working directory
// belongs to, exactly as ci/suite.sh's unit pass sees them.
func listPackages() ([]string, error) {
	cmd := exec.Command("go", "list", "./...")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list ./...: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	var pkgs []string
	for _, line := range strings.Split(string(out), "\n") {
		if p := strings.TrimSpace(line); p != "" {
			pkgs = append(pkgs, p)
		}
	}
	if len(pkgs) == 0 {
		return nil, errors.New("go list ./... named no packages")
	}
	return pkgs, nil
}

// featureFile is one features/*.feature file and the title on its Feature:
// line, which is how godog's JUnit names the file's testsuite.
type featureFile struct {
	path  string
	title string
}

// listFeatures globs dir/*.feature in sorted order and reads each file's
// Feature: title. A file without a Feature: line keeps an empty title and
// simply never matches a JUnit suite (weight 0).
func listFeatures(dir string) ([]featureFile, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.feature"))
	if err != nil {
		return nil, err
	}
	feats := make([]featureFile, 0, len(paths))
	for _, p := range paths {
		title, err := featureTitle(p)
		if err != nil {
			return nil, err
		}
		feats = append(feats, featureFile{path: p, title: title})
	}
	return feats, nil
}

func featureTitle(path string) (string, error) {
	f, err := os.Open(path) //nolint:gosec // G304: the path comes from the tool's own glob of features/*.feature
	if err != nil {
		return "", err
	}
	defer f.Close() //nolint:errcheck // read-only handle; a Close error has nowhere useful to go
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), "Feature:"); ok {
			return strings.TrimSpace(rest), nil
		}
	}
	return "", sc.Err()
}
