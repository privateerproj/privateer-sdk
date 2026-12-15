package shared

import (
	"fmt"
	"time"
)

// stopGrace is how long StartWithin waits, after stopping a plugin that ran
// past its timeout, for its Start call to return. go-plugin's Kill asks the
// plugin to exit and forces it after two seconds, so Start returns well
// within this; the wait only keeps a stuck call from holding the run.
var stopGrace = 10 * time.Second

// StartWithin runs a plugin's Start, given as start, and returns its result.
// With a timeout above zero, when start has not returned by then it calls
// stop, which ends the plugin process, and returns InternalError with an
// error saying so; timedOut reports that case. pvtr run and pvtr benchmark
// both use it, with the go-plugin client's Kill as stop.
func StartWithin(start func() (int, error), timeout time.Duration, stop func()) (code int, err error, timedOut bool) {
	if timeout <= 0 {
		code, err = start()
		return code, err, false
	}
	type result struct {
		code int
		err  error
	}
	done := make(chan result, 1)
	go func() {
		c, e := start()
		done <- result{c, e}
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case r := <-done:
		return r.code, r.err, false
	case <-timer.C:
	}
	stop()
	select {
	case <-done:
	case <-time.After(stopGrace):
	}
	return InternalError, fmt.Errorf("did not finish within %s, so pvtr stopped it; it wrote no results, and if it applies changes (invasive), they were not reverted", timeout), true
}
