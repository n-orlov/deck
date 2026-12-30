package tmux

import (
	"errors"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// peerPID is the pid of the process that listens on the other end of the
// connected socket.
func peerPID(descriptor int) (int, error) {
	credentials, err := unix.GetsockoptUcred(descriptor, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil {
		return 0, err
	}
	return int(credentials.Pid), nil
}

// processStart is when the process pid started, in clock ticks since boot: the
// 22nd field of its stat file, counted past the command name, which may hold
// spaces.
func processStart(pid int) (string, error) {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return "", err
	}
	stat := string(raw)
	fields := strings.Fields(stat[strings.LastIndexByte(stat, ')')+1:])
	if len(fields) < 20 {
		return "", errors.New("unreadable process stat")
	}
	return fields[19], nil
}
