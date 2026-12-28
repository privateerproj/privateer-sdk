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
	info, err := os.Lstat(lockPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("checking benchmark output lock %s: %w", lockPath, err)
	}
	if info != nil && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("benchmark output lock %s is not a regular file", lockPath)
	}

	// Keep the file in place so waiters always lock the same inode. Use the
	// platform's open flags, as the plugin store lock does.
	lock := flock.New(lockPath, flock.SetPermissions(0o644))
	locked, err := lock.TryLockContext(ctx, benchmarkLockRetry)
	if err != nil {
		return nil, fmt.Errorf("locking benchmark output %s: %w", lockPath, err)
	}
	if !locked {
		return nil, fmt.Errorf("could not lock benchmark output %s", lockPath)
	}
	return lock, nil
}
