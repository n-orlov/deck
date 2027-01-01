package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/n-orlov/deck/internal/testexec"
)

// #220, R434: a typed shell that was alive when `new` judged it ready and has
// ended when its message is typed is exit 7, whatever it exited with: whether
// its pane ended before deck looked for it to type into, or between the text
// and its Enter. The ordering is fixed by a tmux stand-in, not by timing: the
// shell lives until the stand-in releases it, at the named command of the
// typing, and the stand-in then waits until tmux reports the pane ended.
func TestCtlNewTypedSessionEndedWhenTypedIsExit7(t *testing.T) {
	realTmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("no tmux to launch a pane")
	}
	for _, at := range []struct{ name, command string }{{"before-typing", "display-message"}, {"before-enter", "Enter"}} {
		for _, shell := range []struct {
			code   int
			status string
		}{{0, "stopped"}, {7, "error"}} {
			for _, wait := range []bool{false, true} {
				name := at.name + "-" + shell.status
				args := []string{"--json"}
				if wait {
					name += "-wait"
					args = append(args, "--wait")
				}
				t.Run(name, func(t *testing.T) {
					dir := t.TempDir()
					release := filepath.Join(dir, "release")
					script := filepath.Join(dir, "shell")
					if err := testexec.WriteFile(script, []byte("#!/bin/sh\nwhile [ ! -e '"+release+"' ]; do sleep 0.01; done\nexit "+strconv.Itoa(shell.code)+"\n"), 0o755); err != nil {
						t.Fatal(err)
					}
					// $2 is the socket (`tmux -L <socket> ...`). A live pane reads
					// `0|`; an ended one is gone or dead with its status.
					shim := "#!/bin/sh\nfor a; do if [ \"$a\" = '" + at.command + "' ] && [ ! -e '" + release + "' ]; then\n" +
						": > '" + release + "'\n" +
						"while '" + realTmux + "' -L \"$2\" list-panes -a -F '#{pane_dead}|#{pane_dead_status}' 2>/dev/null | grep -qx -e '0|' -e '1|'; do sleep 0.01; done\n" +
						"fi; done\nexec '" + realTmux + "' \"$@\"\n"
					if err := testexec.WriteFile(filepath.Join(dir, "tmux"), []byte(shim), 0o700); err != nil {
						t.Fatal(err)
					}
					t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
					code, stdout, stderr := ctlNewTypedShell(t, script, "", append(args, "echo never-typed")...)
					if _, err := os.Stat(release); err != nil {
						t.Fatalf("the typing never reached tmux %s, so the pane was never ended: %v", at.command, err)
					}
					assertCtlNewEndedBeforeReady(t, shell.status, wait, true, code, stdout, stderr)
				})
			}
		}
	}
}
