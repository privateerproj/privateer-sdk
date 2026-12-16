//go:build !windows

package interrupt

import (
	"os"
	"os/signal"
	"slices"
	"syscall"
	"testing"
)

func TestSignals(t *testing.T) {
	// Reset does not undo Ignore; subscribing does.
	unignore := func() {
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, syscall.SIGHUP)
		signal.Stop(ch)
	}
	unignore()
	if !slices.Contains(Signals(), os.Signal(syscall.SIGHUP)) {
		t.Error("a closed terminal does not count as an interrupt")
	}
	signal.Ignore(syscall.SIGHUP)
	t.Cleanup(unignore)
	if slices.Contains(Signals(), os.Signal(syscall.SIGHUP)) {
		t.Error("SIGHUP is taken back from a process started to ignore it, as under nohup")
	}
}
