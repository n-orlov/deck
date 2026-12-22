package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
)

// Shard is one planned shard: its id (unit-NN / features-NN), its kind, its
// recorded weight in seconds (rounded to milliseconds) and its members --
// package paths, or one part of a package (part.go), for kind "unit",
// features/*.feature paths for kind "features".
type Shard struct {
	ID      string   `json:"id"`
	Kind    string   `json:"kind"`
	Weight  float64  `json:"weight"`
	Members []string `json:"members"`
}

// Plan is the checked-in ci/shard-plan.json shape.
type Plan struct {
	Target float64 `json:"target"`
	Shards []Shard `json:"shards"`
}

// member is one package or feature file with its recorded weight.
type member struct {
	name   string
	weight float64
}

// buildPlan cuts the unit and features members into shards toward target.
// Members the JUnit never saw carry weight 0 and are still placed. When two
// feature files share a Feature: title, the first in path order carries the
// recorded weight and the others weigh 0, so the weight is never counted
// twice. A package heavier than the target is cut into ceil(weight/target)
// parts, each the only member of its own shard.
func buildPlan(pkgs []string, feats []featureFile, unitWeights, featureWeights map[string]float64, target float64) Plan {
	plan := Plan{Target: target}
	units := make([]member, 0, len(pkgs))
	for _, p := range pkgs {
		w := unitWeights[p]
		n := int(math.Ceil(w / target))
		if n < 2 {
			units = append(units, member{name: p, weight: w})
			continue
		}
		for i := 1; i <= n; i++ {
			part := []member{{name: partMember(p, i, n), weight: w / float64(n)}}
			plan.Shards = append(plan.Shards, shardOf("unit", len(plan.Shards), part))
		}
	}
	files := make([]member, 0, len(feats))
	seenTitle := make(map[string]bool, len(feats))
	for _, f := range feats {
		w := 0.0
		if f.title != "" && !seenTitle[f.title] {
			w = featureWeights[f.title]
			seenTitle[f.title] = true
		}
		files = append(files, member{name: f.path, weight: w})
	}
	for _, g := range partition(units, target) {
		plan.Shards = append(plan.Shards, shardOf("unit", len(plan.Shards), g))
	}
	n := len(plan.Shards)
	for _, g := range partition(files, target) {
		plan.Shards = append(plan.Shards, shardOf("features", len(plan.Shards)-n, g))
	}
	return plan
}

func shardOf(kind string, idx int, members []member) Shard {
	names := make([]string, 0, len(members))
	weight := 0.0
	for _, m := range members {
		names = append(names, m.name)
		weight += m.weight
	}
	return Shard{
		ID:      fmt.Sprintf("%s-%02d", kind, idx+1),
		Kind:    kind,
		Weight:  math.Round(weight*1000) / 1000,
		Members: names,
	}
}

// partition is longest-processing-time-first greedy list scheduling: members
// sorted by weight descending (ties by name ascending) go one by one onto
// the currently lightest shard, with k = ceil(total/target) shards, capped
// at one per member. Equal-load ties go to the shard with the fewest
// members, then the lowest-numbered shard: zero-weight members therefore
// spread round-robin over the still-empty shards instead of piling into the
// first one, and every emitted shard is nonempty (k <= member count, and
// the empty shards left after the positive-weight members are placed never
// outnumber the zero-weight members still to place). When the last member
// lands, its shard's load before the placement is at most total/k <= target,
// so no shard ends above target + its largest single member. Members inside
// each shard are sorted by name, making the result deterministic for the
// same input.
func partition(members []member, target float64) [][]member {
	if len(members) == 0 {
		return nil
	}
	sorted := append([]member(nil), members...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].weight != sorted[j].weight {
			return sorted[i].weight > sorted[j].weight
		}
		return sorted[i].name < sorted[j].name
	})
	total := 0.0
	for _, m := range sorted {
		total += m.weight
	}
	k := int(math.Ceil(total / target))
	if k < 1 {
		k = 1
	}
	if k > len(sorted) {
		k = len(sorted)
	}
	groups := make([][]member, k)
	loads := make([]float64, k)
	for _, m := range sorted {
		best := lightestShard(loads, groups)
		groups[best] = append(groups[best], m)
		loads[best] += m.weight
	}
	for _, g := range groups {
		sort.Slice(g, func(i, j int) bool { return g[i].name < g[j].name })
	}
	return groups
}

// printPlan reads a checked-in plan JSON and prints one TSV line per shard:
// id, kind, comma-separated members. The Jenkinsfile's Prepare stage reads
// the plan through this mode (the CI image carries no JSON parser), so a
// malformed or empty plan fails Prepare loudly instead of fanning out zero
// shards. Weights are scheduling estimates and are not printed.
func printPlan(path string) error {
	data, err := os.ReadFile(path) //nolint:gosec // G304: the path is the checked-in plan the caller names
	if err != nil {
		return err
	}
	var plan Plan
	if err := json.Unmarshal(data, &plan); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	tsv, err := planTSV(plan)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	_, err = os.Stdout.WriteString(tsv)
	return err
}

// planTSV renders a plan as the TSV text -print emits, validating every
// shard on the way: an empty or malformed plan is an error, never zero lines.
func planTSV(plan Plan) (string, error) {
	if len(plan.Shards) == 0 {
		return "", errors.New("plan names no shards")
	}
	var out strings.Builder
	for _, s := range plan.Shards {
		if s.ID == "" || (s.Kind != "unit" && s.Kind != "features") || len(s.Members) == 0 {
			return "", fmt.Errorf("shard %+v is not a unit/features shard with members", s)
		}
		fmt.Fprintf(&out, "%s\t%s\t%s\n", s.ID, s.Kind, strings.Join(s.Members, ","))
	}
	return out.String(), nil
}

// lightestShard picks the shard a member lands on: the lowest load, ties to
// the fewest members, then the lowest-numbered shard.
func lightestShard(loads []float64, groups [][]member) int {
	best := 0
	for i := 1; i < len(loads); i++ {
		if loads[i] < loads[best] ||
			(loads[i] == loads[best] && len(groups[i]) < len(groups[best])) {
			best = i
		}
	}
	return best
}

// renderPlan marshals the plan deterministically: fixed field order, sorted
// members, two-space indent and a trailing newline.
func renderPlan(plan Plan) ([]byte, error) {
	data, err := json.MarshalIndent(plan, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}
