// Package hostwatch tells a plugin process that the harness that started it
// is gone.
//
// go-plugin's server runs until its client ends the session. A harness that
// is killed ends nothing, so without this the plugin would go on evaluating,
// and changing its target, with nobody left to stop it.
package hostwatch

import "os"

// hostPID is the process that started this one. It is read as the program
// initializes, because on Unix a process whose parent is gone has a new
// parent, and reading it later could find that one instead.
var hostPID = os.Getppid()

// Watch calls gone once, from its own goroutine, when the process that started
// this one has exited. If it cannot tell, it never calls gone: a plugin must
// not stop because a check failed.
func Watch(gone func()) {
	go func() {
		if waitForExit(hostPID) {
			gone()
		}
	}()
}
