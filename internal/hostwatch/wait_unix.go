//go:build !windows

package hostwatch

import (
	"os"
	"time"
)

var (
	// pollInterval is how often the parent is checked. Asking for it is one
	// cheap system call, and a second is short next to a control.
	pollInterval = time.Second
	// getppid is a variable so a test can change the parent.
	getppid = os.Getppid
)

// waitForExit waits until pid is no longer this process's parent. The kernel
// gives a process a new parent, init or a subreaper, only when its own exits.
// Comparing with pid rather than with 1 keeps this right in a container, where
// the harness itself can be process 1.
func waitForExit(pid int) bool {
	for getppid() == pid {
		time.Sleep(pollInterval)
	}
	return true
}
