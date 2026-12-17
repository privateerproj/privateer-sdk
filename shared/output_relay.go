package shared

import (
	"os"
	"time"
)

// flushWait bounds how long a finished run waits for its last output to reach
// the harness. A subprocess the plugin left running can hold the pipe open.
const flushWait = time.Second

// outputRelay stands between a run and the harness that reads its output. The
// run writes to a pipe that this process reads and passes on. When the harness
// is gone, the relay goes on reading and throws the output away.
//
// Writing to the harness directly would not do. Once nothing reads it, its pipe
// fills and a write blocks; closing the pipe frees such a write only if nothing
// ever called Fd on it, which handing os.Stdout to a subprocess does. It would
// also leave a revert that starts a subprocess with no stdout to give it.
type outputRelay struct {
	harness *os.File // what the harness reads
	run     *os.File // what the run writes to
	done    chan struct{}
}

// relayOutput starts a relay to harness. It returns nil if no pipe can be made;
// the run then writes to the harness directly.
func relayOutput(harness *os.File) *outputRelay {
	read, write, err := os.Pipe()
	if err != nil {
		return nil
	}
	r := &outputRelay{harness: harness, run: write, done: make(chan struct{})}
	go func() {
		defer close(r.done)
		defer func() { _ = read.Close() }()
		buf := make([]byte, 32<<10)
		for {
			n, err := read.Read(buf)
			// An error means the harness is gone. Reading must go on, so that
			// the run never blocks on its output.
			_, _ = harness.Write(buf[:n])
			if err != nil {
				return
			}
		}
	}()
	return r
}

// discard stops passing output on, and frees a write to the harness that is
// blocked because nothing reads it. Only the relay writes to harness, so
// nothing has called Fd on it during the run.
func (r *outputRelay) discard() {
	_ = r.harness.Close()
}

// finish passes on what the run has written so far and ends the relay.
func (r *outputRelay) finish() {
	_ = r.run.Close()
	select {
	case <-r.done:
	case <-time.After(flushWait):
	}
}
