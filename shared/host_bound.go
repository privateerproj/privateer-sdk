package shared

import (
	"errors"
	"os"
	"sync"

	"github.com/privateerproj/privateer-sdk/internal/interrupt"
)

// errHostGone is returned for a run asked for after the harness exited.
var errHostGone = errors.New("the harness that started this plugin has exited")

// hostBound serves a plugin for as long as the harness that started it is
// there. When the harness dies, hostGone ends the plugin the way a cancelled
// run does: the run in progress, if any, is interrupted and reverts its
// changes, and then the process exits.
type hostBound struct {
	impl Pluginer
	// exit ends the process. It is a field so a test can observe it.
	exit func(code int)

	mu      sync.Mutex
	gone    bool
	running int
	// stdio is what the harness reads the plugin's output from while it runs.
	stdio []*os.File
}

// Start runs the plugin. If the harness exits during the run, the process
// exits once the run has stopped, since nobody is left to return a result to.
func (h *hostBound) Start() (int, error) {
	h.mu.Lock()
	if h.gone {
		h.mu.Unlock()
		return Aborted, errHostGone
	}
	h.running++
	// go-plugin has replaced these with pipes to the harness by the time it
	// serves a call.
	h.stdio = []*os.File{os.Stdout, os.Stderr}
	h.mu.Unlock()

	code, err := h.impl.Start()

	h.mu.Lock()
	h.running--
	done := h.gone && h.running == 0
	h.mu.Unlock()
	if done {
		h.exit(Aborted)
	}
	return code, err
}

// hostGone stops the plugin after the harness has exited. A run in progress is
// not cut off, so that it can revert its changes: pluginkit sees the
// interrupt, finishes the control it is on and starts no other.
func (h *hostBound) hostGone() {
	h.mu.Lock()
	h.gone = true
	running := h.running > 0
	stdio := h.stdio
	h.mu.Unlock()

	if !running {
		h.exit(Aborted)
		return
	}
	// Nothing reads the plugin's output now. Once the pipe is full, a write to
	// it blocks for good, and a step blocked there never finishes, so its
	// change is never reverted. Closing the pipes makes such a write, and any
	// later one, fail at once. The log file still gets every line.
	for _, f := range stdio {
		_ = f.Close()
	}
	interrupt.HarnessGone()
}
