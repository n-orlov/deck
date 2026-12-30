package tmux

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// SPEC §9.1 (R526): the kernel's count of the connections that wait tells who
// owns a socket whose queue is full.

func TestQueueIsOfTheProcessThatOwnsTheSocket(t *testing.T) {
	// Started first, so that it does not inherit a listening descriptor.
	other := exec.Command("sleep", "600")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
	path := filepath.Join(socketDirectory(t), "s")
	stalledServer(t, path)
	if !queueIsOf(os.Getpid(), path) {
		t.Error("the process that owns the socket is not told")
	}
	if queueIsOf(other.Process.Pid, path) {
		t.Error("another process is told")
	}
	moved := path + "-moved"
	if err := os.Rename(path, moved); err != nil {
		t.Fatal(err)
	}
	if !queueIsOf(os.Getpid(), moved) {
		t.Error("the process is not told once its socket has moved")
	}
	if queueIsOf(os.Getpid(), path) {
		t.Error("a process is told at a path without a file")
	}
}

// A server that takes connections again meanwhile is known by them.
func TestQueueIsOfAServerThatTakesConnections(t *testing.T) {
	path := startServerIn(t, privateClient(t, "taking").Socket, socketDirectory(t))
	if pid := serverProcess(t, path); !queueIsOf(pid, path) {
		t.Error("the server that takes the connections is not told")
	}
	if queueIsOf(os.Getpid(), path) {
		t.Error("another process is told")
	}
}

func TestWaitedForNeedsOneSocketWithAllWaitingConnections(t *testing.T) {
	before := map[string]uint64{"1": 2, "2": 5, "3": 7}
	for _, row := range []struct {
		name string
		now  map[string]uint64
		want string
	}{
		{name: "none risen", now: before},
		{name: "one risen", now: map[string]uint64{"1": 2, "2": 5 + queueProbes, "3": 7}, want: "2"},
		{name: "one risen by less", now: map[string]uint64{"1": 2, "2": 4 + queueProbes, "3": 7}},
		{name: "two risen", now: map[string]uint64{"1": 2 + queueProbes, "2": 5 + queueProbes, "3": 7}},
		{name: "a new socket", now: map[string]uint64{"4": 2 + queueProbes}},
	} {
		if got, found := waitedFor(before, row.now); got != row.want || found != (row.want != "") {
			t.Errorf("%s: waitedFor = %q, %t; want %q", row.name, got, found, row.want)
		}
	}
}

func TestParseReferencesReadsListeningSockets(t *testing.T) {
	table := "Num       RefCount Protocol Flags    Type St Inode Path\n" +
		"0000000000000000: 00000012 00000000 00010000 0001 01 1259608369 /tmp/tmux-1000/a name\n" +
		"0000000000000000: 00000003 00000000 00000000 0001 02     0 /tmp/tmux-1000/a name\n" +
		"0000000000000000: 00000003 00000000 00000000 0001 03 4711\n" +
		"0000000000000000: 00000002 00000000 00010000 0001 01 42\n" +
		"0000000000000000: 0000\n"
	want := map[string]uint64{"1259608369": 0x12, "42": 2}
	if got := parseReferences(table); !maps.Equal(got, want) {
		t.Errorf("parseReferences = %v, want %v", got, want)
	}
}
