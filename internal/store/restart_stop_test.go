package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func restartStop(id string) StatusUpdateInput {
	return StatusUpdateInput{SessionID: id, Status: "stopped", Reason: "restarted by user", At: 2, EventKind: "restart", KilledByUser: true}
}

func openRestartStore(t *testing.T) (*Store, string) {
	t.Helper()
	home := t.TempDir()
	s, err := OpenPath(home, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, home
}

func mustGetSession(t *testing.T, s *Store, id string) Session {
	t.Helper()
	session, err := s.GetSession(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return session
}

// R543: a restart kills the pane only while the row is the one it was decided
// on; for a row that changed since, nothing is killed and nothing written.
func TestStopForRestartRefusesARowThatChanged(t *testing.T) {
	s, _ := openRestartStore(t)
	for i, change := range relaunchChanges {
		id := fmt.Sprintf("00000000-0000-4000-9100-%012d", i)
		newLeaseTestSession(t, s, id, "running")
		checked := mustGetSession(t, s, id)
		if change != "" {
			if _, err := s.DB().Exec(`UPDATE sessions SET `+change+` WHERE id = ?`, id); err != nil {
				t.Fatal(err)
			}
		}
		killed := false
		stopped, err := s.StopForRestart(context.Background(), checked, restartStop(id), func() error { killed = true; return nil })
		want, status := i <= 1, "running"
		if want {
			status = "stopped"
		}
		if err != nil || stopped != want || killed != want {
			t.Errorf("after %q: stopped=%v killed=%v, %v; want %v", change, stopped, killed, err, want)
		}
		if row := mustGetSession(t, s, id); row.Status != status || row.KilledByUser != want {
			t.Errorf("after %q: status=%q killed_by_user=%v, want %q", change, row.Status, row.KilledByUser, status)
		}
	}
}

// R543: no other client can change the row between the last look at it and the
// kill.
func TestStopForRestartHoldsTheRowWhileThePaneIsKilled(t *testing.T) {
	s, home := openRestartStore(t)
	other, err := OpenPath(home, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	const id = "00000000-0000-4000-9200-000000000001"
	newLeaseTestSession(t, s, id, "running")
	checked := mustGetSession(t, s, id)
	var during error
	stopped, err := s.StopForRestart(context.Background(), checked, restartStop(id), func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		during = other.SetConversationID(ctx, id, "conv-2", "user", 3)
		return nil
	})
	if err != nil || !stopped {
		t.Fatalf("stop = %v, %v", stopped, err)
	}
	if !IsBusy(during) && !errors.Is(during, context.DeadlineExceeded) {
		t.Fatalf("a write during the kill = %v, want it kept out", during)
	}
	if row := mustGetSession(t, s, id); row.Status != "stopped" || row.ConversationID != checked.ConversationID {
		t.Fatalf("row = %q %q, want stopped with its conversation", row.Status, row.ConversationID)
	}
}

// A kill that fails leaves the row, and its events, as they were.
func TestStopForRestartKeepsTheRowWhenTheKillFails(t *testing.T) {
	s, _ := openRestartStore(t)
	const id = "00000000-0000-4000-9300-000000000001"
	newLeaseTestSession(t, s, id, "running")
	checked := mustGetSession(t, s, id)
	failure := errors.New("tmux did not answer")
	if stopped, err := s.StopForRestart(context.Background(), checked, restartStop(id), func() error { return failure }); stopped || !errors.Is(err, failure) {
		t.Fatalf("stop = %v, %v; want the failure of the kill", stopped, err)
	}
	if row := mustGetSession(t, s, id); row.Status != "running" || row.KilledByUser {
		t.Fatalf("status=%q killed_by_user=%v, want the row unchanged", row.Status, row.KilledByUser)
	}
	events, err := s.ListEvents(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if event.Kind == "restart" {
			t.Fatal("a restart that killed nothing wrote its event")
		}
	}
}

func TestStopForRestartRefusesBadInput(t *testing.T) {
	s, _ := openRestartStore(t)
	never := func() error { t.Error("the pane was killed"); return nil }
	if _, err := s.StopForRestart(context.Background(), Session{}, StatusUpdateInput{}, never); err == nil {
		t.Error("an empty update was accepted")
	}
	if _, err := s.StopForRestart(context.Background(), Session{}, restartStop("missing"), never); err == nil {
		t.Error("an unknown session was accepted")
	}
}
