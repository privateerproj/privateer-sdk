//go:build !windows

package command

import (
	"os/exec"
	"syscall"
	"testing"
)

func init() {
	ownProcessGroup = func(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }
}

// A terminal that closes sends SIGHUP to the whole process group, so the plugin
// gets it as well as the harness. It must still revert its change.
func TestRun_PluginProcessTerminalClosedRevertsChange(t *testing.T) {
	endHarnessDuringChange(t, "", func(h *harnessRun) {
		if err := syscall.Kill(-h.cmd.Process.Pid, syscall.SIGHUP); err != nil {
			t.Fatal(err)
		}
		_ = h.cmd.Wait()
	})
}
