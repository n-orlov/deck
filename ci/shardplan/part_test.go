package main

import (
	"regexp"
	"slices"
	"testing"
)

// TestPartTestsCoverEveryNameOnce: whatever the package holds when the shard
// runs, its parts together select every test exactly once.
func TestPartTestsCoverEveryNameOnce(t *testing.T) {
	names := []string{"TestE", "TestA", "TestD", "TestB", "TestC", "TestF", "TestG"}
	for n := 1; n <= 9; n++ {
		var got []string
		for i := 1; i <= n; i++ {
			got = append(got, partTests(names, i, n)...)
		}
		slices.Sort(got)
		if want := slices.Sorted(slices.Values(names)); !slices.Equal(got, want) {
			t.Errorf("%d parts select %v, want %v", n, got, want)
		}
	}
}

func TestPartMemberRoundTrip(t *testing.T) {
	pkg, i, n, err := parsePart(partMember("example.com/m/p", 2, 3))
	if err != nil || pkg != "example.com/m/p" || i != 2 || n != 3 {
		t.Fatalf("parsePart = %q %d %d %v", pkg, i, n, err)
	}
	for _, bad := range []string{"", "p", "#1/2", "p#", "p#1", "p#0/2", "p#3/2", "p#a/2", "p#1/b"} {
		if _, _, _, err := parsePart(bad); err == nil {
			t.Errorf("parsePart(%q) accepted it", bad)
		}
	}
}

func TestIsTestName(t *testing.T) {
	for name, want := range map[string]bool{
		"Test": true, "TestA": true, "Test_a": true, "Test1": true, "FuzzA": true, "ExampleA": true,
		"TestMain": false, "Testify": false, "helper": false, "BenchmarkA": false,
	} {
		if got := isTestName(name); got != want {
			t.Errorf("isTestName(%q) = %v, want %v", name, got, want)
		}
	}
}

// TestPartPatternOverThisPackage reads real test files: the two halves of
// this very package select each of its tests once.
func TestPartPatternOverThisPackage(t *testing.T) {
	names, err := packageTests(".")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(names, "TestPartPatternOverThisPackage") {
		t.Fatalf("packageTests misses this test: %v", names)
	}
	var halves []*regexp.Regexp
	for i := 1; i <= 2; i++ {
		p, err := partPattern(partMember(".", i, 2))
		if err != nil {
			t.Fatal(err)
		}
		halves = append(halves, regexp.MustCompile(p))
	}
	for _, name := range names {
		if halves[0].MatchString(name) == halves[1].MatchString(name) {
			t.Errorf("%s is not in exactly one half", name)
		}
	}
	for _, bad := range []string{"no part", "./absent#1/2", ".#9999/9999"} {
		if _, err := partPattern(bad); err == nil {
			t.Errorf("partPattern(%q) succeeded", bad)
		}
	}
}
