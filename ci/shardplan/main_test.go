package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// These tests run the REAL planner binary over the checked-in fixture module
// (testdata/repo: eight packages named by go list ./..., six feature files)
// and the fixture merged JUnit (testdata/junit) with known per-package and
// per-scenario times. They prove R471's contract: members disjoint and
// complete (including members the JUnit never saw, placed with weight 0),
// every shard nonempty, no shard above target by more than its largest
// single member, and a byte-identical second run on the same input.

// binPath is the planner binary TestMain builds once for the whole package.
var binPath string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "shardplan-bin-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	binPath = filepath.Join(dir, "shardplan")
	cmd := exec.Command("go", "build", "-o", binPath, ".")
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "building shardplan:", err)
		_ = os.RemoveAll(dir)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// Known fixture weights in recorded seconds. delta, epsilon, zeta, eta and
// the unseen*.feature files are absent from the fixture JUnit and must still
// be placed, with weight 0 -- spread over the shards, never piled into one
// while other allocated shards stay empty.
var (
	fixtureUnitWeights = map[string]float64{
		"example.com/shardfixture/alpha":    90,
		"example.com/shardfixture/beta":     60,
		"example.com/shardfixture/gamma":    30,
		"example.com/shardfixture/features": 10,
		"example.com/shardfixture/delta":    0,
		"example.com/shardfixture/epsilon":  0,
		"example.com/shardfixture/zeta":     0,
		"example.com/shardfixture/eta":      0,
	}
	fixtureFeatureWeights = map[string]float64{
		"features/one.feature":     50,
		"features/two.feature":     40,
		"features/three.feature":   20,
		"features/unseen.feature":  0,
		"features/unseen2.feature": 0,
		"features/unseen3.feature": 0,
	}
)

