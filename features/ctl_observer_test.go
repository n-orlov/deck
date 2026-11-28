package features

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// An observer of a launched deck's progress must never create or migrate the
// state database: deck initialises the schema itself, and an observer that does
// the same concurrently can make deck's initialisation fail.

func TestCtlObserverNeverCreatesAMissingStateDatabase(t *testing.T) {
	h := &ScenarioHarness{Home: t.TempDir()}
	if _, err := ctlSeededSession(context.Background(), h, "absent"); err == nil {
		t.Fatal("a missing state database yielded a session")
	}
	if _, err := os.Stat(filepath.Join(h.Home, "state.db")); !os.IsNotExist(err) {
		t.Fatalf("the observer created state.db (stat error %v)", err)
	}
}

func TestCtlObserverLeavesAnUninitialisedStateDatabaseUntouched(t *testing.T) {
	for name, content := range map[string]string{"empty file": "", "garbage header": strings.Repeat("x", 100)} {
		t.Run(name, func(t *testing.T) {
			h := &ScenarioHarness{Home: t.TempDir()}
			path := filepath.Join(h.Home, "state.db")
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := ctlSeededSession(context.Background(), h, "absent"); err == nil {
				t.Fatal("an uninitialised state database yielded a session")
			}
			got, err := os.ReadFile(path)
			if err != nil || string(got) != content {
				t.Fatalf("the observer changed an uninitialised state.db: %q, %v", got, err)
			}
			entries, _ := os.ReadDir(h.Home)
			if len(entries) != 1 {
				t.Fatalf("the observer left extra files beside state.db: %v", entries)
			}
		})
	}
}

func TestCtlObserverSeesASessionOnceTheSchemaIsComplete(t *testing.T) {
	h := &ScenarioHarness{Home: t.TempDir()}
	db, err := ctlOpenStore(h)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := ctlSeededSession(context.Background(), h, "later"); err == nil || !strings.Contains(err.Error(), `no session "later"`) {
		t.Fatalf("an initialised database without the session: %v", err)
	}
}

// TestCtlObserverPollingDoesNotFailAConcurrentSchemaInitialisation polls the way
// ctlWaitForStatus does while many fresh state databases are created.
func TestCtlObserverPollingDoesNotFailAConcurrentSchemaInitialisation(t *testing.T) {
	for round := 0; round < 40; round++ {
		h := &ScenarioHarness{Home: filepath.Join(t.TempDir(), "home")}
		stop := make(chan struct{})
		var wg sync.WaitGroup
		for i := 0; i < 3; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					select {
					case <-stop:
						return
					default:
						_, _ = ctlSeededSession(context.Background(), h, "observed")
						time.Sleep(time.Millisecond)
					}
				}
			}()
		}
		db, openErr := ctlOpenStore(h)
		if openErr == nil {
			_ = db.Close()
		}
		close(stop)
		wg.Wait()
		if openErr != nil {
			t.Fatalf("round %d: schema initialisation failed beside observers: %v", round, openErr)
		}
	}
}
