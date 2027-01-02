package pluginkit

import (
	"os"
	"os/signal"
	"sync/atomic"

	hclog "github.com/hashicorp/go-hclog"

	"github.com/privateerproj/privateer-sdk/internal/interrupt"
)

// notifyInterrupt and stopInterrupt subscribe and unsubscribe a channel to
// interrupts. They are variables so a test can deliver an interrupt without
// signalling its own process.
var (
	notifyInterrupt = func(ch chan<- os.Signal) { signal.Notify(ch, interrupt.Signals()...) }
	stopInterrupt   = func(ch chan<- os.Signal) { signal.Stop(ch) }
	// interruptedBefore reports an interrupt a served plugin received before
	// Mobilize started watching: see shared.Serve.
	interruptedBefore = interrupt.Received
	// harnessGone is closed when the harness that started the plugin exits.
	harnessGone = interrupt.Gone
)

// interruptWatch records whether the plugin was interrupted during Mobilize.
// A harness that is cancelled sends its running plugins an interrupt, and a
// terminal Ctrl-C reaches them too. go-plugin's server ignores interrupts, so
// without this watch the plugin would never notice either. A harness that dies
// sends nothing, so the plugin notices that itself and it counts the same.
type interruptWatch struct {
	interrupted atomic.Bool
	ch          chan os.Signal
	done        chan struct{}
	exited      chan struct{}
}

// watchInterrupt starts watching for an interrupt. Only the first one is
// handled: the watch then unsubscribes, so a second interrupt has its usual
// effect, ending a plugin run on its own with debug.
func watchInterrupt(logger hclog.Logger) *interruptWatch {
	w := &interruptWatch{ch: make(chan os.Signal, 1), done: make(chan struct{}), exited: make(chan struct{})}
	notifyInterrupt(w.ch)
	go func() {
		defer close(w.exited)
		select {
		case <-w.ch:
			w.interrupted.Store(true)
			logger.Error("interrupted: finishing the current control, then reverting changes and skipping the rest")
			stopInterrupt(w.ch)
		case <-harnessGone():
			w.interrupted.Store(true)
			logger.Error("the harness that started this plugin has exited: finishing the current control, then reverting changes and skipping the rest")
		case <-w.done:
		}
	}()
	return w
}

// requested reports whether an interrupt has arrived, during Mobilize or,
// for a served plugin, before it.
func (w *interruptWatch) requested() bool {
	return w.interrupted.Load() || interruptedBefore()
}

// stop ends the watch and waits for it, so it logs nothing after Mobilize
// returns.
func (w *interruptWatch) stop() {
	close(w.done)
	<-w.exited
	stopInterrupt(w.ch)
}
