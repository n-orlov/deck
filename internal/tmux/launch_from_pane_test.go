package tmux

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// R546 (SPEC §9.1): a session launched by a deck that runs in a deck pane takes
// none of tmux's update-environment variables from that pane.

// sessionVariable is what the session of slug holds of name in its own tmux
// environment table, and whether it holds it at all.
func sessionVariable(t *testing.T, client Client, slug, name string) (string, bool) {
	t.Helper()
	output, err := exec.Command("tmux", "-L", client.Socket, "show-environment", "-t", "deck_"+slug).Output()
	if err != nil {
		t.Fatalf("show-environment of deck_%s: %v", slug, err)
	}
	return lookupEntry(strings.Split(strings.TrimSpace(string(output)), "\n"), name)
}

func TestLaunchFromAPaneLeavesItsUpdateEnvironmentBehind(t *testing.T) {
	const variable, ofServer, ofPane, ofShell = "SSH_AUTH_SOCK", "/agent/of-the-server", "/agent/of-the-pane", "/agent/of-the-shell"
	t.Setenv("DECK_SESSION_ID", "")
	t.Setenv("TMUX", "")
	// The server the launches go to runs already, with a value of its own.
	t.Setenv(variable, ofServer)
	server := privateClient(t, "pane-launch")
	launchDump(t, server, "first", "", nil)
	path, err := exec.Command("tmux", "-L", server.Socket, "display-message", "-p", "#{socket_path}").Output()
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("DECK_SESSION_ID", "a-session")
	t.Setenv("TMUX", strings.TrimSpace(string(path))+",1,0")
	t.Setenv(variable, ofPane)
	pane := launchDump(t, server, "from-pane", "", nil)
	if value, ok := sessionVariable(t, server, "from-pane", variable); ok {
		t.Errorf("the session launched from a pane holds %s=%q", variable, value)
	}
	if pane[variable] != ofServer {
		t.Errorf("the pane launched from a pane has %s=%q, want the server's %q", variable, pane[variable], ofServer)
	}

	t.Setenv("DECK_SESSION_ID", "")
	t.Setenv("TMUX", "")
	t.Setenv(variable, ofShell)
	outside := launchDump(t, server, "from-outside", "", nil)
	if value, ok := sessionVariable(t, server, "from-outside", variable); !ok || value != ofShell {
		t.Errorf("the session launched from outside a pane holds %s=%q (present %v), want %q", variable, value, ok, ofShell)
	}
	if outside[variable] != ofShell {
		t.Errorf("the pane launched from outside a pane has %s=%q, want %q", variable, outside[variable], ofShell)
	}
}

// From outside a pane new-session is sent as it was; from a pane it gets -E.
func TestCreateSendsNewSessionWithDashEOnlyFromAPane(t *testing.T) {
	launch := Launch{Slug: "a", CWD: "/work", Command: []string{"sh"}}
	for _, row := range []struct {
		name, session string
		want          []string
	}{
		{name: "outside a pane", want: []string{"new-session", "-d"}},
		{name: "in a pane", session: "a-session", want: []string{"new-session", "-E", "-d"}},
	} {
		t.Run(row.name, func(t *testing.T) {
			fake := fakeTmuxClient(t, `case "$3" in new-session) shift 2; printf '%s\n' "$@" >"$0.args"; echo "%1|42|0|||80|24";; esac`)
			t.Setenv("DECK_SESSION_ID", row.session)
			t.Setenv("TMUX", "/nonexistent/priv-env-none,1,0")
			// The server is taken to run already, so no other one is read.
			if _, err := fake.Create(context.Background(), launch); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(fake.Binary + ".args")
			if err != nil {
				t.Fatal(err)
			}
			got := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
			want := append(slices.Clone(row.want), newSessionArgs("deck_a", nil, launch)[2:]...)
			if !slices.Equal(got, want) {
				t.Errorf("new-session arguments = %q, want %q", got, want)
			}
		})
	}
}
