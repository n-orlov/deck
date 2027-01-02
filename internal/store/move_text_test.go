package store

import (
	"context"
	"reflect"
	"testing"
	"time"
)

var moveTexts = map[string]any{"crash_tail": "tail", "last_message": "message"}

var noMoveTexts = map[string]any{"crash_tail": nil, "last_message": nil}

// seedTexts is a stopped row holding both texts a move carries last.
func seedTexts(t *testing.T) (source, target *Store) {
	t.Helper()
	source, target = openMoveStore(t), openMoveStore(t)
	seedStopped(t, source, "a", "alpha")
	mustExec(t, source, `UPDATE sessions SET crash_tail = 'tail', last_message = 'message' WHERE id = 'a'`)
	return source, target
}

func wantTexts(t *testing.T, st *Store, want map[string]any) {
	t.Helper()
	if got := rawRow(t, st, "a", moveTextColumns); !reflect.DeepEqual(got, want) {
		t.Errorf("texts = %v, want %v", got, want)
	}
}

// TestMoveCutShortLeavesNoTextAtTheTarget: after either step that a move can be
// cut short at once the target row is written, that row holds neither text, and
// finishing or repeating the move brings both.
func TestMoveCutShortLeavesNoTextAtTheTarget(t *testing.T) {
	for name, last := range map[string]int{"before the tombstone": 2, "after the tombstone": 3} {
		t.Run(name, func(t *testing.T) {
			source, target := seedTexts(t)
			in := moveOf("a", "default", "work")
			cutMove(t, source, target, in, last)
			wantTexts(t, target, noMoveTexts)
			if last == 2 {
				mustMove(t, source, target, in)
			} else if finished, err := source.FinishMoves(context.Background(), target, "default", "work"); err != nil || len(finished) != 1 {
				t.Fatalf("finish = %v, %v", finished, err)
			}
			wantTexts(t, target, moveTexts)
		})
	}
}

// TestFinishedMoveBringsTheTexts: a move that runs to its end leaves both at
// the target.
func TestFinishedMoveBringsTheTexts(t *testing.T) {
	source, target := seedTexts(t)
	mustMove(t, source, target, moveOf("a", "default", "work"))
	wantTexts(t, target, moveTexts)
}

// TestSweepKeepsTheSourceOfAMoveStillToBeFinished: a cut-short move may be
// finished long after the grace window, so the sweep keeps the tombstone the
// texts are copied from until then.
func TestSweepKeepsTheSourceOfAMoveStillToBeFinished(t *testing.T) {
	source, target := seedTexts(t)
	ctx := context.Background()
	in := moveOf("a", "default", "work")
	cutMove(t, source, target, in, 3)
	later := in.At + int64(48*time.Hour/time.Millisecond)
	if err := source.DrainExpiredTombstones(ctx, time.Minute, later); err != nil {
		t.Fatal(err)
	}
	if got := rowState(t, source, "a"); got != "tombstoned" {
		t.Fatalf("source %s while the move is unfinished", got)
	}
	if _, err := source.FinishMoves(ctx, target, "default", "work"); err != nil {
		t.Fatal(err)
	}
	wantTexts(t, target, moveTexts)
	if err := source.DrainExpiredTombstones(ctx, time.Minute, later+int64(2*time.Hour/time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if got := rowState(t, source, "a"); got != "absent" {
		t.Errorf("source %s once the move is finished", got)
	}
}

// TestFinishMoveWhoseSourceRowIsGone: a create that takes the name reaps the
// tombstone early; the move still finishes, with nothing to copy.
func TestFinishMoveWhoseSourceRowIsGone(t *testing.T) {
	source, target := seedTexts(t)
	ctx := context.Background()
	cutMove(t, source, target, moveOf("a", "default", "work"), 3)
	seedStopped(t, source, "b", "alpha")
	if got := rowState(t, source, "a"); got != "absent" || !reflect.DeepEqual(records(t, source), []string{"a>work"}) {
		t.Fatalf("source %s, records %v", got, records(t, source))
	}
	if finished, err := source.FinishMoves(ctx, target, "default", "work"); err != nil || len(finished) != 1 {
		t.Fatalf("finish = %v, %v", finished, err)
	}
	if got := rowState(t, target, "a"); got != "live" {
		t.Errorf("target %s", got)
	}
	wantTexts(t, target, noMoveTexts)
}
