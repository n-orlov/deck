package tui

import (
	"strings"
	"testing"
)

// Grouping draws a header over every row today, so the rule's "a list without
// group headers is one group" is pinned on the ordering itself.
func TestPlaceCandidatesWithoutGroupHeadersTreatTheListAsOneGroup(t *testing.T) {
	stops := []screenStop{{sessionID: "a"}, {sessionID: "b"}, {sessionID: "c"}, {sessionID: "d"}}
	for at, want := range []string{"bcd", "cda", "dba", "cba"} {
		var got strings.Builder
		for _, stop := range placeCandidates(stops, at) {
			got.WriteString(stop.sessionID)
		}
		if got.String() != want {
			t.Errorf("candidates for row %d = %q, want %q", at, got.String(), want)
		}
	}
}

func TestPlaceCandidatesOrderGroupHeaderThenBelowThenAbove(t *testing.T) {
	header := func(n string) screenStop { return screenStop{header: true, sessionID: n} }
	row := func(n string) screenStop { return screenStop{sessionID: n} }
	stops := []screenStop{header("A"), row("a"), header("B"), row("b"), row("c"), row("d"), header("C"), row("e")}
	var got strings.Builder
	for _, stop := range placeCandidates(stops, 4) {
		got.WriteString(stop.sessionID)
	}
	if want := "dbBCeaA"; got.String() != want {
		t.Fatalf("candidates = %q, want %q", got.String(), want)
	}
}
