package testexec

import (
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
)

// A script runs right after it is written even while other goroutines fork
// without pause. With a plain os.WriteFile this fails with "text file busy".
func TestAScriptRunsRightAfterItIsWrittenWhileOthersFork(t *testing.T) {
	stop := make(chan struct{})
	var forkers sync.WaitGroup
	for range 4 {
		forkers.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					_ = exec.Command("/bin/sh", "-c", ":").Run()
				}
			}
		})
	}
	defer forkers.Wait()
	defer close(stop)

	dir := t.TempDir()
	for i := range 500 {
		script := filepath.Join(dir, strconv.Itoa(i))
		if err := WriteFile(script, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(script).CombinedOutput(); err != nil {
			t.Fatalf("script %d: %v: %s", i, err, out)
		}
	}
}
