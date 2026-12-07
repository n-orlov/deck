// mirror_test.go is task 005's probe (R482): the CI image pulls Go modules
// through hotel's LAN dependency cache first, in BOTH Dockerfile stages (the
// tools stage's ENV before its `go install` of golangci-lint/govulncheck), and
// trivy pulls its vulnerability DB through the LAN OCI mirror. The GOPROXY
// separator must be `|` (fall back on ANY error): the mirror is tailnet-only,
// so off-tailnet or down it must fall back to the public proxy -- a comma
// falls back only on 404/410, which an unreachable mirror never returns.
// GOSUMDB is never overridden (sum.golang.org direct; the cache answers 404
// on /sumdb/).
package repocheck

import (
	"fmt"
	"strings"
	"testing"
)

const (
	hotelGoProxy = "https://deps.wisent-owl.ts.net/go|https://proxy.golang.org|direct"
	hotelTrivyDB = "mirror.wisent-owl.ts.net/ghcr/aquasecurity/trivy-db"
)

// dockerStage is one FROM-delimited stage of a Dockerfile: its ENV
// assignments in instruction order, and the instruction index of its first
// `go install` RUN (-1 when it has none).
type dockerStage struct {
	name      string
	env       map[string]string
	envAt     map[string]int
	goInstall int
}

// parseDockerfileStages splits a Dockerfile into its stages, joining
// backslash continuations and skipping comments, so a multi-line ENV block
// is read as the single instruction it is.
func parseDockerfileStages(text string) []dockerStage {
	var logical []string
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if len(logical) > 0 && strings.HasSuffix(logical[len(logical)-1], "\\") {
			prev := logical[len(logical)-1]
			logical[len(logical)-1] = strings.TrimSuffix(prev, "\\") + " " + trimmed
			continue
		}
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		logical = append(logical, trimmed)
	}
	var stages []dockerStage
	for i, line := range logical {
		fields := strings.Fields(line)
		switch strings.ToUpper(fields[0]) {
		case "FROM":
			name := fmt.Sprintf("stage%d", len(stages))
			for j, f := range fields {
				if strings.EqualFold(f, "AS") && j+1 < len(fields) {
					name = strings.ToLower(fields[j+1])
				}
			}
			stages = append(stages, dockerStage{
				name:      name,
				env:       map[string]string{},
				envAt:     map[string]int{},
				goInstall: -1,
			})
		case "ENV":
			if len(stages) == 0 {
				continue
			}
			s := &stages[len(stages)-1]
			args := fields[1:]
			if len(args) >= 2 && !strings.Contains(args[0], "=") {
				// Legacy `ENV key value` form: the rest is one value.
				s.env[args[0]] = strings.Join(args[1:], " ")
				s.envAt[args[0]] = i
				continue
			}
			for _, arg := range args {
				key, value, ok := strings.Cut(arg, "=")
				if !ok {
					continue
				}
				s.env[key] = strings.Trim(value, `"`)
				s.envAt[key] = i
			}
		case "RUN":
			if len(stages) == 0 {
				continue
			}
			s := &stages[len(stages)-1]
			if s.goInstall < 0 && strings.Contains(line, "go install") {
				s.goInstall = i
			}
		}
	}
	return stages
}

