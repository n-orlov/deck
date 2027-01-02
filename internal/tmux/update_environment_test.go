package tmux

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

// R572 (SPEC §3.4, §9.1): PaneVariable answers what the pane of a session
// launched now really has, with any update-environment option.
func TestPaneVariableIsWhatTheLaunchedPaneHas(t *testing.T) {
	const key, ofServer, ofClient = "PANE_LOOKUP_HOME", "of-the-server", "of-the-client"
	t.Setenv("DECK_SESSION_ID", "")
	t.Setenv("TMUX", "")
	t.Setenv(key, ofServer)
	client := privateClient(t, "pane-variable")
	launchDump(t, client, "first", "", nil)
	path, err := exec.Command("tmux", "-L", client.Socket, "display-message", "-p", "#{socket_path}").Output()
	if err != nil {
		t.Fatal(err)
	}
	for i, row := range []struct {
		option        string
		unset, inPane bool
		// want is "" for a pane without the variable.
		want string
	}{
		{option: "SSH_AUTH_SOCK", want: ofServer},
		{option: "", want: ofServer},
		{option: key, want: ofClient},
		{option: key, unset: true},
		{option: key, inPane: true, want: ofServer},
		{option: key, unset: true, inPane: true, want: ofServer},
		{option: "SSH_AUTH_SOCK " + key, want: ofClient},
		{option: "PANE_LOOKUP", want: ofServer},
		{option: "PANE_*", want: ofClient},
		{option: "PANE_*", unset: true, want: ofServer},
		{option: "*_LOOKUP_????", want: ofClient},
		{option: "[!X]ANE_LOOKUP_HOME", want: ofClient},
		{option: "[!P]ANE_LOOKUP_HOME", want: ofServer},
		{option: "[[:upper:]]ANE_LOOKUP_*", want: ofClient},
		{option: "[]P]ANE_LOOKUP_HOME", want: ofClient},
		{option: "PANE.LOOKUP.HOME", want: ofServer},
		{option: "PANE_LOOKUP_HOM[E", want: ofServer},
	} {
		name := row.option + " unset=" + strconv.FormatBool(row.unset) + " inPane=" + strconv.FormatBool(row.inPane)
		t.Run(name, func(t *testing.T) {
			if row.inPane {
				t.Setenv("DECK_SESSION_ID", "a-session")
				t.Setenv("TMUX", strings.TrimSpace(string(path))+",1,0")
			}
			t.Setenv(key, ofClient)
			if row.unset {
				_ = os.Unsetenv(key)
			}
			args := []string{"-L", client.Socket, "set-option", "-gu", "update-environment", ";", "set-option", "-g", "update-environment", row.option}
			if out, err := exec.Command("tmux", args...).CombinedOutput(); err != nil {
				t.Fatalf("set update-environment: %v: %s", err, out)
			}
			got, ok := client.PaneVariable(context.Background(), key)
			pane, inPane := launchDump(t, client, "row-"+strconv.Itoa(i), "", nil)[key]
			if pane != row.want || inPane != (row.want != "") {
				t.Fatalf("the launched pane has %q (present %v), want %q", pane, inPane, row.want)
			}
			if got != pane || ok != inPane {
				t.Errorf("PaneVariable = %q, %v; the launched pane has %q, %v", got, ok, pane, inPane)
			}
		})
	}
}

// Without a server the answer is the environment the one a launch starts gets,
// and none is started to find out.
func TestPaneVariableStartsNoServer(t *testing.T) {
	t.Setenv("DECK_SESSION_ID", "")
	t.Setenv("TMUX", "")
	t.Setenv("PANE_LOOKUP_HOME", "of-the-client")
	client := privateClient(t, "pane-variable-none")
	if got, ok := client.PaneVariable(context.Background(), "PANE_LOOKUP_HOME"); got != "of-the-client" || !ok {
		t.Errorf("PaneVariable = %q, %v, want this process's own", got, ok)
	}
	if _, ok := client.PaneVariable(context.Background(), "DECK_HOME"); ok {
		t.Error("PaneVariable answers a pane variable")
	}
	if client.ServerRunning(context.Background()) {
		t.Error("a server was started")
	}
}
