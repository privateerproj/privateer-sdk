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

// A result linked to /dev/null stays a link, so the results stay discarded.
func TestReplaceFileAtomic_KeepsASymlinkToTheNullDevice(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "result.json")
	if err := os.Symlink(os.DevNull, dest); err != nil {
		t.Fatal(err)
	}
	if err := ReplaceFileAtomic(dest, []byte("data"), 0o640); err != nil {
		t.Fatalf("ReplaceFileAtomic: %v", err)
	}
	got, err := os.Readlink(dest)
	if err != nil {
		t.Fatalf("result is no longer a symlink: %v", err)
	}
	if got != os.DevNull {
		t.Fatalf("symlink points to %q, want %q", got, os.DevNull)
	}
}

// A symlink to a file elsewhere is written through: the link stays and its
// target gets the data.
func TestReplaceFileAtomic_WritesThroughASymlink(t *testing.T) {
	target := filepath.Join(t.TempDir(), "elsewhere.json")
	if err := os.WriteFile(target, []byte("old content"), 0o640); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "result.json")
	if err := os.Symlink(target, dest); err != nil {
		t.Fatal(err)
	}
	if err := ReplaceFileAtomic(dest, []byte("new"), 0o640); err != nil {
		t.Fatalf("ReplaceFileAtomic: %v", err)
	}
	if info, err := os.Lstat(dest); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("result is no longer a symlink (err %v)", err)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "new" {
		t.Fatalf("symlink target holds %q, want %q", data, "new")
	}
}

// A writable file in a directory that refuses new files is rewritten in place.
func TestReplaceFileAtomic_RewritesAWritableFileInADirectoryThatRefusesNewFiles(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	dest := filepath.Join(dir, "result.json")
	if err := os.WriteFile(dest, []byte("old content"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	if err := ReplaceFileAtomic(dest, []byte("new"), 0o640); err != nil {
		t.Fatalf("ReplaceFileAtomic: %v", err)
	}
	data, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "new" {
		t.Fatalf("result holds %q, want %q", data, "new")
	}
}

// A new file in a directory that refuses new files is still an error: there is
// nothing to rewrite in place.
func TestReplaceFileAtomic_NewFileInADirectoryThatRefusesNewFilesFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	if err := ReplaceFileAtomic(filepath.Join(dir, "result.json"), []byte("new"), 0o640); err == nil {
		t.Fatal("ReplaceFileAtomic succeeded in a directory that refuses new files")
	}
}

// WriteFileAtomic stays strictly atomic: it replaces a symlink rather than
// writing through it, so a plugin binary or manifest is never written in place.
func TestWriteFileAtomic_ReplacesASymlink(t *testing.T) {
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "binary")
	if err := os.Symlink(target, dest); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileAtomic(dest, []byte("new"), 0o700); err != nil {
		t.Fatalf("WriteFileAtomic: %v", err)
	}
	if info, err := os.Lstat(dest); err != nil || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("WriteFileAtomic wrote through the symlink (err %v)", err)
	}
	if data, _ := os.ReadFile(target); string(data) != "old" {
		t.Fatalf("symlink target changed to %q", data)
	}
}
