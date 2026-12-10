// Package configload records how the startup config load went.
// command.ReadConfig only logs a config it cannot read and carries on, and
// code that must not act on a partly loaded config needs to know that it did.
// internal/install cannot import command, so both share this package.
package configload

import "sync"

var (
	mu      sync.Mutex
	loadErr error
)

// Record stores the outcome of a config load: why it failed, or nil when the
// config loaded or none was found. It replaces any earlier outcome.
func Record(err error) {
	mu.Lock()
	defer mu.Unlock()
	loadErr = err
}

// Err returns the error last recorded.
func Err() error {
	mu.Lock()
	defer mu.Unlock()
	return loadErr
}
