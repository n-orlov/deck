// Package testexec writes the programs a test is about to run. Only tests
// import it.
package testexec

import (
	"os"
	"syscall"
)

// WriteFile is os.WriteFile for a script or binary the test then executes.
//
// A process forked while the file is open for writing inherits that descriptor
// and holds it until its own exec, and the kernel refuses to execute a file
// anyone holds open for writing: the test's exec then fails with "text file
// busy". Any goroutine of the test binary can fork at that moment, an earlier
// test's teardown included. Forks take syscall.ForkLock for writing, so holding
// it for reading here keeps them out until the file is closed.
func WriteFile(name string, data []byte, perm os.FileMode) error {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	return os.WriteFile(name, data, perm)
}
