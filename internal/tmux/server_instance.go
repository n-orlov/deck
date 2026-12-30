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
func serverInstance(ctx context.Context, path string) (string, error) {
	connection, err := dialServer(ctx, path)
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

// instanceRuns reports whether the process that serverInstance named instance
// still runs. It opens no connection.
func instanceRuns(instance string) bool {
	number, started, _ := strings.Cut(instance, "@")
	pid, err := strconv.Atoi(number)
	if err != nil || pid <= 0 {
		return false
	}
	now, err := processStart(pid)
	return err == nil && now == started
}

// dialServer connects to the socket at path, waiting until ctx ends for a
// place in a full queue. The first attempt is made also when ctx is over: a
// connect to a unix socket succeeds or fails at once.
func dialServer(ctx context.Context, path string) (net.Conn, error) {
	attempt := context.WithoutCancel(ctx)
	for {
		connection, err := (&net.Dialer{}).DialContext(attempt, "unix", path)
		if !errors.Is(err, syscall.EAGAIN) {
			return connection, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(backlogRetry):
		}
	}
}
