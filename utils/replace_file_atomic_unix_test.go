//go:build unix

package utils

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// A file that exists keeps its mode when it is replaced: a tighter one set on
// purpose is not loosened to the 0640 the writer asks for.
func TestReplaceFileAtomic_KeepsTheModeOfTheFileItReplaces(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "results.yaml")
	if err := os.WriteFile(dest, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dest, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := ReplaceFileAtomic(dest, []byte("new"), 0o640); err != nil {
		t.Fatal(err)
	}

	if got, err := os.ReadFile(dest); err != nil || string(got) != "new" {
		t.Fatalf("content = %q, %v; want the new content", got, err)
	}
	if mode := statMode(t, dest); mode != 0o600 {
		t.Errorf("mode = %v, want the 0600 the earlier file had", mode)
	}
}

// A new file gets the requested mode less the umask, as os.OpenFile would
// give it, so a user's umask 077 still yields 0600.
func TestReplaceFileAtomic_NewFileHonoursTheUmask(t *testing.T) {
	old := syscall.Umask(0o077)
	t.Cleanup(func() { syscall.Umask(old) })
	dest := filepath.Join(t.TempDir(), "results.yaml")

	if err := ReplaceFileAtomic(dest, []byte("data"), 0o640); err != nil {
		t.Fatal(err)
	}
	if mode := statMode(t, dest); mode != 0o600 {
		t.Errorf("mode = %v, want 0600 (0640 under umask 077)", mode)
	}

	syscall.Umask(0o022)
	other := filepath.Join(t.TempDir(), "results.yaml")
	if err := ReplaceFileAtomic(other, []byte("data"), 0o640); err != nil {
		t.Fatal(err)
	}
	if mode := statMode(t, other); mode != 0o640 {
		t.Errorf("mode = %v, want 0640 under umask 022", mode)
	}
}

// WriteFileAtomic is for files whose mode must be exact (an executable's exec
// bit), so it still ignores the umask.
func TestWriteFileAtomic_StillSetsTheExactMode(t *testing.T) {
	old := syscall.Umask(0o077)
	t.Cleanup(func() { syscall.Umask(old) })
	dest := filepath.Join(t.TempDir(), "plugin")

	if err := WriteFileAtomic(dest, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if mode := statMode(t, dest); mode != 0o755 {
		t.Errorf("mode = %v, want 0755", mode)
	}
}

func statMode(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}
