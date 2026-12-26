package skill

import (
	"fmt"
	"io"
	"os"
	"syscall"
)

// maxInstalledBytes is the largest existing SKILL.md deck reads.
const maxInstalledBytes = 1 << 20

// ReadInstalled reads an existing SKILL.md, links followed. A cloned repository
// can put anything at that path, so the open never blocks (a FIFO with no
// writer), only a regular file is read, and at most 1 MiB of it. Anything else
// is an error: a file deck cannot read, and so does not write.
func ReadInstalled(path string) (string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOCTTY, 0) //nolint:gosec // G304: a skill path built from the agent homes and the project root, opened read-only and without blocking
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxInstalledBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxInstalledBytes {
		return "", fmt.Errorf("%s is larger than 1 MiB", path)
	}
	return string(data), nil
}
