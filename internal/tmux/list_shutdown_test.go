package tmux

import (
	"context"
	"testing"
)

// R522: a list the server drops while it exits, as it does when the last pane
// ends, is asked once more; a server that is then gone is an empty view and one
// that keeps failing is still an error.
func TestListAsksAgainWhenTheServerDropsItOnTheWayOut(t *testing.T) {
	for name, tc := range map[string]struct {
		body   string
		failed bool
	}{
		"gone on the second ask": {body: `if [ -e "$0.sent" ]; then echo 'no server running on /tmp/x' >&2; exit 1; fi
echo x >"$0.sent"; echo 'server exited unexpectedly' >&2; exit 1`},
		"lost server, then gone": {body: `if [ -e "$0.sent" ]; then echo 'no sessions' >&2; exit 1; fi
echo x >"$0.sent"; echo 'lost server' >&2; exit 1`},
		"keeps failing": {body: `echo 'server exited unexpectedly' >&2; exit 1`, failed: true},
	} {
		t.Run(name, func(t *testing.T) {
			sessions, err := fakeTmuxClient(t, tc.body).List(context.Background())
			if tc.failed != (err != nil) || len(sessions) != 0 {
				t.Fatalf("List = %v, %v, want failed %v", sessions, err, tc.failed)
			}
		})
	}
}
