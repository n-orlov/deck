package main

import (
	"bytes"
	"context"
	"errors"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

type fakeSelectionModel struct {
	tea.Model
	saved *int
	err   error
}

func (f fakeSelectionModel) SaveSelection(context.Context) error {
	*f.saved++
	return f.err
}

// R541: the selection is saved through the wrappers around the real model, and
// a failed write is only reported.
func TestSaveSelectionOnExit(t *testing.T) {
	for _, tc := range []struct {
		name, stderr string
		err          error
	}{
		{name: "saved"},
		{name: "failed write", err: errors.New("disk full"), stderr: "deck selection: disk full\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saved := 0
			var stderr bytes.Buffer
			saveSelectionOnExit(wrapForInteractiveShutdownOnPanic(fakeSelectionModel{saved: &saved, err: tc.err}), &stderr)
			if saved != 1 || stderr.String() != tc.stderr {
				t.Fatalf("saved %d times with stderr %q, want once with %q", saved, stderr.String(), tc.stderr)
			}
		})
	}
	saveSelectionOnExit(nil, &bytes.Buffer{})
}
