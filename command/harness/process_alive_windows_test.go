//go:build windows

package harness

import "testing"

// waitForExit cannot check a PID cheaply on Windows, so it does not.
func waitForExit(t *testing.T, _ int) {
	t.Log("not checking that the plugin process exited on Windows")
}
