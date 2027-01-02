package install

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/privateerproj/privateer-sdk/internal/manifest"
	"github.com/privateerproj/privateer-sdk/internal/verify"
	"github.com/privateerproj/privateer-sdk/utils"
)

// installStoreBinary publishes the binary and then records it, under the same
// lock used by uninstall. Keep the existing path on reinstall so consumers of
// that path can continue to find the plugin.
func installStoreBinary(ctx context.Context, store string, entry manifest.Plugin, data []byte) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if err := os.MkdirAll(store, 0o755); err != nil {
		return fmt.Errorf("creating plugin store: %w", err)
	}
	return manifest.WithWriteLock(ctx, store, func(m *manifest.Manifest) error {
		if entry.Coordinate == "" {
			// Local plugins can resolve to the same destination: foo and
			// foo.exe on Windows, and names differing only in case on any
			// case-insensitive filesystem. Only the new record has its digest.
			for _, installed := range m.Plugins {
				if sameBinaryPath(store, installed.BinaryPath, entry.BinaryPath) {
					m.RemoveVersion(installed.Name, installed.Version)
				}
			}
		} else if existing := pinEntry(m, entry.Coordinate); existing != nil && existing.SignerIdentity != "" && existing.SignerIdentity != entry.SignerIdentity {
			// Another concurrent install may have established a TOFU pin after
			// verifyAndInstall's unlocked manifest read. Reject before writing
			// the binary or mutating the manifest.
			return fmt.Errorf("verifying %s:%s: %w: got %q, pinned %q",
				entry.Coordinate, entry.Version, verify.ErrIdentityMismatch, entry.SignerIdentity, existing.SignerIdentity)
		}
		m.Add(entry)
		return commitBinary(store, entry.BinaryPath, data, func() error {
			if err := m.Save(store); err != nil {
				return fmt.Errorf("saving plugin manifest: %w", err)
			}
			return nil
		})
	})
}

// sameBinaryPath reports whether two manifest binary paths name one file in
// store. Equal paths always do. Paths differing only in case do when the
// filesystem is case-insensitive (macOS default, Windows), so "local/Foo" and
// "local/foo" are one entry there and two distinct files on Linux; comparing
// the files themselves tells the two apart. Other spellings (a hard link, a
// symlink) are left alone: uninstalling one name does not remove the other.
func sameBinaryPath(store, a, b string) bool {
	if a == b {
		return true
	}
	if !strings.EqualFold(a, b) {
		return false
	}
	aInfo, err := os.Stat(filepath.Join(store, a))
	if err != nil {
		return false
	}
	bInfo, err := os.Stat(filepath.Join(store, b))
	if err != nil {
		return false
	}
	return os.SameFile(aInfo, bInfo)
}

// commitBinary restores the original file if the manifest save fails after a
// binary was written. Both paths are under the writer lock, so rollback cannot
// overwrite a different install that committed in the meantime.
func commitBinary(store, relPath string, data []byte, save func() error) error {
	dest := filepath.Join(store, relPath)
	backup, err := backupBinary(dest)
	if err != nil {
		return fmt.Errorf("backing up plugin binary %s: %w", dest, err)
	}
	if err := writePluginBinary(store, relPath, data); err != nil {
		return errors.Join(fmt.Errorf("writing plugin binary: %w", err), removeBinaryBackup(backup))
	}
	if err := save(); err != nil {
		if restoreErr := restoreBinary(dest, backup); restoreErr != nil {
			return errors.Join(err, restoreErr)
		}
		return errors.Join(err, removeBinaryBackup(backup))
	}
	return removeBinaryBackup(backup)
}

// backupBinary saves the existing file beside its destination, so restoring it
// needs only a rename. A link is saved as a link rather than read through.
func backupBinary(dest string) (string, error) {
	info, err := os.Lstat(dest)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
		return "", fmt.Errorf("destination is not a regular file or symlink")
	}
	tmpDir, err := os.MkdirTemp(filepath.Dir(dest), ".install-backup-")
	if err != nil {
		return "", err
	}
	backup := filepath.Join(tmpDir, filepath.Base(dest))
	if info.Mode()&os.ModeSymlink != 0 {
		var target string
		target, err = os.Readlink(dest)
		if err == nil {
			err = os.Symlink(target, backup)
		}
	} else {
		// The replacement is by rename, so a hard link retains the old
		// inode without copying it. Some filesystems lack hard links.
		if err = os.Link(dest, backup); err != nil {
			err = copyBinaryBackup(dest, backup, info.Mode().Perm())
		}
	}
	if err != nil {
		return "", errors.Join(err, removeBinaryBackup(backup))
	}
	return backup, nil
}

func copyBinaryBackup(src, dst string, perm fs.FileMode) error {
	reader, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = reader.Close() }()
	writer, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(writer, reader)
	return errors.Join(copyErr, writer.Chmod(perm), writer.Close())
}

func restoreBinary(dest, backup string) error {
	if backup == "" {
		if err := os.Remove(dest); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("removing unrecorded binary %s: %w", dest, err)
		}
		return nil
	}
	if err := os.Rename(backup, dest); err != nil {
		return fmt.Errorf("restoring %s from %s: %w", dest, backup, err)
	}
	return nil
}

func removeBinaryBackup(backup string) error {
	if backup == "" {
		return nil
	}
	dir := filepath.Dir(backup)
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("removing plugin binary backup %s: %w", dir, err)
	}
	return nil
}

// writePluginBinary creates the full parent chain and publishes a complete
// executable by rename, with the same path layout for local and hub installs.
func writePluginBinary(store, relPath string, data []byte) error {
	dest := filepath.Join(store, relPath)
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return fmt.Errorf("creating binaries dir: %w", err)
	}
	return utils.WriteFileAtomic(dest, data, 0o755)
}
