package main

import (
	"encoding/xml"
	"fmt"
	"os"
)

// suiteTime is one JUnit testsuite's name and recorded seconds. gotestsum
// names unit suites by package path and records the package's wall time;
// godog names feature suites by the Feature: title and records the sum of
// the scenario times. The testsuite time is the weight source for both --
// summing testcase times instead would double-count Go subtests, whose
// parent testcase time already includes them.
type suiteTime struct {
	Name string  `xml:"name,attr"`
	Time float64 `xml:"time,attr"`
}

type suitesDoc struct {
	Suites []suiteTime `xml:"testsuite"`
}

// readSuiteWeights maps testsuite name to recorded seconds. Repeated names
// (should the input ever carry them) add up; a missing time attribute weighs
// 0. Both <testsuites> wrappers and a bare <testsuite> root parse.
func readSuiteWeights(path string) (map[string]float64, error) {
	data, err := os.ReadFile(path) //nolint:gosec // G304: the JUnit path is built from the tool's own -junit argument
	if err != nil {
		return nil, err
	}
	var doc suitesDoc
	if err := xml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(doc.Suites) == 0 {
		var single suiteTime
		if err := xml.Unmarshal(data, &single); err == nil && single.Name != "" {
			doc.Suites = []suiteTime{single}
		}
	}
	weights := make(map[string]float64, len(doc.Suites))
	for _, s := range doc.Suites {
		weights[s.Name] += s.Time
	}
	return weights, nil
}
