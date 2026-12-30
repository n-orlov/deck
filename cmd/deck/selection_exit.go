package main

import (
	"context"
	"io"

	tea "github.com/charmbracelet/bubbletea"
)

// selectionSaver is implemented by internal/tui.Model (SaveSelection, R541).
type selectionSaver interface {
	SaveSelection(ctx context.Context) error
}

// saveSelectionOnExit stores the selection of a deck that exited normally, so
// the next start opens on it (SPEC §11). It walks the same wrappers
// shutdownArmedInteractiveClaim does. A failed write is reported and costs only
// the remembered place.
func saveSelectionOnExit(model tea.Model, stderr io.Writer) {
	for model != nil {
		if saver, ok := model.(selectionSaver); ok {
			if err := saver.SaveSelection(context.Background()); err != nil {
				sayln(stderr, "deck selection:", err)
			}
			return
		}
		unwrapper, ok := model.(modelUnwrapper)
		if !ok {
			return
		}
		model = unwrapper.Unwrap()
	}
}