func sortedKeys(w map[string]float64) []string {
	keys := make([]string, 0, len(w))
	for k := range w {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func absPath(t *testing.T, rel string) string {
	t.Helper()
	p, err := filepath.Abs(rel)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// runPlanner runs the binary once over the fixture module and JUnit and
// returns its exit code, output file bytes and stderr.
func runPlanner(t *testing.T, target float64, out string) (int, []byte, string) {
	t.Helper()
	cmd := exec.Command(binPath,
		"-junit", absPath(t, "testdata/junit"),
		"-target", strconv.FormatFloat(target, 'f', -1, 64),
		"-o", out)
	cmd.Dir = absPath(t, "testdata/repo")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	code := 0
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("running shardplan: %v", err)
		}
		code = ee.ExitCode()
	}
	data, readErr := os.ReadFile(out)
	if readErr != nil && code == 0 {
		t.Fatalf("shardplan exited 0 but wrote no plan: %v", readErr)
	}
	return code, data, stderr.String()
}

// runPlanTwice runs the planner twice on the same input, requires both runs
// to succeed and be byte-identical, and parses the plan.
func runPlanTwice(t *testing.T, target float64) Plan {
	t.Helper()
	dir := t.TempDir()
	code1, first, stderr1 := runPlanner(t, target, filepath.Join(dir, "plan1.json"))
	if code1 != 0 {
		t.Fatalf("first run exited %d: %s", code1, stderr1)
	}
	code2, second, stderr2 := runPlanner(t, target, filepath.Join(dir, "plan2.json"))
	if code2 != 0 {
		t.Fatalf("second run exited %d: %s", code2, stderr2)
	}
	if !bytes.Equal(first, second) {
		t.Fatalf("second run is not byte-identical:\nfirst:\n%s\nsecond:\n%s", first, second)
	}
	var plan Plan
	if err := json.Unmarshal(first, &plan); err != nil {
		t.Fatalf("plan is not valid JSON: %v", err)
	}
	return plan
}

// checkKind asserts one kind's shards: sequential ids, every shard
// nonempty, members disjoint and complete against the known fixture set,
// each shard's weight the sum of its members' known weights, and no shard
// above target by more than its largest single member.
func checkKind(t *testing.T, plan Plan, kind string, weights map[string]float64, target float64) {
	t.Helper()
	var shards []Shard
	for _, s := range plan.Shards {
		if s.Kind == kind {
			shards = append(shards, s)
		}
	}
	// A package heavier than the target is cut into ceil(weight/target)
	// parts, each alone in its shard; the rest are packed together.
	parts := 0
	if kind == "unit" {
		whole := make(map[string]float64)
		for m, w := range weights {
			n := int(math.Ceil(w / target))
			if n < 2 {
				whole[m] = w
				continue
			}
			for i := 1; i <= n; i++ {
				whole[partMember(m, i, n)] = w / float64(n)
			}
			parts += n
		}
		weights = whole
	}
	for _, s := range shards {
		if strings.Contains(s.Members[0], "#") && len(s.Members) != 1 {
			t.Errorf("%s: a package part shares its shard: %v", s.ID, s.Members)
		}
	}
	total := 0.0
	for m, w := range weights {
		if !strings.Contains(m, "#") {
			total += w
		}
	}
	wantCount := int(math.Ceil(total / target))
	if wantCount < 1 {
		wantCount = 1
	}
	if rest := len(weights) - parts; wantCount > rest {
		wantCount = rest
	}
	wantCount += parts
	if len(shards) != wantCount {
		t.Errorf("%s: got %d shards, want %d (the parts, plus ceil(rest/target) capped at one per member)", kind, len(shards), wantCount)
	}
	seen := make(map[string]bool)
	for i, s := range shards {
		wantID := fmt.Sprintf("%s-%02d", kind, i+1)
		if s.ID != wantID {
			t.Errorf("shard %d: id %q, want %q", i, s.ID, wantID)
		}
		if len(s.Members) == 0 {
			t.Errorf("%s: shard %s is empty; every allocated shard must carry members", kind, s.ID)
		}
		sum, largest := 0.0, 0.0
		for _, m := range s.Members {
			if seen[m] {
				t.Errorf("%s: member %q appears in more than one shard", kind, m)
			}
			seen[m] = true
			w, known := weights[m]
			if !known {
				t.Errorf("%s: member %q is not a fixture member", kind, m)
				continue
			}
			sum += w
			if w > largest {
				largest = w
			}
		}
		if got, want := s.Weight, math.Round(sum*1000)/1000; got != want {
			t.Errorf("%s: shard %s weight %v, want the member sum %v", kind, s.ID, got, want)
		}
		if s.Weight > target+largest+1e-9 {
			t.Errorf("%s: shard %s weight %v exceeds target %v by more than its largest member %v", kind, s.ID, s.Weight, target, largest)
		}
	}
	for _, m := range sortedKeys(weights) {
		if !seen[m] {
			t.Errorf("%s: member %q is missing from every shard", kind, m)
		}
	}
}

func TestShardplanPartitionsTheFixtureSuite(t *testing.T) {
	for _, target := range []float64{240, 100, 60, 25, 10, 2, 1} {
		t.Run(strconv.FormatFloat(target, 'f', -1, 64), func(t *testing.T) {
			plan := runPlanTwice(t, target)
			if plan.Target != target {
				t.Errorf("plan target %v, want %v", plan.Target, target)
			}
			checkKind(t, plan, "unit", fixtureUnitWeights, target)
			checkKind(t, plan, "features", fixtureFeatureWeights, target)
		})
	}
}

func TestShardplanRejectsBadUsage(t *testing.T) {
	cases := []struct {
		name string
		args func(t *testing.T) []string
	}{
		{"no -junit", func(t *testing.T) []string {
			return []string{"-o", filepath.Join(t.TempDir(), "plan.json")}
		}},
		{"no -o", func(t *testing.T) []string {
			return []string{"-junit", absPath(t, "testdata/junit")}
		}},
		{"zero target", func(t *testing.T) []string {
			return []string{"-junit", absPath(t, "testdata/junit"), "-target", "0", "-o", filepath.Join(t.TempDir(), "plan.json")}
		}},
		{"negative target", func(t *testing.T) []string {
			return []string{"-junit", absPath(t, "testdata/junit"), "-target", "-5", "-o", filepath.Join(t.TempDir(), "plan.json")}
		}},
		{"junit dir without the reports", func(t *testing.T) []string {
			return []string{"-junit", t.TempDir(), "-o", filepath.Join(t.TempDir(), "plan.json")}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command(binPath, tc.args(t)...)
			cmd.Dir = absPath(t, "testdata/repo")
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err := cmd.Run(); err == nil {
				t.Fatal("shardplan exited 0 on bad usage")
			}
			if stderr.Len() == 0 {
				t.Error("shardplan said nothing about why it failed")
			}
		})
	}
}

func TestPartitionEmptyAndOversized(t *testing.T) {
	if groups := partition(nil, 240); groups != nil {
		t.Errorf("partition of no members = %v, want nil", groups)
	}
	groups := partition([]member{{name: "big", weight: 1000}}, 10)
	if len(groups) != 1 || len(groups[0]) != 1 || groups[0][0].name != "big" {
		t.Errorf("a single member larger than the target must occupy one shard alone, got %v", groups)
	}
	plan := buildPlan(nil, nil, nil, nil, 240)
	if len(plan.Shards) != 0 {
		t.Errorf("empty input produced shards: %v", plan.Shards)
	}
}

func TestPartitionZeroWeightMembersFillEveryShard(t *testing.T) {
	// Two recorded members and four the JUnit never saw, cut at a target so
	// small that k caps at one shard per member: the four zero-weight
	// members must fill the four still-empty shards one each, not pile into
	// the first empty shard while the rest stay empty.
	members := []member{
		{name: "pkg/heavy", weight: 100},
		{name: "pkg/light", weight: 1},
		{name: "pkg/unseen-a", weight: 0},
		{name: "pkg/unseen-b", weight: 0},
		{name: "pkg/unseen-c", weight: 0},
		{name: "pkg/unseen-d", weight: 0},
	}
	groups := partition(members, 1)
	if len(groups) != len(members) {
		t.Fatalf("got %d shards, want %d (one per member)", len(groups), len(members))
	}
	seen := make(map[string]bool)
	for i, g := range groups {
		if len(g) == 0 {
			t.Errorf("shard %d is empty; zero-weight members must spread over every allocated shard", i)
		}
		for _, m := range g {
			if seen[m.name] {
				t.Errorf("member %q placed twice", m.name)
			}
			seen[m.name] = true
		}
	}
	if len(seen) != len(members) {
		t.Errorf("placed %d members, want %d", len(seen), len(members))
	}
}

func TestBuildPlanDuplicateFeatureTitlesWeighOnce(t *testing.T) {
	feats := []featureFile{
		{path: "features/a.feature", title: "Same title"},
		{path: "features/b.feature", title: "Same title"},
	}
	plan := buildPlan(nil, feats, nil, map[string]float64{"Same title": 40}, 240)
	if len(plan.Shards) != 1 {
		t.Fatalf("got %d shards, want 1", len(plan.Shards))
	}
	if got := plan.Shards[0].Weight; got != 40 {
		t.Errorf("shared title weighed %v, want 40 counted once", got)
	}
	if got := plan.Shards[0].Members; len(got) != 2 || got[0] != "features/a.feature" || got[1] != "features/b.feature" {
		t.Errorf("both files must still be placed, got %v", got)
	}
}

func TestReadSuiteWeightsBareRootAndRepeatedNames(t *testing.T) {
	dir := t.TempDir()
	bare := filepath.Join(dir, "bare.xml")
	if err := os.WriteFile(bare, []byte(`<testsuite name="pkg/a" time="12.5"></testsuite>`), 0o644); err != nil {
		t.Fatal(err)
	}
	w, err := readSuiteWeights(bare)
	if err != nil {
		t.Fatal(err)
	}
	if w["pkg/a"] != 12.5 {
		t.Errorf("bare testsuite root: weight %v, want 12.5", w["pkg/a"])
	}
	repeated := filepath.Join(dir, "repeated.xml")
	if err := os.WriteFile(repeated, []byte(`<testsuites><testsuite name="pkg/a" time="2"/><testsuite name="pkg/a" time="3"/></testsuites>`), 0o644); err != nil {
		t.Fatal(err)
	}
	w, err = readSuiteWeights(repeated)
	if err != nil {
		t.Fatal(err)
	}
	if w["pkg/a"] != 5 {
		t.Errorf("repeated suite names: weight %v, want 5", w["pkg/a"])
	}
}

// TestShardplanPrintsThePlanAsTSV: -print reads a plan JSON and prints one
// TSV line per shard (id, kind, comma-separated members) -- the form the
// Jenkinsfile's Prepare stage parses, since the CI image carries no JSON
// parser. The checked-in plan must print every shard it holds, in order.
func TestShardplanPrintsThePlanAsTSV(t *testing.T) {
	planPath := absPath(t, "../../ci/shard-plan.json")
	data, err := os.ReadFile(planPath)
	if err != nil {
		t.Fatal(err)
	}
	var plan Plan
	if err := json.Unmarshal(data, &plan); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(binPath, "-print", planPath)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("shardplan -print: %v\n%s", err, stderr.String())
	}
	var want strings.Builder
	for _, s := range plan.Shards {
		fmt.Fprintf(&want, "%s\t%s\t%s\n", s.ID, s.Kind, strings.Join(s.Members, ","))
	}
	if stdout.String() != want.String() {
		t.Errorf("-print output:\n%s\nwant:\n%s", stdout.String(), want.String())
	}
}

