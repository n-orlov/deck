// shardplan_test.go is task 002's pin (R471 part 2): the checked-in
// ci/shard-plan.json must partition the live repository -- every package
// `go list ./...` names and every features/*.feature file present appears
// exactly once in the plan of its kind. Weights are scheduling estimates,
// never a gate; only a missing, duplicated or foreign member is a defect.
package repocheck

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
)

// planShard mirrors one shard of ci/shard-plan.json (the ci/shardplan
// output shape); only id, kind and members matter to this pin.
type planShard struct {
	ID      string   `json:"id"`
	Kind    string   `json:"kind"`
	Weight  float64  `json:"weight"`
	Members []string `json:"members"`
}

type shardPlanFile struct {
	Target float64     `json:"target"`
	Shards []planShard `json:"shards"`
}

// checkPlanMembers verifies that the plan's unit shards hold exactly pkgs
// and its features shards exactly feats: each expected member once, no
// member twice, no member the repository does not have. It returns one
// error naming every offending member, or nil.
func checkPlanMembers(plan shardPlanFile, pkgs, feats []string) error {
	var problems []string
	for _, kind := range []struct {
		name string
		want []string
	}{{"unit", pkgs}, {"features", feats}} {
		seen := make(map[string]int)
		parts := make(map[string][]string)
		for _, s := range plan.Shards {
			if s.Kind != kind.name {
				continue
			}
			for _, m := range s.Members {
				pkg, part, split := strings.Cut(m, "#")
				if !split || kind.name != "unit" {
					seen[m]++
					continue
				}
				// ci/suite.sh takes one -run per `go test`, so a part is alone.
				if len(s.Members) != 1 {
					problems = append(problems, fmt.Sprintf("shard %s holds part %q beside other members", s.ID, m))
				}
				parts[pkg] = append(parts[pkg], part)
			}
		}
		// A package's parts count as the package once when they are exactly
		// 1/n .. n/n.
		for pkg, got := range parts {
			var want []string
			for i := range got {
				want = append(want, fmt.Sprintf("%d/%d", i+1, len(got)))
			}
			sort.Strings(got)
			sort.Strings(want)
			if !slices.Equal(got, want) {
				problems = append(problems, fmt.Sprintf("package %q is split into parts %v, want %v", pkg, got, want))
			}
			seen[pkg]++
		}
		for _, w := range kind.want {
			switch {
			case seen[w] == 0:
				problems = append(problems, fmt.Sprintf("%s member %q missing from the plan", kind.name, w))
			case seen[w] > 1:
				problems = append(problems, fmt.Sprintf("%s member %q listed %d times", kind.name, w, seen[w]))
			}
			delete(seen, w)
		}
		var foreign []string
		for m := range seen {
			foreign = append(foreign, m)
		}
		sort.Strings(foreign)
		for _, m := range foreign {
			problems = append(problems, fmt.Sprintf("%s member %q is not in the repository", kind.name, m))
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("%s", strings.Join(problems, "; "))
	}
	return nil
}

func readShardPlan(t *testing.T) shardPlanFile {
	t.Helper()
	var plan shardPlanFile
	if err := json.Unmarshal([]byte(readRepoFile(t, "ci", "shard-plan.json")), &plan); err != nil {
		t.Fatalf("ci/shard-plan.json does not parse: %v", err)
	}
	return plan
}

// goListPackages names every package of the module, exactly as
// `ci/run.sh go list ./...` from the repository root does.
func goListPackages(t *testing.T) []string {
	t.Helper()
	root, err := repositoryRoot()
	if err != nil {
		t.Fatalf("repositoryRoot: %v", err)
	}
	cmd := exec.Command("go", "list", "./...")
	cmd.Dir = root
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list ./...: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	var pkgs []string
	for _, line := range strings.Split(string(out), "\n") {
		if p := strings.TrimSpace(line); p != "" {
			pkgs = append(pkgs, p)
		}
	}
	if len(pkgs) == 0 {
		t.Fatal("go list ./... named no packages")
	}
	return pkgs
}

// featureFiles lists the features/*.feature files present, as
// repository-relative paths (the plan's features members).
func featureFiles(t *testing.T) []string {
	t.Helper()
	root, err := repositoryRoot()
	if err != nil {
		t.Fatalf("repositoryRoot: %v", err)
	}
	paths, err := filepath.Glob(filepath.Join(root, "features", "*.feature"))
	if err != nil {
		t.Fatalf("glob features: %v", err)
	}
	if len(paths) == 0 {
		t.Fatal("no features/*.feature files found")
	}
	feats := make([]string, 0, len(paths))
	for _, p := range paths {
		rel, err := filepath.Rel(root, p)
		if err != nil {
			t.Fatalf("rel %s: %v", p, err)
		}
		feats = append(feats, filepath.ToSlash(rel))
	}
	return feats
}

// clonePlan deep-copies a plan so a negative control can mutate it without
// touching the checked-in shape other tests read.
func clonePlan(plan shardPlanFile) shardPlanFile {
	out := shardPlanFile{Target: plan.Target, Shards: make([]planShard, len(plan.Shards))}
	for i, s := range plan.Shards {
		out.Shards[i] = planShard{ID: s.ID, Kind: s.Kind, Weight: s.Weight, Members: append([]string(nil), s.Members...)}
	}
	return out
}

func TestShardPlanCoversEveryPackageAndFeature(t *testing.T) {
	plan := readShardPlan(t)
	if err := checkPlanMembers(plan, goListPackages(t), featureFiles(t)); err != nil {
		t.Fatalf("ci/shard-plan.json: %v\nregenerate from a green push build's archived junit-merged: "+
			"ci/run.sh go run ./ci/shardplan -junit ci-results/junit-merged -target 90 -o ci/shard-plan.json", err)
	}
}

// TestShardPlanRejectsMissingPackage is the negative control for omission:
// a plan with one package dropped must be rejected, naming the package.
func TestShardPlanRejectsMissingPackage(t *testing.T) {
	plan := clonePlan(readShardPlan(t))
	pkgs, feats := goListPackages(t), featureFiles(t)
	removed := ""
	for i := range plan.Shards {
		if plan.Shards[i].Kind == "unit" && len(plan.Shards[i].Members) > 1 {
			removed = plan.Shards[i].Members[0]
			plan.Shards[i].Members = plan.Shards[i].Members[1:]
			break
		}
	}
	if removed == "" {
		t.Fatal("checked-in plan has no unit member to drop")
	}
	err := checkPlanMembers(plan, pkgs, feats)
	if err == nil || !strings.Contains(err.Error(), removed) || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("plan missing package %q: want a rejection naming it, got %v", removed, err)
	}
}

