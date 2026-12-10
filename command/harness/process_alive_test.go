//go:build !windows

package harness

import (
	"errors"
	"os"
	"syscall"
	"testing"
	"time"
)

// waitForExit fails the test when the process with this PID is still
// running a few seconds on.
func waitForExit(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		p, err := os.FindProcess(pid)
		if err != nil {
			return
		}
		err = p.Signal(syscall.Signal(0))
		if err != nil && !errors.Is(err, syscall.EPERM) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("plugin process %d is still running after its timeout", pid)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
