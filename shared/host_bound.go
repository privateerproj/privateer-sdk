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

	mu           sync.Mutex
	gone         bool
	running      int
	relays       []*outputRelay // shared by active runs
	restoreStdio func()         // ends the relays after the last active run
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
	if h.running == 1 {
		h.restoreStdio = h.relayStdio()
	}
	h.mu.Unlock()

	code, err := h.impl.Start()

	h.mu.Lock()
	h.running--
	done := h.gone && h.running == 0
	if h.running == 0 && h.restoreStdio != nil {
		// Keep the shared relays until every overlapping Start has returned.
		// Restore while holding mu so hostGone and a new Start cannot observe
		// half-cleaned relay state.
		h.restoreStdio()
		h.restoreStdio = nil
	}
	h.mu.Unlock()
	if done {
		h.exit(Aborted)
	}
	return code, err
}

// relayStdio puts a relay in front of the process's stdout and stderr for the
// first active run, and returns a function that ends them. go-plugin has
// replaced both with pipes to the harness by the time it serves a call. h.mu
// must be held. Overlapping runs share these relays; the caller runs the
// cleanup only after the last active run returns, also with h.mu held.
func (h *hostBound) relayStdio() (restore func()) {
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
		h.relays = nil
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
	if h.running == 0 {
		h.mu.Unlock()
		h.exit(Aborted)
		return
	}
	// Nothing reads the plugin's output now. The log file still gets every line.
	for _, r := range h.relays {
		r.discard()
	}
	h.mu.Unlock()
	interrupt.HarnessGone()
}
