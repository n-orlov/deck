package tmux

import (
	"context"
	"testing"
)

// A create whose new-session had succeeded must not be reported as failed
// because the pane facts it printed were still being read when tmux exited
// (attention_sort.feature's `space` scenario, S1: "Cannot create session ...
// WaitDelay expired before I/O complete" with the pane already created). The
// stand-in answers every call with a pane's facts and exits 0 at once, while a
// descendant keeps the output pipe open for far longer than the short grace a
// cancelled command gets, a copy slower than that grace on any host: Create
// must still return the session with its pane.
func TestCreateReturnsThePaneOfANewSessionWhoseOutputEndsAfterTmuxExits(t *testing.T) {
	client := fakeTmuxClient(t, "sleep 0.4 &\nprintf '%%1|28455|0|||80|24|1796873990\\n'\nexit 0")
	created, err := client.Create(context.Background(), Launch{
		Slug:    "sp-2",
		CWD:     "/work",
		Command: []string{"sh"},
	})
	if err != nil {
		t.Fatalf("a create whose tmux call exited 0 within its bound failed: %v", err)
	}
	if len(created.Panes) != 1 || created.Panes[0].ID != "%1" {
		t.Fatalf("created panes = %+v, want the one pane %%1 the call printed", created.Panes)
	}
}
