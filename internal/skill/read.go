package skill

import (
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
)

// maxInstalledBytes is the largest existing SKILL.md deck reads.
const maxInstalledBytes = 1 << 20

var errOversized = errors.New("larger than 1 MiB")

// ReadInstalled reads an existing SKILL.md, links followed. A cloned repository
// can put anything at that path, so the open never blocks (a FIFO with no
// writer), and only a regular file of at most 1 MiB is read. Anything else is
// an error: a file deck cannot read, and so does not write.
func ReadInstalled(path string) (string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOCTTY, 0) //nolint:gosec // G304: a skill path built from the agent homes and the project root, opened read-only and without blocking
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	text, err := readSmallRegular(f)
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	return text, nil
}

// readSmallRegular reads f when it is a regular file of at most 1 MiB. Any other
// file is refused by its type and size, before a byte of it is read.
func readSmallRegular(f *os.File) (string, error) {
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("not a regular file")
	}
	if info.Size() > maxInstalledBytes {
		return "", errOversized
	}
	return readCapped(f)
}

// readCapped reads f and never takes more than 1 MiB. A file that grew past that
// since its size was checked is refused by its new size, not by reading on.
func readCapped(f *os.File) (string, error) {
	data, err := io.ReadAll(io.LimitReader(f, maxInstalledBytes))
	if err != nil {
		return "", err
	}
	if len(data) < maxInstalledBytes {
		return string(data), nil
	}
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if info.Size() != maxInstalledBytes {
		return "", errOversized
	}
	return string(data), nil
}
