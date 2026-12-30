package tmux

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"slices"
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

// socketFile names the file that a connection to path reaches, by its device,
// its number and when it was made (last changed, where the file system does not
// tell), or is empty without one. A socket keeps all three while it is renamed
// or its mode or times change. Another one has others, also where it was given
// the number and the times of a removed file, or stands at its path or where a
// link at the path leads.
func socketFile(path string) string {
	var file unix.Statx_t
	if err := unix.Statx(unix.AT_FDCWD, path, 0, unix.STATX_BASIC_STATS|unix.STATX_BTIME, &file); err != nil {
		return ""
	}
	made := file.Btime
	if file.Mask&unix.STATX_BTIME == 0 {
		made = file.Mtime
	}
	return fmt.Sprintf("%d.%d:%d:%d.%d", file.Dev_major, file.Dev_minor, file.Ino, made.Sec, made.Nsec)
}

// queueMayBeFull reports whether err, of a connection to a socket, is what a
// full queue gives.
func queueMayBeFull(err error) bool { return errors.Is(err, unix.EAGAIN) }

// holdsSocketAt reports whether the process pid listens on the socket at path,
// whose queue is full so that no connection tells. The socket that connections
// wait for decides (queueIsOf). The kernel's diagnostics only spare those
// connections where they show that the file is none of the process's: they
// name just a file's number, which a file on another file system can share.
func holdsSocketAt(pid int, path string) bool {
	if listens, told := listensAt(pid, path); told && !listens {
		return false
	}
	return queueIsOf(pid, path)
}

// listensAt is what the kernel's diagnostics say, asked once, about whether the
// process pid listens on a socket file with the number of the one at path. It
// asks the kernel, not the process, and makes no connection. Nothing is told
// without a file there, or without the file of every socket the process listens
// on: the name a socket was bound by says nothing about the file that stands
// there now.
func listensAt(pid int, path string) (listens, told bool) {
	var file unix.Stat_t
	if err := unix.Stat(path, &file); err != nil {
		return false, false
	}
	files, all := listenerFiles(pid)
	// The kernel reports the low 32 bits of the file's number.
	return slices.Contains(files, uint32(file.Ino&0xffffffff)), all
}

// listenerFiles are the files of the sockets the process pid listens on, and
// whether the kernel told each of them: not when it tells none, or only some,
// or no such socket is seen.
func listenerFiles(pid int) (files []uint32, all bool) {
	own := socketsOf(pid)
	for socket := range listenerReferences(pid) {
		if !own[socket] {
			continue
		}
		file, known := boundFile(socket)
		if !known {
			return nil, false
		}
		files = append(files, file)
	}
	return files, len(files) > 0
}

// boundFile is listenerFile; a test puts a kernel that does not tell in its
// place.
var boundFile = listenerFile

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
