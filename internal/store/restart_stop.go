package store

import (
	"context"
	"fmt"
)

// StopForRestart stops the row a restart was decided on (R543): in one write
// transaction it sees that the row still is checked, applies input, and runs
// kill, which ends the old pane. SQLite serialises writers, so no other client
// changes the row between that last look and the kill. It reports false, with
// nothing written and kill not run, when the row has since got another launch
// generation, conversation id, lock, resume state or used mark. A kill that
// fails leaves the row as it was. kill holds up every other writer and this
// store's one connection: it must be short and must not use the store.
func (s *Store) StopForRestart(ctx context.Context, checked Session, input StatusUpdateInput, kill func() error) (bool, error) {
	input = normalizeStatusUpdate(input)
	if err := validateStatusUpdate(input); err != nil {
		return false, err
	}
	tx, done, err := s.beginWithin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin restart stop: %w", err)
	}
	defer done()
	defer rollbackTx(tx)

	row, err := readLeaseRowTx(ctx, tx, input.SessionID)
	if err != nil || !row.is(checked) {
		return false, err
	}
	cur, err := readStatusRow(ctx, tx, input.SessionID)
	if err != nil {
		return false, err
	}
	if err := writeStatusVerdictTx(ctx, tx, input, cur); err != nil {
		return false, err
	}
	if err := kill(); err != nil {
		return false, err
	}
	return true, commitStatusUpdateTx(tx)
}
