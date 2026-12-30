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
// asks the kernel, not the process, and makes no connection. A process whose
// descriptors cannot be read, or a kernel without unix socket diagnostics, is a
// no.
func listensAt(pid int, path string) bool {
	var file unix.Stat_t
	if err := unix.Stat(path, &file); err != nil {
		return false
	}
	descriptors := "/proc/" + strconv.Itoa(pid) + "/fd"
	entries, _ := os.ReadDir(descriptors)
	diagnostics, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_SOCK_DIAG)
	if err != nil {
		return false
	}
	defer func() { _ = unix.Close(diagnostics) }()
	for _, entry := range entries {
		target, _ := os.Readlink(descriptors + "/" + entry.Name())
		number, isSocket := strings.CutPrefix(target, "socket:[")
		socket, err := strconv.ParseUint(strings.TrimSuffix(number, "]"), 10, 32)
		if !isSocket || err != nil {
			continue
		}
		// The kernel reports the low 32 bits of the file's number.
		if bound, ok := listenerFile(diagnostics, uint32(socket)); ok && bound == uint32(file.Ino&0xffffffff) {
			return true
		}
	}
	return false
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
// that is renamed, and is not the number of another file at the same path.
func listenerFile(diagnostics int, socket uint32) (uint32, bool) {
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
	if err := unix.Sendto(diagnostics, request, 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return 0, false
	}
	// The kernel has answered by the time the request is sent.
	reply := make([]byte, 4096)
	size, _, err := unix.Recvfrom(diagnostics, reply, unix.MSG_DONTWAIT)
	if err != nil {
		return 0, false
	}
	messages, err := syscall.ParseNetlinkMessage(reply[:size])
	if err != nil || len(messages) != 1 || messages[0].Header.Type != unix.SOCK_DIAG_BY_FAMILY {
		return 0, false
	}
	return repliedFile(messages[0].Data)
}

// repliedFile reads the bound file's number from the diagnostics of one socket.
func repliedFile(data []byte) (uint32, bool) {
	if len(data) < diagReply || data[2] != stateListening {
		return 0, false
	}
	order := binary.NativeEndian
	for attributes := data[diagReply:]; len(attributes) >= 4; {
		length := int(order.Uint16(attributes))
		if length < 4 || length > len(attributes) {
			break
		}
		if order.Uint16(attributes[2:]) == diagFile && length >= 8 {
			return order.Uint32(attributes[4:]), true
		}
		attributes = attributes[min((length+3)&^3, len(attributes)):]
	}
	return 0, false
}
