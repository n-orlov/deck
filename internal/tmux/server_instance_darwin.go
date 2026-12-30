package tmux

import (
	"errors"
	"fmt"

	"golang.org/x/sys/unix"
)

// peerPID is the pid of the process that listens on the other end of the
// connected socket.
func peerPID(descriptor int) (int, error) {
	return unix.GetsockoptInt(descriptor, unix.SOL_LOCAL, unix.LOCAL_PEERPID)
}

// socketFile names the file that a connection to path reaches, by its device,
// its number and when it was made, or is empty without one. A socket keeps all
// three while it is renamed or its mode or times change. Another one has
// others, also where it stands at the path or where a link at the path leads.
func socketFile(path string) string {
	var file unix.Stat_t
	if err := unix.Stat(path, &file); err != nil {
		return ""
	}
	return fmt.Sprintf("%d:%d:%d.%d", file.Dev, file.Ino, file.Btim.Sec, file.Btim.Nsec)
}

// queueMayBeFull reports whether err, of a connection to a socket, is what a
// full queue gives. This system refuses such a connection as it does one to a
// socket nothing listens on.
func queueMayBeFull(err error) bool { return errors.Is(err, unix.ECONNREFUSED) }

// holdsSocketAt answers false: this system does not tell which process owns a
// socket that refuses connections, so only the file the marker names is known
// for a running server's own.
func holdsSocketAt(int, string) bool { return false }

// processStart is when the process pid started.
func processStart(pid int) (string, error) {
	process, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return "", err
	}
	started := process.Proc.P_starttime
	return fmt.Sprintf("%d.%d", started.Sec, started.Usec), nil
}
