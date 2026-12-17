//go:build windows

package hostwatch

import "os"

// waitForExit waits until the process pid exits. Windows keeps reporting the
// parent a process started with, even after it exits, so the parent's handle
// is waited on instead; unlike on Unix, that works for any process. It reports
// false when the process cannot be opened or waited on.
func waitForExit(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	_, err = p.Wait()
	return err == nil
}
