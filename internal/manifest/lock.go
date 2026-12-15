package manifest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/gofrs/flock"
)

const (
	lockFilename = ".plugins.lock"
	lockRetry    = 20 * time.Millisecond
)

// WithWriteLock loads a fresh manifest under the binaries directory's OS lock.
// The callback decides when to save it and can use the same lock for the binary
// writes or deletes associated with that save. Readers can still use Load
// while a writer holds the lock because Save publishes the JSON by rename.
func WithWriteLock(ctx context.Context, binariesPath string, edit func(*Manifest) error) (err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	lockPath := filepath.Join(binariesPath, lockFilename)
	info, statErr := os.Stat(lockPath)
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return fmt.Errorf("locking plugin store %s: %w", binariesPath, statErr)
	}
	if info != nil && !info.Mode().IsRegular() {
		return fmt.Errorf("locking plugin store %s: %s is not a regular file", binariesPath, lockPath)
	}
	// Leave the file in place. Deleting it could give two waiting processes
	// locks on different files while each thinks it owns the same store.
	// Use flock's platform defaults so a shared store can reuse a readable
	// lock file even when its current writer cannot write to the file itself.
	lock := flock.New(lockPath, flock.SetPermissions(0o644))
	locked, err := lock.TryLockContext(ctx, lockRetry)
	if err != nil {
		return fmt.Errorf("locking plugin store %s: %w", binariesPath, err)
	}
	if !locked {
		return fmt.Errorf("could not lock plugin store %s", binariesPath)
	}
	defer func() {
		if unlockErr := lock.Close(); unlockErr != nil {
			err = errors.Join(err, fmt.Errorf("unlocking plugin store %s: %w", binariesPath, unlockErr))
		}
	}()

	if err := ctx.Err(); err != nil {
		return fmt.Errorf("locking plugin store %s: %w", binariesPath, err)
	}
	m, err := Load(binariesPath)
	if err != nil {
		return err
	}
	return edit(m)
}

// Update applies and saves a manifest-only change under the store lock.
func Update(binariesPath string, mutate func(*Manifest) error) error {
	return WithWriteLock(context.Background(), binariesPath, func(m *Manifest) error {
		if err := mutate(m); err != nil {
			return err
		}
		return m.Save(binariesPath)
	})
}
