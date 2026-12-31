package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// R538 line 2: a rename the agent cannot take yet keeps exit code 0, and the
// note of `-ctl rename` says that deck will try again.
func TestCtlRenameNoteSaysDeckWillTryAgain(t *testing.T) {
	for _, status := range []string{"waiting", "stopped"} {
		env, _ := seedCtlWaitSession(t, "one", "claude", status)
		code, stdout, stderr := runWithEnv(t, env, "-ctl", "rename", "one", "two", "--json")
		var view ctlLifecycleView
		if err := json.Unmarshal([]byte(stdout), &view); err != nil || code != 0 {
			t.Fatalf("%s: rename: exit %d %q %q (%v)", status, code, stdout, stderr, err)
		}
		if view.Pushed == nil || *view.Pushed || !strings.Contains(view.Note, status) || !strings.Contains(view.Note, "deck will try again") {
			t.Errorf("%s: view = %+v", status, view)
		}
	}
}
