package install

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/privateerproj/privateer-sdk/internal/manifest"
)

func TestCommitBinary_RollsBackFailedManifestSave(t *testing.T) {
	saveErr := errors.New("could not save manifest")
	for _, existing := range []bool{false, true} {
		name := "new install"
		if existing {
			name = "replacement"
		}
		t.Run(name, func(t *testing.T) {
			store := t.TempDir()
			rel := filepath.Join("local", "fixture")
			dest := filepath.Join(store, rel)
			const oldPerm = 0o710
			if existing {
				if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(dest, []byte("previous binary"), oldPerm); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(dest, oldPerm); err != nil {
					t.Fatal(err)
				}
			}

			err := commitBinary(store, rel, []byte("new binary"), func() error {
				assertBinaryContents(t, dest, "new binary")
				return saveErr
			})
			if !errors.Is(err, saveErr) {
				t.Fatalf("expected manifest failure to be preserved, got %v", err)
			}
			if existing {
				assertBinaryContents(t, dest, "previous binary")
				if runtime.GOOS != "windows" {
					info, err := os.Stat(dest)
					if err != nil || info.Mode().Perm() != oldPerm {
						t.Errorf("restored permissions = %v, stat error = %v", info, err)
					}
				}
			} else if _, err := os.Stat(dest); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("unrecorded binary was left in place: %v", err)
			}
			assertNoBinaryBackup(t, dest)
		})
	}
}

func TestCommitBinary_RestoresSymlinkOnSaveFailure(t *testing.T) {
	store := t.TempDir()
	const rel = "scanner"
	dest := filepath.Join(store, rel)
	target := filepath.Join(store, "original")
	if err := os.WriteFile(target, []byte("linked binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	const link = "original"
	if err := os.Symlink(link, dest); err != nil {
		t.Skipf("creating symlink: %v", err)
	}
	badSave := errors.New("save rejected")
	err := commitBinary(store, rel, []byte("replacement"), func() error {
		assertBinaryContents(t, dest, "replacement")
		assertBinaryContents(t, target, "linked binary")
		return badSave
	})
	if !errors.Is(err, badSave) {
		t.Fatalf("expected save error, got %v", err)
	}
	if got, err := os.Readlink(dest); err != nil || got != link {
		t.Fatalf("restored link = %q, error = %v", got, err)
	}
	assertBinaryContents(t, dest, "linked binary")
	assertNoBinaryBackup(t, dest)
}

func TestCommitBinary_CleansBackupAfterSuccessfulReplacement(t *testing.T) {
	store := t.TempDir()
	const rel = "scanner"
	dest := filepath.Join(store, rel)
	if err := os.WriteFile(dest, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	err := commitBinary(store, rel, []byte("new"), func() error {
		assertBinaryContents(t, dest, "new")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	assertBinaryContents(t, dest, "new")
	assertNoBinaryBackup(t, dest)
}

func TestCommitBinary_LeavesBackupIfRollbackFails(t *testing.T) {
	store := t.TempDir()
	const rel = "scanner"
	dest := filepath.Join(store, rel)
	if err := os.WriteFile(dest, []byte("original"), 0o755); err != nil {
		t.Fatal(err)
	}
	badSave := errors.New("save failed")
	err := commitBinary(store, rel, []byte("replacement"), func() error {
		if err := os.Remove(dest); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(dest, 0o755); err != nil {
			t.Fatal(err)
		}
		return badSave
	})
	if !errors.Is(err, badSave) {
		t.Fatalf("expected save error and rollback failure, got %v", err)
	}
	backups, globErr := filepath.Glob(filepath.Join(store, ".install-backup-*", rel))
	if globErr != nil || len(backups) != 1 {
		t.Fatalf("expected the backup to survive a failed restore: %v, %v", backups, globErr)
	}
	assertBinaryContents(t, backups[0], "original")
}

func TestInstallStoreBinary_UnreadableManifestLeavesExistingFile(t *testing.T) {
	store := t.TempDir()
	entry := manifest.Plugin{Name: "local/scanner", Version: "local", BinaryPath: "scanner"}
	dest := filepath.Join(store, entry.BinaryPath)
	if err := os.WriteFile(dest, []byte("previous"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store, "plugins.json")
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := installStoreBinary(t.Context(), store, entry, []byte("replacement")); err == nil {
		t.Fatal("expected the install to stop on an unreadable manifest")
	}
	assertBinaryContents(t, dest, "previous")
	assertBinaryContents(t, path, "{broken")
	assertNoBinaryBackup(t, dest)
}

func assertBinaryContents(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Errorf("%s = %q, want %q (%v)", path, got, want, err)
	}
}

func assertNoBinaryBackup(t *testing.T, dest string) {
	t.Helper()
	backups, err := filepath.Glob(filepath.Join(filepath.Dir(dest), ".install-backup-*"))
	if err != nil || len(backups) != 0 {
		t.Errorf("temporary backups left after installation: %v (%v)", backups, err)
	}
}
