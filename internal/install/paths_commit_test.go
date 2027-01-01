package install

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// getSourceName is what `pvtr install --local` calls the plugin: the base name
// of the binary, which becomes part of a path under the store, so it must be
// one that is safe there.
func TestGetSourceName(t *testing.T) {
	dir := t.TempDir()
	write := func(name string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}

	if got, err := getSourceName(write("my-plugin")); err != nil || got != "my-plugin" {
		t.Errorf("getSourceName = %q, %v; want my-plugin", got, err)
	}
	if got, err := getSourceName(write("scanner_v1.2.exe")); err != nil || got != "scanner_v1.2.exe" {
		t.Errorf("getSourceName = %q, %v; want scanner_v1.2.exe", got, err)
	}

	for name, path := range map[string]string{
		"a path that does not exist":    filepath.Join(dir, "absent"),
		"a directory":                   dir,
		"a name with a space":           write("my plugin"),
		"a name that starts with a dot": write(".hidden"),
	} {
		if got, err := getSourceName(path); err == nil {
			t.Errorf("%s: getSourceName = %q, want an error", name, got)
		}
	}
	if _, err := getSourceName(dir); err == nil || !strings.Contains(err.Error(), "is a directory, not a binary") {
		t.Errorf("a directory: error %v does not say so", err)
	}
	if _, err := getSourceName(write("bad name")); err == nil || !strings.Contains(err.Error(), `invalid binary name "bad name"`) {
		t.Errorf("a bad name: error %v does not name it", err)
	}
}

// The binaries directory may not exist yet, which means there is nothing in it
// to change; anything else that stops it being opened is an error.
func TestOpenBinariesDir(t *testing.T) {
	root, err := openBinariesDir(filepath.Join(t.TempDir(), "absent"))
	if root != nil || err != nil {
		t.Fatalf("openBinariesDir of a missing directory = %v, %v; want nil, nil", root, err)
	}

	dir := t.TempDir()
	root, err = openBinariesDir(dir)
	if err != nil || root == nil {
		t.Fatalf("openBinariesDir of a directory = %v, %v", root, err)
	}
	_ = root.Close()

	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if root, err := openBinariesDir(file); err == nil || !strings.Contains(err.Error(), "opening binaries directory") {
		t.Errorf("openBinariesDir of a file = %v, %v; want an error", root, err)
	}
}

// The backup of a binary is a copy that keeps its permissions, and it refuses
// to overwrite a file that is already there.
func TestCopyBinaryBackup(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.WriteFile(src, []byte("binary bytes"), 0o755); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "dst")

	if err := copyBinaryBackup(src, dst, 0o750); err != nil {
		t.Fatalf("copyBinaryBackup: %v", err)
	}
	assertBinaryContents(t, dst, "binary bytes")
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(dst); err != nil || info.Mode().Perm() != 0o750 {
			t.Errorf("backup permissions = %v, %v; want 0750", info, err)
		}
	}

	if err := copyBinaryBackup(src, dst, 0o750); !errors.Is(err, fs.ErrExist) {
		t.Errorf("copying over an existing backup = %v, want it refused", err)
	}
	if err := copyBinaryBackup(filepath.Join(dir, "absent"), filepath.Join(dir, "other"), 0o750); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("copying a missing source = %v, want ErrNotExist", err)
	}
}

// A destination that is neither a file nor a link, such as a directory, cannot
// be backed up and then replaced, so the install is refused and nothing is left
// behind.
func TestCommitBinary_RefusesADirectoryAtTheDestination(t *testing.T) {
	store := t.TempDir()
	const rel = "scanner"
	dest := filepath.Join(store, rel)
	if err := os.Mkdir(dest, 0o755); err != nil {
		t.Fatal(err)
	}

	err := commitBinary(store, rel, []byte("new"), func() error {
		t.Error("the manifest was saved for an install that was refused")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "backing up plugin binary") || !strings.Contains(err.Error(), "not a regular file or symlink") {
		t.Fatalf("commitBinary = %v, want the destination refused", err)
	}
	if info, statErr := os.Stat(dest); statErr != nil || !info.IsDir() {
		t.Errorf("the directory at the destination changed: %v, %v", info, statErr)
	}
	assertNoBinaryBackup(t, dest)
}
