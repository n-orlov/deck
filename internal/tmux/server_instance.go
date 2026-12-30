package tmux

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// backlogRetry is the pause before a connect that found the socket's queue
// full is tried again.
const backlogRetry = 5 * time.Millisecond

// serverInstance names the process that listens on the socket at path, by its
// pid and the moment it started, which no later server shares. It stays the
// same when a server recreates its socket. It runs no tmux and sends nothing.
// It waits until ctx ends for a place in a full queue; the first attempt is
// made also when ctx is over.
func serverInstance(ctx context.Context, path string) (string, error) {
	for {
		instance, err := instanceNow(path)
		if !errors.Is(err, syscall.EAGAIN) {
			return instance, err
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(backlogRetry):
		}
	}
}

// instanceNow is serverInstance without waiting: a socket whose queue is full
// is EAGAIN.
func instanceNow(path string) (string, error) {
	connection, err := net.Dial("unix", path)
	if err != nil {
		return "", err
	}
	defer func() { _ = connection.Close() }()
	socket, ok := connection.(syscall.Conn)
	if !ok {
		return "", errors.New("no descriptor for the tmux socket connection")
	}
	raw, err := socket.SyscallConn()
	if err != nil {
		return "", err
	}
	var pid int
	var peerErr error
	if err := raw.Control(func(descriptor uintptr) { pid, peerErr = peerPID(int(descriptor)) }); err != nil {
		return "", err
	}
	if peerErr != nil {
		return "", peerErr
	}
	started, err := processStart(pid)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%d@%s", pid, started), nil
}

// runningInstance is the pid of the process that serverInstance named
// instance, and whether that process still runs. It opens no connection.
func runningInstance(instance string) (pid int, runs bool) {
	number, started, _ := strings.Cut(instance, "@")
	pid, err := strconv.Atoi(number)
	if err != nil || pid <= 0 {
		return 0, false
	}
	now, err := processStart(pid)
	return pid, err == nil && now == started
}

// listening reports whether a server accepts connections on the socket at
// path; one whose queue of them is full (EAGAIN) does too. It runs no tmux,
// sends nothing and waits for nothing.
func listening(path string) bool {
	connection, err := net.Dial("unix", path)
	if err != nil {
		return errors.Is(err, syscall.EAGAIN)
	}
	_ = connection.Close()
	return true
}
