package service

import (
	"context"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/n-orlov/deck/internal/store"
)

// accountLookupTimeout bounds getent, which may ask a directory service.
const accountLookupTimeout = 2 * time.Second

// paneVariable is key as a pane of session launched by this process would have
// it: the session env over the config [env] over what tmux gives a new session,
// which update-environment can make this process's own. "" is unset or empty.
func (s Service) paneVariable(session store.Session, key string) string {
	if value, ok := s.resolveLaunchEnv("", session.Env)[key]; ok {
		return value
	}
	if s.TMux.Socket == "" {
		return os.Getenv(key)
	}
	value, _ := s.TMux.PaneVariable(context.Background(), key)
	return value
}

// paneHome is the home directory an agent has in a pane of session: the pane's
// HOME and, where that is unset or empty, the user's home in the account
// database, which is what the agents fall back to. "" is unknown.
func (s Service) paneHome(session store.Session) string {
	if home := s.paneVariable(session, "HOME"); home != "" {
		return home
	}
	return accountHome()
}

// accountHome is this user's home directory in the system's account database,
// "" when it has no entry. Package user is asked on macOS only: elsewhere a
// build without cgo answers $HOME for an account it does not find.
func accountHome() string {
	uid := strconv.Itoa(os.Getuid())
	if runtime.GOOS == "darwin" {
		if account, err := user.LookupId(uid); err == nil {
			return account.HomeDir
		}
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), accountLookupTimeout)
	defer cancel()
	entries, err := exec.CommandContext(ctx, "getent", "passwd", uid).Output() //nolint:gosec // G204: a fixed program, and the one argument is this process's own uid
	if err != nil {
		entries, _ = os.ReadFile("/etc/passwd") // a system without getent
	}
	return passwdHome(string(entries), uid)
}

// passwdHome is the home directory of uid in entries, lines of passwd(5).
func passwdHome(entries, uid string) string {
	for line := range strings.Lines(entries) {
		if fields := strings.Split(strings.TrimSpace(line), ":"); len(fields) == 7 && fields[2] == uid {
			return fields[5]
		}
	}
	return ""
}

// physicalDir is the directory a process started in dir runs in: what its links
// resolve to, or dir when that cannot be told.
func physicalDir(dir string) string {
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		return resolved
	}
	return dir
}
