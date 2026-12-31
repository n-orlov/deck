package tui

import (
	"strings"
	"testing"

	"github.com/n-orlov/deck/internal/config"
	"github.com/n-orlov/deck/internal/store"
)

// R538 line 2: while a push is due, the detail view says that the name has not
// reached the agent and why, and after the last send that deck gave up.
func TestDetailViewSaysANameHasNotReachedTheAgent(t *testing.T) {
	due := store.Session{ID: "s1", Name: "new name", Agent: "claude", Status: "waiting", Slug: "s1",
		PushDueName: "new name", PushDueReason: "status is waiting"}
	sent, gaveUp, unsent, none := due, due, due, due
	sent.PendingHarnessName = "new name"
	gaveUp.PushSends, gaveUp.PushDueReason = store.PushMaxSends, "claude did not report it"
	unsent.PushDueReason = ""
	none.PushDueName = ""
	for name, tc := range map[string]struct {
		session store.Session
		want    []string
	}{
		"waiting":     {due, []string{`claude does not have the name "new name" yet`, "status is waiting", "deck will try again"}},
		"sent":        {sent, []string{"sent and not confirmed yet"}},
		"gave up":     {gaveUp, []string{"claude did not report it", "deck gave up after 3 sends"}},
		"not yet":     {unsent, []string{"not sent yet", "deck will try again"}},
		"nothing due": {none, nil},
	} {
		model := New(nil, config.Settings{}, "")
		model.sessions = []store.Session{tc.session}
		model.selected = rowCursor(0)
		// Read as one line: the field wraps.
		body := strings.Join(strings.Fields(model.detailBody()), " ")
		for _, want := range tc.want {
			if !strings.Contains(body, want) {
				t.Errorf("%s: the detail view does not say %q: %s", name, want, body)
			}
		}
		if tc.want == nil && strings.Contains(body, "Name not delivered") {
			t.Errorf("%s: %s", name, body)
		}
	}
}