// TestShardplanPrintRejectsBadPlans: an empty, malformed or member-less plan
// fails -print loudly; Prepare must never fan out zero shards silently.
func TestShardplanPrintRejectsBadPlans(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"malformed JSON", `{"shards": [`},
		{"no shards", `{"target": 240, "shards": []}`},
		{"shard without members", `{"shards": [{"id": "unit-01", "kind": "unit", "weight": 1, "members": []}]}`},
		{"shard without id", `{"shards": [{"id": "", "kind": "unit", "weight": 1, "members": ["p"]}]}`},
		{"unknown kind", `{"shards": [{"id": "x-01", "kind": "other", "weight": 1, "members": ["p"]}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "plan.json")
			if err := os.WriteFile(path, []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(binPath, "-print", path)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err := cmd.Run(); err == nil {
				t.Fatal("shardplan -print exited 0 on a bad plan")
			}
			if stderr.Len() == 0 {
				t.Error("shardplan said nothing about why it failed")
			}
		})
	}
}

// The in-process tests below cover the planner's own entry points (run,
// listPackages, listFeatures, featureTitle, renderPlan, planTSV, printPlan)
// directly, so the package's coverage and CRAP gates measure them: the
// exec-based tests above prove the real binary's contract but their child
// process writes no coverage into the suite's covdata.

func TestRunPlansTheFixtureSuiteInProcess(t *testing.T) {
	junit := absPath(t, "testdata/junit")
	repo := absPath(t, "testdata/repo")
	out := filepath.Join(t.TempDir(), "plan.json")
	t.Chdir(repo)
	if err := run(junit, 240, out); err != nil {
		t.Fatalf("run: %v", err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var plan Plan
	if err := json.Unmarshal(data, &plan); err != nil {
		t.Fatal(err)
	}
	if plan.Target != 240 || len(plan.Shards) == 0 {
		t.Fatalf("plan target %v, %d shards; want 240 and a nonempty plan", plan.Target, len(plan.Shards))
	}
	kinds := map[string]int{}
	for _, s := range plan.Shards {
		kinds[s.Kind]++
		if len(s.Members) == 0 {
			t.Errorf("shard %s is empty", s.ID)
		}
	}
	if kinds["unit"] == 0 || kinds["features"] == 0 {
		t.Errorf("plan kinds %v; want both unit and features shards", kinds)
	}
}

func TestRunRejectsBadArgsInProcess(t *testing.T) {
	cases := []struct {
		name   string
		junit  string
		target float64
		out    string
	}{
		{"no junit", "", 240, "plan.json"},
		{"no out", "junit", 240, ""},
		{"zero target", "junit", 0, "plan.json"},
		{"negative target", "junit", -5, "plan.json"},
		{"NaN target", "junit", math.NaN(), "plan.json"},
		{"Inf target", "junit", math.Inf(1), "plan.json"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := run(tc.junit, tc.target, tc.out); err == nil {
				t.Fatal("run exited nil on bad args")
			}
		})
	}
}

func TestRunFailsOnMissingJunitInProcess(t *testing.T) {
	repo := absPath(t, "testdata/repo")
	out := filepath.Join(t.TempDir(), "plan.json")
	t.Chdir(repo)
	if err := run(t.TempDir(), 240, out); err == nil {
		t.Fatal("run exited nil with a junit dir holding no reports")
	}
}

func TestListPackagesFailsOutsideAModule(t *testing.T) {
	t.Chdir(t.TempDir())
	if _, err := listPackages(); err == nil {
		t.Fatal("listPackages exited nil outside a module")
	}
}

func TestListFeaturesAndFeatureTitleInProcess(t *testing.T) {
	dir := absPath(t, "testdata/repo/features")
	feats, err := listFeatures(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(feats) == 0 {
		t.Fatal("listFeatures named no fixture files")
	}
	for i, f := range feats {
		if i > 0 && feats[i-1].path >= f.path {
			t.Errorf("listFeatures not sorted: %q then %q", feats[i-1].path, f.path)
		}
		want, err := featureTitle(f.path)
		if err != nil || f.title != want {
			t.Errorf("%s: title %q, featureTitle says %q (err %v)", f.path, f.title, want, err)
		}
	}
	bare := filepath.Join(t.TempDir(), "bare.feature")
	if err := os.WriteFile(bare, []byte("  # no Feature: line here\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if title, err := featureTitle(bare); err != nil || title != "" {
		t.Errorf("featureTitle(bare) = %q, %v; want empty, nil", title, err)
	}
	if _, err := featureTitle(filepath.Join(t.TempDir(), "absent.feature")); err == nil {
		t.Error("featureTitle exited nil on a missing file")
	}
}

func TestRenderPlanInProcess(t *testing.T) {
	plan := Plan{Target: 240, Shards: []Shard{{ID: "unit-01", Kind: "unit", Weight: 1.5, Members: []string{"a", "b"}}}}
	data, err := renderPlan(plan)
	if err != nil {
		t.Fatal(err)
	}
	again, err := renderPlan(plan)
	if err != nil || !bytes.Equal(data, again) {
		t.Fatalf("renderPlan not deterministic (err %v)", err)
	}
	if !bytes.HasSuffix(data, []byte("\n")) {
		t.Error("renderPlan output has no trailing newline")
	}
	var back Plan
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	if back.Target != plan.Target || len(back.Shards) != 1 || back.Shards[0].ID != "unit-01" {
		t.Errorf("renderPlan round trip lost data: %+v", back)
	}
}

func TestPlanTSVInProcess(t *testing.T) {
	plan := Plan{Shards: []Shard{
		{ID: "unit-01", Kind: "unit", Members: []string{"p1", "p2"}},
		{ID: "features-01", Kind: "features", Members: []string{"features/a.feature"}},
	}}
	got, err := planTSV(plan)
	if err != nil {
		t.Fatal(err)
	}
	want := "unit-01\tunit\tp1,p2\nfeatures-01\tfeatures\tfeatures/a.feature\n"
	if got != want {
		t.Errorf("planTSV = %q, want %q", got, want)
	}
	bad := []struct {
		name string
		plan Plan
	}{
		{"no shards", Plan{}},
		{"no members", Plan{Shards: []Shard{{ID: "unit-01", Kind: "unit"}}}},
		{"no id", Plan{Shards: []Shard{{Kind: "unit", Members: []string{"p"}}}}},
		{"unknown kind", Plan{Shards: []Shard{{ID: "x-01", Kind: "other", Members: []string{"p"}}}}},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := planTSV(tc.plan); err == nil {
				t.Fatal("planTSV exited nil on a bad plan")
			}
		})
	}
}

func TestPrintPlanInProcess(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.json")
	if err := os.WriteFile(good, []byte(`{"target":240,"shards":[{"id":"unit-01","kind":"unit","weight":1,"members":["p"]}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	perr := printPlan(good)
	_ = w.Close()
	os.Stdout = old
	out, _ := io.ReadAll(r)
	if perr != nil {
		t.Fatalf("printPlan: %v", perr)
	}
	if string(out) != "unit-01\tunit\tp\n" {
		t.Errorf("printPlan wrote %q", out)
	}
	if err := printPlan(filepath.Join(dir, "absent.json")); err == nil {
		t.Error("printPlan exited nil on a missing file")
	}
	badJSON := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(badJSON, []byte(`{"shards": [`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := printPlan(badJSON); err == nil {
		t.Error("printPlan exited nil on malformed JSON")
	}
	empty := filepath.Join(dir, "empty.json")
	if err := os.WriteFile(empty, []byte(`{"shards":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := printPlan(empty); err == nil {
		t.Error("printPlan exited nil on an empty plan")
	}
}

func TestRunFlagsInProcess(t *testing.T) {
	junit := absPath(t, "testdata/junit")
	repo := absPath(t, "testdata/repo")
	planPath := absPath(t, "../../ci/shard-plan.json")
	out := filepath.Join(t.TempDir(), "plan.json")
	t.Chdir(repo)
	if err := runFlags([]string{"-junit", junit, "-target", "240", "-o", out}); err != nil {
		t.Fatalf("runFlags plan: %v", err)
	}
	if _, err := os.Stat(out); err != nil {
		t.Fatalf("runFlags wrote no plan: %v", err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	perr := runFlags([]string{"-print", planPath})
	_ = w.Close()
	os.Stdout = old
	outBytes, _ := io.ReadAll(r)
	if perr != nil {
		t.Fatalf("runFlags -print: %v", perr)
	}
	if !bytes.Contains(outBytes, []byte("unit-01\tunit\t")) {
		t.Errorf("runFlags -print wrote %q", outBytes)
	}
	if err := runFlags(nil); err == nil {
		t.Error("runFlags exited nil with no args")
	}
	if err := runFlags([]string{"-no-such-flag"}); err == nil {
		t.Error("runFlags exited nil on an unknown flag")
	}
}
