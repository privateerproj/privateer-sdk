//go:build windows

package command

import "errors"

// errNoProcessCheck tells a test the platform cannot check a PID cheaply.
var errNoProcessCheck = errors.New("checking a PID is not supported on Windows")

func processAlive(int) (bool, error) { return false, errNoProcessCheck }