// TestShardPlanRejectsDuplicatedFeatureFile is the negative control for
// duplication: a plan listing one feature file twice must be rejected,
// naming the file.
func TestShardPlanRejectsDuplicatedFeatureFile(t *testing.T) {
	plan := clonePlan(readShardPlan(t))
	pkgs, feats := goListPackages(t), featureFiles(t)
	dup := feats[0]
	found := false
	for i := range plan.Shards {
		if plan.Shards[i].Kind == "features" {
			plan.Shards[i].Members = append(plan.Shards[i].Members, dup)
			found = true
			break
		}
	}
	if !found {
		t.Fatal("checked-in plan has no features shard to duplicate into")
	}
	err := checkPlanMembers(plan, pkgs, feats)
	if err == nil || !strings.Contains(err.Error(), dup) || !strings.Contains(err.Error(), "2 times") {
		t.Fatalf("plan listing %q twice: want a rejection naming it, got %v", dup, err)
	}
}

// TestShardPlanRejectsForeignMember pins repository membership: a member
// the repository does not have is a defect too, not silently carried.
func TestShardPlanRejectsForeignMember(t *testing.T) {
	plan := clonePlan(readShardPlan(t))
	pkgs, feats := goListPackages(t), featureFiles(t)
	foreign := "github.com/n-orlov/deck/internal/does-not-exist"
	for i := range plan.Shards {
		if plan.Shards[i].Kind == "unit" && !strings.Contains(plan.Shards[i].Members[0], "#") {
			plan.Shards[i].Members = append(plan.Shards[i].Members, foreign)
			break
		}
	}
	err := checkPlanMembers(plan, pkgs, feats)
	if err == nil || !strings.Contains(err.Error(), foreign) {
		t.Fatalf("plan with foreign member %q: want a rejection naming it, got %v", foreign, err)
	}
	// The unmutated plan still passes, so the controls above mutate copies only.
	if err := checkPlanMembers(readShardPlan(t), pkgs, feats); err != nil {
		t.Fatalf("checked-in plan: %v", err)
	}
}

// TestShardPlanRejectsMissingPart: dropping one part of a split package
// leaves its tests in no shard, so the plan must be rejected.
func TestShardPlanRejectsMissingPart(t *testing.T) {
	plan := clonePlan(readShardPlan(t))
	pkg := ""
	for i, s := range plan.Shards {
		if p, _, split := strings.Cut(s.Members[0], "#"); split {
			pkg = p
			plan.Shards = append(plan.Shards[:i], plan.Shards[i+1:]...)
			break
		}
	}
	if pkg == "" {
		t.Fatal("checked-in plan splits no package")
	}
	err := checkPlanMembers(plan, goListPackages(t), featureFiles(t))
	if err == nil || !strings.Contains(err.Error(), pkg) {
		t.Fatalf("plan missing a part of %q: want a rejection naming it, got %v", pkg, err)
	}
}
