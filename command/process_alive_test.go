//go:build !windows

package command

import (
	"errors"
	"os"
	"syscall"
)

// processAlive reports whether a process with this PID exists. Signal 0
// checks without sending anything.
func processAlive(pid int) (bool, error) {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false, err
	}
	err = p.Signal(syscall.Signal(0))
	if err == nil || errors.Is(err, syscall.EPERM) {
		return true, nil
	}
	return false, nil
}
