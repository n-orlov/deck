package tui

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/n-orlov/deck/internal/config"
)

// tickCommands runs one reconcile tick and returns the model it leaves and the
// reconcile pass it started, if any. The re-armed tick is not run.
func tickCommands(t *testing.T, m Model) (Model, tea.Cmd) {
	t.Helper()
	next, cmd := m.Update(reconcileTick(time.Now()))
	if cmd == nil {
		t.Fatal("a reconcile tick returned no command: the tick chain ended")
	}
	// A tick that starts no pass returns the re-armed tick alone.
	msg := cmd()
	if _, ok := msg.(reconcileTick); ok {
		return next.(Model), nil
	}
	batch, ok := msg.(tea.BatchMsg)
	if !ok || len(batch) != 2 {
		t.Fatalf("reconcile tick command = %T, want the pass and the next tick", msg)
	}
	return next.(Model), batch[0]
}

// A pass slower than the reconcile interval must not have the following ticks
// start more passes behind it: they queue for the store's one connection, and
// under load none of them reaches the screen in time (the rows a resume just
// relaunched stay as they were). The next tick after the pass ends, failed or
// not, starts the next one.
func TestReconcileTickStartsNoPassWhileOneIsRunning(t *testing.T) {
	for name, passErr := range map[string]error{"pass succeeds": nil, "pass fails": errors.New("boom")} {
		t.Run(name, func(t *testing.T) {
			passes := 0
			m := New(nil, config.Settings{Reconcile: time.Millisecond}, "")
			m.reconcile = func(context.Context) error { passes++; return passErr }

			m, first := tickCommands(t, m)
			if first == nil {
				t.Fatal("the first tick started no pass")
			}
			m, second := tickCommands(t, m)
			if second != nil {
				t.Fatal("a tick started a second pass while the first was running")
			}
			// A reload that is not the pass's own does not end it.
			next, _ := m.Update(m.loadSessions())
			m, second = tickCommands(t, next.(Model))
			if second != nil {
				t.Fatal("an unrelated reload let a tick start a second pass")
			}

			next, _ = m.Update(first())
			m = next.(Model)
			if passes != 1 {
				t.Fatalf("reconcile ran %d times, want 1", passes)
			}
			_, third := tickCommands(t, m)
			if third == nil {
				t.Fatal("no pass started after the previous one ended")
			}
			third()
			if passes != 2 {
				t.Fatalf("reconcile ran %d times, want 2", passes)
			}
		})
	}
}

// A reconcile pass is scheduled when one configured interval has gone by, and
// again after the next: the pass that a feature file's "within one configured
// reconcile interval" awaits. The clock is synctest's, so nothing here waits on
// real time.
func TestReconcilePassIsScheduledEachConfiguredInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const interval = 2 * time.Second
		passes := 0
		m := New(nil, config.Settings{Reconcile: interval, Preview: time.Hour}, "")
		m.reconcile = func(context.Context) error { passes++; return nil }

		// run runs cmd, and each command of a batch it returns, sending what
		// they report to messages.
		messages := make(chan tea.Msg, 64)
		var run func(tea.Cmd)
		run = func(cmd tea.Cmd) {
			go func() {
				msg := cmd()
				if batch, ok := msg.(tea.BatchMsg); ok {
					for _, c := range batch {
						run(c)
					}
					return
				}
				messages <- msg
			}()
		}
		// deliver hands the model what has been reported so far, all but the
		// reconcile ticks, which it returns.
		deliver := func() (ticks []reconcileTick) {
			synctest.Wait()
			for {
				select {
				case msg := <-messages:
					if tick, ok := msg.(reconcileTick); ok {
						ticks = append(ticks, tick)
						continue
					}
					if loaded, ok := msg.(sessionsLoaded); ok {
						next, _ := m.Update(loaded)
						m = next.(Model)
					}
					synctest.Wait()
				default:
					return ticks
				}
			}
		}

		run(m.Init())
		for pass := 1; pass <= 3; pass++ {
			time.Sleep(interval - time.Nanosecond)
			if ticks := deliver(); len(ticks) != 0 || passes != pass-1 {
				t.Fatalf("before interval %d had gone by: %d ticks, %d passes", pass, len(ticks), passes)
			}
			time.Sleep(time.Nanosecond)
			ticks := deliver()
			if len(ticks) != 1 {
				t.Fatalf("when interval %d had gone by: %d ticks, want 1", pass, len(ticks))
			}
			next, cmd := m.Update(ticks[0])
			m = next.(Model)
			run(cmd)
			if early := deliver(); len(early) != 0 || passes != pass {
				t.Fatalf("after tick %d: %d passes and %d further ticks, want %d passes and none", pass, passes, len(early), pass)
			}
		}
		// Let the ticks still armed fire, so the bubble ends with no goroutine.
		time.Sleep(2 * time.Hour)
		synctest.Wait()
	})
}
