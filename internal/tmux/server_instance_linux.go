package tmux

import (
	"encoding/binary"
	"errors"
	"os"
	"strconv"
	"strings"
	"syscall"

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
// spaces. One that has ended and only waits to be reaped is an error.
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
	if fields[0] == "Z" || fields[0] == "X" {
		return "", errors.New("the process has ended")
	}
	return fields[19], nil
}

// listensAt reports whether the process pid listens on the socket at path. It
// asks the kernel, not the process, and makes no connection.
func listensAt(pid int, path string) bool {
	var file unix.Stat_t
	if err := unix.Stat(path, &file); err != nil {
		return false
	}
	table, err := os.ReadFile("/proc/net/unix")
	if err != nil {
		return false
	}
	// The kernel reports the low 32 bits of the file's number.
	return heldListener(unixListeners(string(table)), socketsOf(pid), path, uint32(file.Ino&0xffffffff), listenerFile)
}

// socketsOf are the numbers of the sockets the process pid holds, as text;
// none when they cannot be read.
func socketsOf(pid int) map[string]bool {
	descriptors := "/proc/" + strconv.Itoa(pid) + "/fd"
	entries, _ := os.ReadDir(descriptors)
	sockets := map[string]bool{}
	for _, entry := range entries {
		target, _ := os.Readlink(descriptors + "/" + entry.Name())
		if number, ok := strings.CutPrefix(target, "socket:["); ok {
			sockets[strings.TrimSuffix(number, "]")] = true
		}
	}
	return sockets
}

// unixListener is a listening socket of /proc/net/unix: its number and the path
// it was bound by, empty for one bound otherwise.
type unixListener struct{ number, path string }

func unixListeners(table string) []unixListener {
	var listeners []unixListener
	for line := range strings.Lines(table) {
		// Num RefCount Protocol Flags Type St Inode Path
		fields := strings.Fields(line)
		if len(fields) < 8 || fields[3] != listeningFlags {
			continue
		}
		listener := unixListener{number: fields[6]}
		if _, name, ok := strings.Cut(strings.TrimSuffix(line, "\n"), " /"); ok {
			listener.path = "/" + name
		}
		listeners = append(listeners, listener)
	}
	return listeners
}

// listeningFlags is the Flags column of a listening socket (__SO_ACCEPTCON).
const listeningFlags = "00010000"

// heldListener reports whether one of the held sockets listens on the file at
// path, whose number is file. boundFile answers the number of the file a
// listening socket was bound to, and false on a kernel that does not tell:
// there the path each socket was bound by decides, unless a socket of another
// process was bound by it too.
func heldListener(listeners []unixListener, held map[string]bool, path string, file uint32, boundFile func(string) (uint32, bool)) bool {
	oursByPath, othersByPath := false, false
	for _, listener := range listeners {
		isByPath := listener.path == path
		if !held[listener.number] {
			othersByPath = othersByPath || isByPath
			continue
		}
		bound, known := boundFile(listener.number)
		if known && bound == file {
			return true
		}
		if isByPath && !known {
			oursByPath = true
		}
	}
	return oursByPath && !othersByPath
}

// The unix part of the kernel's socket diagnostics (linux/unix_diag.h).
const (
	diagHeader     = 16 // struct nlmsghdr
	diagRequest    = 24 // struct unix_diag_req
	diagReply      = 16 // struct unix_diag_msg
	diagShowFile   = 2  // UDIAG_SHOW_VFS
	diagFile       = 1  // UNIX_DIAG_VFS
	diagAnyCookie  = ^uint32(0)
	stateListening = 10 // TCP_LISTEN
)

// listenerFile is the inode number of the file that the unix socket numbered
// socket was bound to, when it is a listening one. It follows the file when
// that is renamed, and is not the number of another file at the same path. A
// kernel without unix socket diagnostics does not tell it.
func listenerFile(socket string) (uint32, bool) {
	number, err := strconv.ParseUint(socket, 10, 32)
	if err != nil {
		return 0, false
	}
	reply, err := askDiagnostics(diagnosticsRequest(uint32(number)))
	if err != nil {
		return 0, false
	}
	return repliedFile(reply)
}

// askDiagnostics sends one request to the kernel and returns its reply, which
// is there by the time the request is sent.
func askDiagnostics(request []byte) ([]byte, error) {
	diagnostics, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_SOCK_DIAG)
	if err != nil {
		return nil, err
	}
	defer func() { _ = unix.Close(diagnostics) }()
	if err := unix.Sendto(diagnostics, request, 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return nil, err
	}
	reply := make([]byte, 4096)
	size, _, err := unix.Recvfrom(diagnostics, reply, unix.MSG_DONTWAIT)
	return reply[:max(size, 0)], err
}

// diagnosticsRequest asks for the file of the one listening socket.
func diagnosticsRequest(socket uint32) []byte {
	order := binary.NativeEndian
	request := make([]byte, diagHeader+diagRequest)
	order.PutUint32(request[0:], diagHeader+diagRequest)
	order.PutUint16(request[4:], unix.SOCK_DIAG_BY_FAMILY)
	order.PutUint16(request[6:], unix.NLM_F_REQUEST)
	body := request[diagHeader:]
	body[0] = unix.AF_UNIX
	order.PutUint32(body[4:], 1<<stateListening)
	order.PutUint32(body[8:], socket)
	order.PutUint32(body[12:], diagShowFile)
	order.PutUint32(body[16:], diagAnyCookie)
	order.PutUint32(body[20:], diagAnyCookie)
	return request
}

// repliedFile reads the bound file's number from the kernel's reply about one
// socket; an error reply, and one about a socket that does not listen, has none.
func repliedFile(reply []byte) (uint32, bool) {
	messages, err := syscall.ParseNetlinkMessage(reply)
	if err != nil || len(messages) != 1 || messages[0].Header.Type != unix.SOCK_DIAG_BY_FAMILY {
		return 0, false
	}
	data := messages[0].Data
	if len(data) < diagReply || data[2] != stateListening {
		return 0, false
	}
	return fileAttribute(data[diagReply:])
}

// fileAttribute finds the file's number among the attributes of a reply, each
// a length, a kind and a value, padded to four bytes.
func fileAttribute(attributes []byte) (uint32, bool) {
	order := binary.NativeEndian
	for len(attributes) >= 8 {
		length := int(order.Uint16(attributes))
		if order.Uint16(attributes[2:]) == diagFile {
			return order.Uint32(attributes[4:]), true
		}
		attributes = attributes[min(max(length+3, 4)&^3, len(attributes)):]
	}
	return 0, false
}
