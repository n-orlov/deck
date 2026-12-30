package tmux

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// SPEC §9.1 (R526): which of the sockets in the kernel's table is the one at a
// path. File 7 is at the path; socket 1 is the marked server's.
func TestHeldListenerTellsWhoseSocketIsAtThePath(t *testing.T) {
	const (
		header    = "Num       RefCount Protocol Flags    Type St Inode Path\n"
		ours      = "0000000000000000: 00000002 00000000 00010000 0001 01 1 /run/a b\n"
		connected = "0000000000000000: 00000003 00000000 00000000 0001 03 1 /run/a b\n"
		elsewhere = "0000000000000000: 00000002 00000000 00010000 0001 01 1 /run/c /run/a b\n"
		others    = "0000000000000000: 00000002 00000000 00010000 0001 01 2 /run/a b\n"
		unbound   = "0000000000000000: 00000002 00000000 00000000 0002 01 3\n"
	)
	for _, row := range []struct {
		name  string
		table string
		// file is what the kernel tells of socket 1; 0 is nothing.
		file uint32
		want bool
	}{
		{name: "ours by its file", table: ours, file: 7, want: true},
		{name: "ours by its file, bound by another path", table: elsewhere, file: 7, want: true},
		{name: "ours by its file, beside a former one", table: others + ours, file: 7, want: true},
		{name: "ours lost the path", table: ours, file: 8},
		{name: "ours lost the path to another", table: ours + others, file: 8},
		{name: "ours by its path alone", table: unbound + ours, want: true},
		{name: "another bound by the same path", table: ours + others},
		{name: "another bound by the same path, listed first", table: others + ours},
		{name: "ours bound by another path", table: elsewhere},
		{name: "ours only connected", table: connected},
		{name: "only another", table: others},
	} {
		t.Run(row.name, func(t *testing.T) {
			got := heldListener(unixListeners(header+row.table), map[string]bool{"1": true, "3": true}, "/run/a b", 7, func(socket string) (uint32, bool) {
				if socket != "1" {
					t.Errorf("socket %s was asked for", socket)
				}
				return row.file, row.file != 0
			})
			if got != row.want {
				t.Errorf("heldListener = %t, want %t", got, row.want)
			}
		})
	}
}

// Where the kernel tells the file of a socket, neither moving that file nor
// putting another in its place misleads.
func TestListensAtFollowsTheSocketFile(t *testing.T) {
	path := filepath.Join(socketDirectory(t), "s")
	stalledServer(t, path)
	if !kernelTellsSocketFiles() {
		t.Skip("this kernel has no unix socket diagnostics")
	}
	moved := path + "-moved"
	if err := os.Rename(path, moved); err != nil {
		t.Fatal(err)
	}
	if !listensAt(os.Getpid(), moved) {
		t.Error("the listening process is not told once its socket is moved")
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if listensAt(os.Getpid(), path) {
		t.Error("another file at the former path is taken for the socket")
	}
}

// kernelTellsSocketFiles is whether any listening socket of this process has
// an answer.
func kernelTellsSocketFiles() bool {
	for socket := range socketsOf(os.Getpid()) {
		if _, ok := listenerFile(socket); ok {
			return true
		}
	}
	return false
}

// The kernel's reply about one socket (linux/unix_diag.h), whatever this one
// supports.
func TestRepliedFileReadsTheKernelsReply(t *testing.T) {
	order := binary.NativeEndian
	reply := func(kind uint16, body ...byte) []byte {
		message := order.AppendUint32(nil, uint32(diagHeader+len(body))) //nolint:gosec // G115: a few bytes
		message = order.AppendUint16(message, kind)
		return append(append(message, make([]byte, diagHeader-len(message))...), body...)
	}
	attribute := func(kind uint16, value ...byte) []byte {
		encoded := order.AppendUint16(order.AppendUint16(nil, uint16(4+len(value))), kind) //nolint:gosec // G115: a few bytes
		encoded = append(encoded, value...)
		return append(encoded, make([]byte, (4-len(encoded)%4)%4)...)
	}
	socket := func(state byte, attributes ...[]byte) []byte {
		body := make([]byte, diagReply)
		body[0], body[2] = unix.AF_UNIX, state
		for _, encoded := range attributes {
			body = append(body, encoded...)
		}
		return body
	}
	shutdown := attribute(6, 0)
	file := attribute(diagFile, append(order.AppendUint32(nil, 483), 0, 0, 0, 1)...)
	for _, row := range []struct {
		name  string
		reply []byte
		want  uint32
		known bool
	}{
		{name: "a listening socket", reply: reply(unix.SOCK_DIAG_BY_FAMILY, socket(stateListening, file, shutdown)...), want: 483, known: true},
		{name: "the file after another attribute", reply: reply(unix.SOCK_DIAG_BY_FAMILY, socket(stateListening, shutdown, file)...), want: 483, known: true},
		{name: "a listening socket without a file", reply: reply(unix.SOCK_DIAG_BY_FAMILY, socket(stateListening, shutdown)...)},
		{name: "a connected socket", reply: reply(unix.SOCK_DIAG_BY_FAMILY, socket(1, file)...)},
		{name: "attributes that do not advance", reply: reply(unix.SOCK_DIAG_BY_FAMILY, socket(stateListening, make([]byte, 16))...)},
		{name: "a cut reply", reply: reply(unix.SOCK_DIAG_BY_FAMILY, 1, 1, stateListening, 0)},
		{name: "an error", reply: reply(unix.NLMSG_ERROR, socket(stateListening, file)...)},
		{name: "nothing"},
	} {
		t.Run(row.name, func(t *testing.T) {
			if got, known := repliedFile(row.reply); got != row.want || known != row.known {
				t.Errorf("repliedFile = %d, %t; want %d, %t", got, known, row.want, row.known)
			}
		})
	}
}
