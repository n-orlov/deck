package tmux

import (
	"context"
	"os/exec"
	"strings"
	"testing"
)

// R539: a session variable is stored as it is, one that ends in ";" (which
// would end tmux's command) and holds format characters included.
func TestSetSessionVariableStoresTheValueAsItIs(t *testing.T) {
	socket := dispatchSocket("session-variable")
	t.Cleanup(newBareGeometrySession(t, socket, "deck_row", 80, 10))
	client := Client{Socket: socket}
	for _, value := range []string{"", "plain name", "a;b", "name;", "name;;", ";", `back\;`, "#{session_name};", "#[fg=red] ## #(id) %H;", "-F", "a b'\"$HOME;"} {
		live, err := client.SetSessionVariable(context.Background(), "row", "DECK_SESSION_NAME", value)
		if err != nil || !live {
			t.Fatalf("set %q: live=%v err=%v", value, live, err)
		}
		out, err := exec.Command("tmux", "-L", socket, "show-environment", "-t", "=deck_row", "DECK_SESSION_NAME").Output()
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimSuffix(string(out), "\n"); got != "DECK_SESSION_NAME="+value {
			t.Errorf("set %q: show-environment = %q", value, got)
		}
	}
}

// R539: no session of that exact name is not live and is no failure.
func TestSetSessionVariableWithoutASessionIsNotLive(t *testing.T) {
	socket := dispatchSocket("session-variable-absent")
	client := Client{Socket: socket}
	check := func(state string) {
		t.Helper()
		if live, err := client.SetSessionVariable(context.Background(), "row", "DECK_SESSION_NAME", "x"); live || err != nil {
			t.Fatalf("%s: live=%v err=%v", state, live, err)
		}
	}
	check("no server")
	t.Cleanup(newBareGeometrySession(t, socket, "deck_row-two", 80, 10))
	check("only a longer name")
	if _, err := client.SetSessionVariable(context.Background(), "No Slug", "K", "v"); err == nil {
		t.Fatal("an invalid slug was accepted")
	}
}
