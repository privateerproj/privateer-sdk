// Package configload records startup config state shared between command,
// config, and internal/install without introducing import cycles or public API.
package configload

import (
	"sync"

	"github.com/spf13/pflag"
)

var (
	mu        sync.Mutex
	loadErr   error
	baseFlags *pflag.FlagSet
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

// BindBaseFlags records the persistent flag set registered by command.SetBase
// so config and command can tell when a flag (such as --loglevel) was passed
// explicitly on the command line rather than coming from a default or config.
func BindBaseFlags(fs *pflag.FlagSet) {
	mu.Lock()
	defer mu.Unlock()
	baseFlags = fs
}

// ChangedFlagValue returns the named base flag's value only when the flag was
// explicitly set on the command line.
func ChangedFlagValue(name string) (string, bool) {
	mu.Lock()
	fs := baseFlags
	mu.Unlock()
	if fs == nil {
		return "", false
	}
	f := fs.Lookup(name)
	if f == nil || !f.Changed {
		return "", false
	}
	return f.Value.String(), true
}
