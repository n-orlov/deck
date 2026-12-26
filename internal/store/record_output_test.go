package store

import (
	"context"
	"sync"
	"testing"
)

// TestRecordOutputReportsTheValueItReplaced is R515: the write reports the old
// last_output_at and whether it changed, from the write's own transaction.
func TestRecordOutputReportsTheValueItReplaced(t *testing.T) {
	s, other := twoStoresOnOneRow(t)
	ctx := context.Background()
	steps := []struct {
		db      *Store
		at, old int64
		changed bool
	}{
		{s, 5000, 0, true},
		{other, 5000, 5000, false},
		{other, 7000, 5000, true},
		{s, 7000, 7000, false},
		{s, 6000, 7000, true},
	}
	for i, step := range steps {
		old, changed, err := step.db.RecordOutput(ctx, "row", step.at)
		if err != nil || old != step.old || changed != step.changed {
			t.Fatalf("step %d: RecordOutput(%d) = %d, %v, %v; want %d, %v", i, step.at, old, changed, err, step.old, step.changed)
		}
	}
}

// TestRecordOutputOfOneValueByTwoClientsAtOnceChangesItOnce is R515's race: of
// two deck processes that store the same value at the same moment, exactly one
// is told it changed it, and is told the value it replaced.
func TestRecordOutputOfOneValueByTwoClientsAtOnceChangesItOnce(t *testing.T) {
	s, other := twoStoresOnOneRow(t)
	ctx := context.Background()
	previous := int64(0)
	for value := int64(1000); value <= 50000; value += 1000 {
		var wg sync.WaitGroup
		var olds [2]int64
		var changes [2]bool
		var errs [2]error
		for i, db := range []*Store{s, other} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				olds[i], changes[i], errs[i] = db.RecordOutput(ctx, "row", value)
			}()
		}
		wg.Wait()
		if errs[0] != nil || errs[1] != nil {
			t.Fatalf("value %d: errors %v", value, errs)
		}
		if changes[0] == changes[1] {
			t.Fatalf("value %d: changed = %v, want exactly one", value, changes)
		}
		winner := 0
		if changes[1] {
			winner = 1
		}
		if olds[winner] != previous || olds[1-winner] != value {
			t.Fatalf("value %d: old values %v, changed %v, previous %d", value, olds, changes, previous)
		}
		previous = value
	}
}

func TestRecordOutputRefusesWhatItCannotWrite(t *testing.T) {
	s, _ := twoStoresOnOneRow(t)
	ctx := context.Background()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	for name, call := range map[string]struct {
		ctx context.Context
		id  string
		at  int64
	}{
		"no session id":   {ctx, "", 1},
		"no timestamp":    {ctx, "row", 0},
		"unknown session": {ctx, "nobody", 1},
		"context ended":   {cancelled, "row", 1},
	} {
		if _, changed, err := s.RecordOutput(call.ctx, call.id, call.at); err == nil || changed {
			t.Errorf("%s: changed = %v, err = %v; want a refusal", name, changed, err)
		}
	}
}
