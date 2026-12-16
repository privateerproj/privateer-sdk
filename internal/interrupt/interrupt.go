// Package interrupt records an interrupt that reaches a served plugin before
// its run starts.
//
// A harness interrupts a plugin to stop it, and a terminal Ctrl-C interrupts
// it too. pluginkit watches for that only while Mobilize runs. An interrupt
// that comes earlier, while the plugin is starting or idle in go-plugin's
// Serve, would be swallowed by Serve, which ignores interrupts, or would kill
// the process before Serve subscribes. Listen subscribes before Serve and
// remembers the interrupt, so Mobilize can still honour it.
package interrupt

import (
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
)

var (
	received atomic.Bool
	listen   sync.Once
	gone     = make(chan struct{})
	goneOnce sync.Once
	// notify subscribes a channel to interrupts. A test replaces it to
	// deliver an interrupt without signalling its own process.
	notify = func(ch chan<- os.Signal) { signal.Notify(ch, Signals()...) }
)

// Signals are the signals that count as an interrupt. A terminal that closes
// sends SIGHUP to the plugin as well as to the harness, because go-plugin starts
// the plugin in the harness's process group, and the default is to end the
// process at once, with its changes in place. A SIGHUP the process was started
// to ignore, as nohup does, stays ignored.
func Signals() []os.Signal {
	if signal.Ignored(syscall.SIGHUP) {
		return []os.Signal{os.Interrupt}
	}
	return []os.Signal{os.Interrupt, syscall.SIGHUP}
}

// Listen starts recording interrupts, once per process. It stays subscribed:
// it is for a served plugin, which go-plugin keeps from ending on an
// interrupt anyway.
func Listen() {
	listen.Do(func() {
		ch := make(chan os.Signal, 1)
		notify(ch)
		go func() {
			for range ch {
				received.Store(true)
			}
		}()
	})
}

// HarnessGone counts as an interrupt that no signal delivered: the harness that
// would have sent one has exited. Only the first call has an effect.
func HarnessGone() {
	goneOnce.Do(func() {
		received.Store(true)
		close(gone)
	})
}

// Gone returns a channel that is closed once HarnessGone is called, so the run
// in progress can log why it stops.
func Gone() <-chan struct{} {
	return gone
}

// Received reports whether an interrupt arrived after Listen, or the harness
// has exited.
func Received() bool {
	return received.Load()
}
