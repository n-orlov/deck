package tui

import (
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
	"github.com/n-orlov/deck/internal/tmux"
)

// TestBackstopReadFromAnEndedEntryRaisesNoLostAttach: a backstop read is
// issued on a preview tick and may land only after Ctrl+Q and a second entry
// into the same window. It answers for the first entry's claim, which deck
// itself released, so it is no takeover of the second one (GH #186).
func TestBackstopReadFromAnEndedEntryRaisesNoLostAttach(t *testing.T) {
	socket := selectionTestSocket("displacestale")
	newQuietSelectionPane(t, socket, "deck_displacestale", 80, 24)

	m := New(nil, config.Settings{Color: true}, "")
	m.width, m.height = 100, 30
	m.tmuxClient = tmux.Client{Socket: socket}
	m.sessions = []store.Session{{ID: "sess-stale-1", Name: "displacestale", Slug: "displacestale", Status: "waiting"}}
	m.selected = rowCursor(0)

	enter := func(m Model) Model {
		t.Helper()
		next, _ := m.enterInteractiveBody(false)
		got := next.(Model)
		if !got.interactive {
			t.Fatalf("entry did not enter interactive mode: attachError=%q", got.attachError)
		}
		return got
	}

	first := enter(m)
	ticked, cmd := first.Update(previewTick(time.Now()))
	left, _ := ticked.(Model).exitInteractive()
	second := enter(left.(Model))
	defer second.exitInteractive()

	// The read runs now, against the second entry's claim.
	stale := findInteractiveDisplacementChecked(t, cmd)
	updated, _ := second.Update(stale)
	got := updated.(Model)
	if got.lostAttach || !got.interactive {
		t.Fatalf("a read issued by the ended entry gave lostAttach=%v interactive=%v, want the second entry left alone", got.lostAttach, got.interactive)
	}
}
