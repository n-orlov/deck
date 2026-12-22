package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A package heavier than the target is cut into parts, each a member named
// "<package>#<i>/<n>" and each a shard of its own (one `go test` takes one
// -run). A part never lists its tests in the plan: ci/suite.sh asks for them
// at run time (-tests), so a test added, renamed or removed lands in exactly
// one part without the plan being regenerated.

// partMember names part i (1-based) of n of pkg.
func partMember(pkg string, i, n int) string {
	return fmt.Sprintf("%s#%d/%d", pkg, i, n)
}

// parsePart reads a part member back.
func parsePart(member string) (pkg string, i, n int, err error) {
	bad := fmt.Errorf("%q is not a package part (<package>#<i>/<n>)", member)
	pkg, frac, ok := strings.Cut(member, "#")
	if !ok || pkg == "" {
		return "", 0, 0, bad
	}
	is, ns, ok := strings.Cut(frac, "/")
	if !ok {
		return "", 0, 0, bad
	}
	i, errI := strconv.Atoi(is)
	n, errN := strconv.Atoi(ns)
	if errI != nil || errN != nil || i < 1 || i > n {
		return "", 0, 0, bad
	}
	return pkg, i, n, nil
}

// partTests deals the sorted names out in turn: neighbours in name order
// cost about the same, so the parts come out even, and every name is in
// exactly one part.
func partTests(names []string, i, n int) []string {
	sorted := append([]string(nil), names...)
	sort.Strings(sorted)
	var out []string
	for k := i - 1; k < len(sorted); k += n {
		out = append(out, sorted[k])
	}
	return out
}

// partPattern is the -run pattern that selects one part's tests.
func partPattern(member string) (string, error) {
	pkg, i, n, err := parsePart(member)
	if err != nil {
		return "", err
	}
	names, err := packageTests(pkg)
	if err != nil {
		return "", err
	}
	tests := partTests(names, i, n)
	if len(tests) == 0 {
		return "", fmt.Errorf("%s selects no test: the package has %d", member, len(names))
	}
	for k, t := range tests {
		tests[k] = regexp.QuoteMeta(t)
	}
	return "^(" + strings.Join(tests, "|") + ")$", nil
}

// packageTests names every top-level function `go test` could run in pkg,
// read from the test files the build selects. Parsing them costs nothing
// next to compiling the test binary for `go test -list`.
func packageTests(pkg string) ([]string, error) {
	const format = `{{$d := .Dir}}{{range .TestGoFiles}}{{$d}}/{{.}}{{"\n"}}{{end}}{{range .XTestGoFiles}}{{$d}}/{{.}}{{"\n"}}{{end}}`
	cmd := exec.Command("go", "list", "-f", format, pkg) //nolint:gosec // G204: the package comes from the checked-in plan
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list %s: %w: %s", pkg, err, strings.TrimSpace(stderr.String()))
	}
	var names []string
	for _, path := range strings.Fields(string(out)) {
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Clean(path), nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		for _, d := range file.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil && isTestName(fn.Name.Name) {
				names = append(names, fn.Name.Name)
			}
		}
	}
	return names, nil
}

// isTestName follows `go test`: the prefix, then nothing or a character that
// is not a lower-case letter. TestMain is the runner, not a test.
func isTestName(name string) bool {
	if name == "TestMain" {
		return false
	}
	for _, prefix := range []string{"Test", "Fuzz", "Example"} {
		if rest, ok := strings.CutPrefix(name, prefix); ok {
			r, _ := utf8.DecodeRuneInString(rest)
			return rest == "" || !unicode.IsLower(r)
		}
	}
	return false
}
