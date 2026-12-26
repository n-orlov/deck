package audit

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// The audit log's bounds (R516). They are constants, not settings.
const (
	// rotateAtBytes is the size at which the next append rotates the log.
	rotateAtBytes = 20 << 20
	// rotationLockSuffix names the file rotation locks. It is never renamed,
	// so every process locks the same file whichever log is current.
	rotationLockSuffix = ".lock"
)

// rotateIfFull moves a log that has reached rotateAtBytes aside before an
// append. It never fails and never waits: whatever goes wrong, the append
// that follows goes to the current file.
func (l *Logger) rotateIfFull() {
	if l.full() {
		l.rotateUnderLock()
	}
}

// rotateUnderLock rotates if this process gets the rotation lock at once and
// the log is still full then: another process may have rotated it between the
// first look and the lock. One that does not get the lock just appends.
func (l *Logger) rotateUnderLock() {
	lock, err := os.OpenFile(l.path+rotationLockSuffix, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return
	}
	defer func() { _ = lock.Close() }()
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return
	}
	defer func() { _ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN) }()
	if l.full() {
		l.shiftArchives()
	}
}

func (l *Logger) full() bool {
	info, err := os.Stat(l.path)
	return err == nil && info.Size() >= rotateAtBytes
}

// shiftArchives renames .1 to .2, which drops an older .2, and the log to .1.
// A rename keeps the file's permissions. When .1 is there and cannot move,
// the log stays where it is, so that archive is not overwritten.
func (l *Logger) shiftArchives() {
	newest := l.path + ".1"
	if err := os.Rename(newest, l.path+".2"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return
	}
	_ = os.Rename(l.path, newest)
}
