package tmux

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// Who owns a socket whose queue of connections is full, where the kernel does
// not tell the files of sockets. A connection that waits for a place in the
// queue holds a reference to the listening socket it waits for, and the kernel
// counts the references of each socket in its list of unix sockets. So a few
// connections that wait together show which socket stands at the path: the one
// whose count they raise.

const (
	// queueProbes is how many connections wait together: enough that others
	// that come and go meanwhile are not taken for them.
	queueProbes = 4
	// queueWait bounds the wait of each connection, and queueRounds how often
	// all of it is done. The answer is there once they wait, within a few
	// milliseconds; the whole of it is spent only when there is none.
	queueWait   = 200 * time.Millisecond
	queueRounds = 3
	// queueLook is the pause between two looks at the counts.
	queueLook = time.Millisecond
)

// queueIsOf reports whether the process pid listens on the socket at path,
// whose queue is full. Nothing is sent to the process at path; one that takes
// a connection after all finds it closed.
func queueIsOf(pid int, path string) bool {
	for range queueRounds {
		if isIts, decided := probeQueue(pid, path); decided {
			return isIts
		}
	}
	return false
}

// probeQueue is one round of queueIsOf. It decides nothing when no single
// socket, or one of another network namespace, is seen to be waited for.
func probeQueue(pid int, path string) (isIts, decided bool) {
	own, before := socketsOf(pid), listenerReferences(pid)
	peers := make(chan int, queueProbes)
	for range queueProbes {
		go func() { peers <- waitInQueue(path) }()
	}
	for left := queueProbes; left > 0; {
		select {
		case peer := <-peers:
			if peer != noPlace {
				return peer == pid, true
			}
			left--
		case <-time.After(queueLook):
			if socket, found := waitedFor(before, listenerReferences(pid)); found {
				return own[socket], true
			}
		}
	}
	return false, false
}

// noPlace and noListener are the answers of waitInQueue that are not a pid.
const (
	noPlace    = 0
	noListener = -1
)

// waitInQueue waits, at most for queueWait, for a place in the queue of the
// socket at path. It is the pid that listens there once there is a place.
func waitInQueue(path string) int {
	descriptor, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return noPlace
	}
	defer func() { _ = unix.Close(descriptor) }()
	wait := unix.NsecToTimeval(queueWait.Nanoseconds())
	if err := unix.SetsockoptTimeval(descriptor, unix.SOL_SOCKET, unix.SO_SNDTIMEO, &wait); err != nil {
		return noPlace
	}
	err = unix.Connect(descriptor, &unix.SockaddrUnix{Name: path})
	if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EINTR) {
		return noPlace
	}
	if err != nil {
		return noListener
	}
	pid, err := peerPID(descriptor)
	if err != nil {
		return noListener
	}
	return pid
}

// waitedFor is the one socket whose count rose by the waiting connections.
func waitedFor(before, now map[string]uint64) (string, bool) {
	var risen []string
	for socket, count := range now {
		if earlier, ok := before[socket]; ok && count >= earlier+queueProbes {
			risen = append(risen, socket)
		}
	}
	if len(risen) != 1 {
		return "", false
	}
	return risen[0], true
}

// listenerReferences are the reference counts of the listening unix sockets in
// the network namespace of the process pid, by socket number.
func listenerReferences(pid int) map[string]uint64 {
	table, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/net/unix") //nolint:gosec // G703: a number in a fixed path
	return parseReferences(string(table))
}

// parseReferences reads the kernel's list of unix sockets: address, reference
// count, protocol, flags, type, state, number and, for some, a name.
func parseReferences(table string) map[string]uint64 {
	const listens = "00010000" // __SO_ACCEPTCON
	counts := map[string]uint64{}
	for line := range strings.Lines(table) {
		fields := strings.Fields(line)
		if len(fields) < 7 || fields[3] != listens {
			continue
		}
		if count, err := strconv.ParseUint(fields[1], 16, 64); err == nil {
			counts[fields[6]] = count
		}
	}
	return counts
}
