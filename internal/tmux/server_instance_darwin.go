package tmux

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// peerPID is the pid of the process that listens on the other end of the
// connected socket.
func peerPID(descriptor int) (int, error) {
	return unix.GetsockoptInt(descriptor, unix.SOL_LOCAL, unix.LOCAL_PEERPID)
}

// listensAt answers false: this system refuses a connection to a full queue as
// it does one to a socket nothing listens on, so the question does not arise.
func listensAt(int, string) bool { return false }

// processStart is when the process pid started.
func processStart(pid int) (string, error) {
	process, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return "", err
	}
	started := process.Proc.P_starttime
	return fmt.Sprintf("%d.%d", started.Sec, started.Usec), nil
}
