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
	relays  []*outputRelay // of the run in progress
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
	restore := h.relayStdio()
	h.mu.Unlock()

	code, err := h.impl.Start()
	restore()

	h.mu.Lock()
	h.running--
	done := h.gone && h.running == 0
	h.mu.Unlock()
	if done {
		h.exit(Aborted)
	}
	return code, err
}

// relayStdio puts a relay in front of the process's stdout and stderr for the
// run that is starting, and returns a function that ends it. go-plugin has
// replaced both with pipes to the harness by the time it serves a call. h.mu
// must be held. A run that starts while another is in progress shares its
// relays.
func (h *hostBound) relayStdio() (restore func()) {
	if h.running > 1 {
		return func() {}
	}
	var undo []func()
	for _, stream := range []**os.File{&os.Stdout, &os.Stderr} {
		harness := *stream
		relay := relayOutput(harness)
		if relay == nil {
			continue
		}
		*stream = relay.run
		h.relays = append(h.relays, relay)
		undo = append(undo, func() {
			*stream = harness
			relay.finish()
		})
	}
	return func() {
		h.mu.Lock()
		h.relays = nil
		h.mu.Unlock()
		for _, f := range undo {
			f()
		}
	}
}

// hostGone stops the plugin after the harness has exited. A run in progress is
// not cut off, so that it can revert its changes: pluginkit sees the
// interrupt, finishes the control it is on and starts no other.
func (h *hostBound) hostGone() {
	h.mu.Lock()
	h.gone = true
	running := h.running > 0
	relays := h.relays
	h.mu.Unlock()

	if !running {
		h.exit(Aborted)
		return
	}
	// Nothing reads the plugin's output now. The log file still gets every line.
	for _, r := range relays {
		r.discard()
	}
	interrupt.HarnessGone()
}
