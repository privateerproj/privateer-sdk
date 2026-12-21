package install

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/privateerproj/privateer-sdk/internal/manifest"
	"github.com/privateerproj/privateer-sdk/internal/verify"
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

func TestInstallStoreBinary_ConcurrentFirstInstallsAgreeOnOnePin(t *testing.T) {
	store := t.TempDir()
	const installs = 8
	const coord = "acme/scanner"

	var wg sync.WaitGroup
	start := make(chan struct{})
	entries := make([]manifest.Plugin, installs)
	results := make([]error, installs)

	for i := range installs {
		ver := fmt.Sprintf("%d.0.0", i+1)
		entries[i] = manifest.Plugin{
			Name:           coord,
			Version:        ver,
			BinaryPath:     filepath.Join(coord, ver, "scanner"),
			Coordinate:     coord,
			SignerIdentity: fmt.Sprintf("signer-%d", i),
			BinaryDigest:   manifest.DigestBytes([]byte("bin-" + ver)),
		}
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			results[idx] = installStoreBinary(t.Context(), store, entries[idx], []byte("bin-"+entries[idx].Version))
		}(i)
	}
	close(start)
	wg.Wait()

	m, err := manifest.Load(store)
	if err != nil {
		t.Fatalf("manifest.Load: %v", err)
	}
	installed := m.FromCoordinate(coord)
	if len(installed) != 1 {
		t.Fatalf("expected exactly 1 installed entry for %s, got %d: %+v", coord, len(installed), installed)
	}
	pinned := installed[0].SignerIdentity

	for i, res := range results {
		dest := filepath.Join(store, entries[i].BinaryPath)
		if entries[i].SignerIdentity == pinned {
			if res != nil {
				t.Errorf("pinned signer %s install failed: %v", pinned, res)
			}
			assertBinaryContents(t, dest, "bin-"+entries[i].Version)
			continue
		}
		if !errors.Is(res, verify.ErrIdentityMismatch) {
			t.Errorf("conflicting signer %s: err = %v, want verify.ErrIdentityMismatch", entries[i].SignerIdentity, res)
		}
		if _, statErr := os.Stat(dest); !os.IsNotExist(statErr) {
			t.Errorf("refused install wrote binary at %s (stat err=%v)", dest, statErr)
		}
	}
}

func TestInstallStoreBinary_SameSignerAllowedDifferentSignerRejected(t *testing.T) {
	store := t.TempDir()
	const coord = "acme/scanner"

	v1 := manifest.Plugin{
		Name:           coord,
		Version:        "1.0.0",
		BinaryPath:     filepath.Join(coord, "1.0.0", "scanner"),
		Coordinate:     coord,
		SignerIdentity: "signer-a",
		BinaryDigest:   manifest.DigestBytes([]byte("v1")),
	}
	v2 := manifest.Plugin{
		Name:           coord,
		Version:        "2.0.0",
		BinaryPath:     filepath.Join(coord, "2.0.0", "scanner"),
		Coordinate:     coord,
		SignerIdentity: "signer-a",
		BinaryDigest:   manifest.DigestBytes([]byte("v2")),
	}
	v3 := manifest.Plugin{
		Name:           coord,
		Version:        "3.0.0",
		BinaryPath:     filepath.Join(coord, "3.0.0", "scanner"),
		Coordinate:     coord,
		SignerIdentity: "signer-b",
		BinaryDigest:   manifest.DigestBytes([]byte("v3")),
	}

	if err := installStoreBinary(t.Context(), store, v1, []byte("v1")); err != nil {
		t.Fatalf("v1 install failed: %v", err)
	}
	if err := installStoreBinary(t.Context(), store, v2, []byte("v2")); err != nil {
		t.Fatalf("v2 install with same signer failed: %v", err)
	}
	err := installStoreBinary(t.Context(), store, v3, []byte("v3"))
	if !errors.Is(err, verify.ErrIdentityMismatch) {
		t.Fatalf("v3 install with different signer: err = %v, want verify.ErrIdentityMismatch", err)
	}
	if _, statErr := os.Stat(filepath.Join(store, v3.BinaryPath)); !os.IsNotExist(statErr) {
		t.Errorf("refused v3 install wrote binary (stat err=%v)", statErr)
	}
	m, loadErr := manifest.Load(store)
	if loadErr != nil {
		t.Fatalf("manifest.Load: %v", loadErr)
	}
	if got := len(m.FromCoordinate(coord)); got != 2 {
		t.Errorf("manifest has %d entries for %s, want 2", got, coord)
	}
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
