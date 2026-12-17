//go:build !windows

package hostwatch

import (
	"sync/atomic"
	"testing"
	"time"
)

// fakeParent makes the watch see pid as this process's parent, and polls fast.
func fakeParent(t *testing.T, pid int) *atomic.Int64 {
	t.Helper()
	oldPID, oldGetppid, oldInterval := hostPID, getppid, pollInterval
	t.Cleanup(func() { hostPID, getppid, pollInterval = oldPID, oldGetppid, oldInterval })
	var parent atomic.Int64
	parent.Store(int64(pid))
	hostPID, pollInterval = pid, time.Millisecond
	getppid = func() int { return int(parent.Load()) }
	return &parent
}

func TestWatch(t *testing.T) {
	for name, tc := range map[string]struct{ host, adopter int }{
		"adopted by init":             {host: 4242, adopter: 1},
		"adopted by a subreaper":      {host: 4242, adopter: 77},
		"harness is process 1 itself": {host: 1, adopter: 0},
	} {
		t.Run(name, func(t *testing.T) {
			parent := fakeParent(t, tc.host)
			gone := make(chan struct{}, 2)
			Watch(func() { gone <- struct{}{} })

			select {
			case <-gone:
				t.Fatal("reported the harness gone while it was still the parent")
			case <-time.After(50 * time.Millisecond):
			}
			parent.Store(int64(tc.adopter))
			select {
			case <-gone:
			case <-time.After(5 * time.Second):
				t.Fatal("never reported that the harness is gone")
			}
			select {
			case <-gone:
				t.Error("reported the harness gone twice")
			case <-time.After(50 * time.Millisecond):
			}
		})
	}
}
