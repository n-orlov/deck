package tui

import (
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/config"
)

// TestHelpVersionLineStaysFirstWithAnUpdateOffered (R513): an offered update
// adds its ctrl+u lines and leaves the version on the overlay's first line.
func TestHelpVersionLineStaysFirstWithAnUpdateOffered(t *testing.T) {
	m := New(nil, config.Settings{UpdateCheck: true}, "").WithVersionLine("deck v1.0.0 linux/amd64")
	for _, offered := range []bool{false, true} {
		if offered {
			m.updateInd = updateIndicator{state: updateAvailable, tag: "v1.1.0"}
		}
		body := m.helpBody()
		if got := strings.Contains(body, "  ctrl+u install"); got != offered {
			t.Fatalf("offered=%t but the ctrl+u lines are present=%t", offered, got)
		}
		if first, _, _ := strings.Cut(body, "\n"); first != "deck help (deck v1.0.0 linux/amd64)" {
			t.Fatalf("offered=%t: first line %q", offered, first)
		}
	}
}