// mirrorProblems reports every way a Dockerfile misses the R482 contract:
// GOPROXY must be exactly the hotel-first pipe-fallback chain in the tools
// stage (before its go install) AND the final stage, the final stage must
// name the mirror's trivy DB, and no stage may override GOSUMDB.
func mirrorProblems(text string) []string {
	stages := parseDockerfileStages(text)
	var problems []string
	var tools, final *dockerStage
	for i := range stages {
		if stages[i].name == "tools" {
			tools = &stages[i]
		}
		if _, ok := stages[i].env["GOSUMDB"]; ok {
			problems = append(problems, fmt.Sprintf("stage %q overrides GOSUMDB", stages[i].name))
		}
	}
	if len(stages) > 0 {
		final = &stages[len(stages)-1]
	}
	if tools == nil {
		problems = append(problems, "no stage named tools")
	} else {
		if got := tools.env["GOPROXY"]; got != hotelGoProxy {
			problems = append(problems, fmt.Sprintf("tools stage GOPROXY is %q, want %q", got, hotelGoProxy))
		}
		if tools.goInstall < 0 {
			problems = append(problems, "tools stage has no go install RUN to precede")
		} else if at, ok := tools.envAt["GOPROXY"]; !ok || at > tools.goInstall {
			problems = append(problems, "tools stage sets GOPROXY after its go install, so the tool installs miss the mirror")
		}
	}
	if final == nil {
		problems = append(problems, "no final stage")
	} else {
		if got := final.env["GOPROXY"]; got != hotelGoProxy {
			problems = append(problems, fmt.Sprintf("final stage GOPROXY is %q, want %q", got, hotelGoProxy))
		}
		if got := final.env["TRIVY_DB_REPOSITORY"]; got != hotelTrivyDB {
			problems = append(problems, fmt.Sprintf("final stage TRIVY_DB_REPOSITORY is %q, want %q", got, hotelTrivyDB))
		}
	}
	return problems
}

func TestMirrorProblems(t *testing.T) {
	const (
		toolsHead = "FROM golang:1.26.4-trixie AS tools\n"
		install   = "RUN GOBIN=/out go install example.com/tool@v1\n"
		finalHead = "FROM golang:1.26.11-trixie\n"
		proxyLine = "ENV GOPROXY=" + hotelGoProxy + "\n"
		commaLine = "ENV GOPROXY=https://deps.wisent-owl.ts.net/go,https://proxy.golang.org,direct\n"
		trivyLine = "ENV TRIVY_DB_REPOSITORY=" + hotelTrivyDB + "\n"
		ok        = toolsHead + proxyLine + install + finalHead + proxyLine + trivyLine
	)
	cases := []struct {
		name, dockerfile string
		wantOK           bool
	}{
		{"both stages pipe fallback", ok, true},
		{"comma-only fallback", toolsHead + commaLine + install + finalHead + commaLine + trivyLine, false},
		{"proxy only in tools", toolsHead + proxyLine + install + finalHead + trivyLine, false},
		{"proxy only in final", toolsHead + install + finalHead + proxyLine + trivyLine, false},
		{"tools proxy after go install", toolsHead + install + proxyLine + finalHead + proxyLine + trivyLine, false},
		{"public proxy first", strings.ReplaceAll(ok, hotelGoProxy, "https://proxy.golang.org|https://deps.wisent-owl.ts.net/go|direct"), false},
		{"no direct fallback", strings.ReplaceAll(ok, hotelGoProxy, "https://deps.wisent-owl.ts.net/go|https://proxy.golang.org"), false},
		{"GOSUMDB override in final", ok + "ENV GOSUMDB=off\n", false},
		{"GOSUMDB override in tools", toolsHead + proxyLine + "ENV GOSUMDB=sum.golang.org\n" + install + finalHead + proxyLine + trivyLine, false},
		{"missing trivy DB", toolsHead + proxyLine + install + finalHead + proxyLine, false},
		{"public trivy DB", strings.ReplaceAll(ok, hotelTrivyDB, "ghcr.io/aquasecurity/trivy-db"), false},
		{"multiline ENV block", toolsHead + proxyLine + install + finalHead + "ENV GOPROXY=" + hotelGoProxy + " \\\n    TRIVY_DB_REPOSITORY=" + hotelTrivyDB + "\n", true},
	}
	for _, tc := range cases {
		problems := mirrorProblems(tc.dockerfile)
		if tc.wantOK && len(problems) > 0 {
			t.Errorf("%s: rejected a conforming Dockerfile: %q", tc.name, problems)
		}
		if !tc.wantOK && len(problems) == 0 {
			t.Errorf("%s: accepted a Dockerfile that misses the mirror contract", tc.name)
		}
	}
}

func TestCIDockerfilePullsThroughHotelMirror(t *testing.T) {
	raw := readRepoFile(t, "ci", "Dockerfile")
	if problems := mirrorProblems(raw); len(problems) > 0 {
		t.Fatalf("ci/Dockerfile misses the R482 hotel-mirror contract: %q", problems)
	}
}
