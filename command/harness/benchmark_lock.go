package harness

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/gofrs/flock"
	"github.com/privateerproj/privateer-sdk/utils"
)

const (
	benchmarkLockFilename = ".benchmark.lock"
	benchmarkLockRetry    = 20 * time.Millisecond
)

// lockBenchmarkOutput coordinates harness processes using the same target
// directory. The plugin can continue to write the usual benchmark.json.
func lockBenchmarkOutput(ctx context.Context, dir string) (*flock.Flock, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, utils.DirPermissions); err != nil {
		return nil, fmt.Errorf("creating benchmark output directory %s: %w", dir, err)
	}

	lockPath := filepath.Join(dir, benchmarkLockFilename)
	lock, err := newOutputLock(lockPath)
	if err != nil {
		return nil, err
	}
	locked, err := lock.TryLockContext(ctx, benchmarkLockRetry)
	if err != nil {
		return nil, fmt.Errorf("locking benchmark output %s: %w", lockPath, err)
	}
	if !locked {
		return nil, fmt.Errorf("could not lock benchmark output %s", lockPath)
	}
	return lock, nil
}

// newOutputLock returns the lock for the file at path, without locking it. The
// file stays in place afterwards so that waiters always lock the same inode. It
// refuses anything but a regular file: opening a named pipe, for example, would
// wait for another process to open it too.
func newOutputLock(path string) (*flock.Flock, error) {
	info, err := os.Lstat(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("checking output lock %s: %w", path, err)
	}
	if info != nil && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("output lock %s is not a regular file", path)
	}
	// Use the platform's open flags, as the plugin store lock does.
	return flock.New(path, flock.SetPermissions(0o644)), nil
}
