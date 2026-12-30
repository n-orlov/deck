package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/notify"
	"github.com/n-orlov/deck/internal/testexec"
)

// R547: the running TUI's dispatcher treats a value of the config's [env] as
// it treats a session env value: in the message, the output, the environment
// and the recorded error.
func TestEventHookKeepsConfigEnvValuesFromTheScript(t *testing.T) {
	const marker = "config-env-marker"
	f := newHookDispatchFixture(t, "waiting")
	script := filepath.Join(f.out, "dump.sh")
	body := "#!/bin/sh\nPATH=/usr/bin:/bin\n" +
		"cat > " + filepath.Join(f.out, "stdin") + "\n" +
		"env > " + filepath.Join(f.out, "environ") + "\n" +
		"printf '%s' \"$DECK_EVENT_MESSAGE\" > " + filepath.Join(f.out, "message") + "\n" +
		"echo out " + marker + " out\n"
	if err := testexec.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	settings := config.Settings{
		EventHook: script, EventHookDefault: true, EventHookEvents: config.EventHookKinds,
		EventHookTimeout: 3 * time.Second, Env: map[string]string{"PLAIN_NAME": marker},
	}
	d := NewLiveEventHook(settings, notify.Deck{Host: "box", Version: "test"},
		[]string{"PATH=/usr/bin:/bin", "COPIED_ELSEWHERE=x " + marker + " y", "KEPT=yes"}).Dispatcher()
	d.Store = f.db

	outcome := d.Dispatch(context.Background(), HookEvent{SessionID: "s1", StoredKind: "stop",
		Reason: "reason " + marker, Message: "said " + marker + " aloud", At: time.Now()}, false)
	if !outcome.Spawned || outcome.Err != nil || outcome.Result.Failed() {
		t.Fatalf("dispatch = %+v", outcome)
	}
	read := func(name string) string {
		raw, err := os.ReadFile(filepath.Join(f.out, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	for place, text := range map[string]string{
		"payload": read("stdin"), "environment": read("environ"), "message": read("message"), "output": outcome.Result.Output,
	} {
		if strings.Contains(text, marker) {
			t.Errorf("the %s holds the [env] value: %q", place, text)
		}
	}
	if got := read("message"); !strings.HasPrefix(got, "said ") || !strings.HasSuffix(got, " aloud") {
		t.Errorf("message = %q, want the rest of the text", got)
	}
	if !strings.Contains(outcome.Result.Output, "out ") || !strings.Contains(read("environ"), "KEPT=yes") {
		t.Errorf("output %q or environment lost more than the value", outcome.Result.Output)
	}

	d.Policy.Command = []string{filepath.Join(f.out, marker, "missing.sh")}
	failed := d.Dispatch(context.Background(), HookEvent{SessionID: "s1", StoredKind: "notification",
		Reason: "permission_prompt", At: time.Now()}, false)
	if failed.Err == nil || strings.Contains(failed.Err.Error(), marker) {
		t.Errorf("not-started error = %v, want one without the [env] value", failed.Err)
	}
}
