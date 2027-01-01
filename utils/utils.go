// Package utils provides general utility methods.
// The '*Ptr' functions were borrowed/inspired by the kubernetes go-client.
package utils

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// DirPermissions is the default permission mode for directories created by the SDK.
// 0750 = owner: rwx, group: r-x, others: --- (no access).
const DirPermissions os.FileMode = 0750

// BoolPtr returns a pointer to a bool.
func BoolPtr(b bool) *bool {
	return &b
}

// StringPtr returns a pointer to the passed string.
func StringPtr(s string) *string {
	return &s
}

// Int64Ptr returns a pointer to an int64.
func Int64Ptr(i int64) *int64 {
	return &i
}

// JSON marshals a struct into JSON with indentation.
func JSON(data interface{}) []byte {
	j, _ := json.MarshalIndent(data, "", "  ")
	return []byte(j)
}

// FindString searches a []string for a specific value.
// If found, returns the index of first occurrence, and true. If not found, returns -1 and false.
func FindString(slice []string, val string) (int, bool) {
	for i, item := range slice {
		if item == val {
			return i, true
		}
	}
	return -1, false
}

// CallerName retrieves the name of the function prior to the location it is called.
// If using CallerName(0), the current function's name will be returned.
// If using CallerName(1), the current function's parent name will be returned.
// If using CallerName(2), the current function's parent's parent name will be returned.
func CallerName(up int) string {
	s := strings.Split(CallerPath(up+1), ".") // split full caller path
	return s[len(s)-1]                        // select last element from caller path
}

// CallerPath checks the goroutine's stack of function invocation and returns the following:
// For up=0, return full caller path for caller function.
// For up=1, returns full caller path for caller of caller.
func CallerPath(up int) string {
	f := make([]uintptr, 1)
	runtime.Callers(up+2, f)                  // add full caller path to empty object
	return runtime.FuncForPC(f[0] - 1).Name() // get full caller path in string form
}

// CallerFileLine returns file name and line of invoker.
// Similar to CallerName(1), but with file and line returned.
func CallerFileLine() (string, int) {
	_, file, line, _ := runtime.Caller(2)
	return file, line
}

// ReformatError prefixes the error string ready for logging and/or output.
// With no arguments the message is used as-is, so a literal % in it is kept.
func ReformatError(e string, v ...interface{}) error {
	if len(v) == 0 {
		return errors.New("[ERROR] " + e)
	}
	var b strings.Builder
	b.WriteString("[ERROR] ")
	b.WriteString(e)

	return fmt.Errorf(b.String(), v...)
}

// ReplaceBytesValue replaces a substring with a new value for a given string in bytes.
func ReplaceBytesValue(b []byte, old string, new string) []byte {
	newString := strings.ReplaceAll(string(b), old, new)
	return []byte(newString)
}

// ReplaceBytesMultipleValues replaces multiple substrings with a new value for a given string in bytes.
func ReplaceBytesMultipleValues(b []byte, replacer *strings.Replacer) []byte {
	newString := replacer.Replace(string(b))
	return []byte(newString)
}

// SafeFileName returns name as a single path element, for building a file or
// directory name from a name the user chose, such as a target. Path separators
// become "_", so "owner/repo" names one directory, not two, and no name can
// lead out of the directory it is joined to. A name that is empty, "." or ".."
// is replaced by "_" for the same reason. Every other character is kept, so a
// name that already was one element, spaces and all, keeps its name.
func SafeFileName(name string) string {
	name = strings.NewReplacer("/", "_", `\`, "_", "\x00", "_").Replace(name)
	switch name {
	case "", ".", "..":
		return "_"
	}
	return name
}

// WriteAllowed determines whether a given filepath can be written to.
func WriteAllowed(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0644)
	if os.IsPermission(err) {
		return ReformatError("Permissions prevent this from writing to file: %s", path)
	} else if err != nil {
		return ReformatError("Could not create or write to file: %s. Error: %s", path, err)
	}
	if err := f.Close(); err != nil {
		return ReformatError("Could not close file: %s. Error: %s", path, err)
	}
	return nil
}

// GetExecutableName returns name of executable without file extension.
func GetExecutableName() string {
	execAbsPath, err := os.Executable()
	if err != nil {
		log.Fatalf("[ERROR] Critical error occurred while getting executable name")
	}

	execName := filepath.Base(execAbsPath)

	// Remove extension if it exists
	if ext := filepath.Ext(execName); ext != "" {
		execName = strings.TrimSuffix(execName, ext)
	}

	return execName
}

// StringSliceContains checks if a string value exists in a string slice.
func StringSliceContains(arr []string, val string) bool {
	for _, a := range arr {
		if a == val {
			return true
		}
	}
	return false
}

// WriteFileAtomic writes data to path via a same-directory temp file + rename
// so a crash mid-write can never leave a partial file at path. The temp file
// is removed on rename failure. This is the right tool for any file that must
// be exec-safe or digest-stable (plugin binaries, manifests).
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	return writeFileAtomic(path, data, perm, true)
}

// ReplaceFileAtomic replaces path with data the way WriteFileAtomic does, but
// leaves the file's mode where a plain write would: a file that already exists
// keeps its mode, so a tighter one someone set is not loosened, and a new file
// gets perm less the process umask, as os.OpenFile would give it. Use it for
// files that are not executables or digest-stable, such as a run's results.
// Replacing a file swaps its inode, so an ACL or owner set on the earlier file
// is not carried over; only the permission bits are.
//
// Two setups cannot take a rename, and there it writes in place, as
// os.OpenFile with O_TRUNC would: a path that is a symlink, so the link is kept
// and the data goes where it points (a result linked to /dev/null stays
// discarded), and a file that exists in a directory that refuses new files, so
// a result someone made writable there can still be rewritten. In both cases a
// crash mid-write can leave a partial file, as it could before.
func ReplaceFileAtomic(path string, data []byte, perm os.FileMode) error {
	return writeFileAtomic(path, data, perm, false)
}

// writeFileAtomic is the shared body. With exact, the file gets perm whatever
// the umask; without, it keeps an existing file's mode and otherwise gets perm
// under the umask.
func writeFileAtomic(path string, data []byte, perm os.FileMode, exact bool) error {
	dir, base := filepath.Split(path)
	if dir == "" {
		dir = "."
	}
	// A randomized temp name (not a fixed "path.tmp") avoids both reusing a
	// stale temp file's permissions and racing a concurrent writer.
	// A symlink would be replaced by a regular file; write through it instead.
	if !exact {
		if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return writeInPlace(path, data, perm)
		}
	}
	var f *os.File
	var err error
	setMode := exact
	if exact {
		f, err = os.CreateTemp(dir, base+".tmp-*")
	} else if info, statErr := os.Stat(path); statErr == nil {
		f, err = os.CreateTemp(dir, base+".tmp-*")
		perm, setMode = info.Mode().Perm(), true
	} else {
		f, err = createTempMode(dir, base+".tmp-", perm)
	}
	if err != nil {
		// The directory refuses new files, but the file may still be writable.
		if !exact && setMode && errors.Is(err, fs.ErrPermission) {
			return writeInPlace(path, data, perm)
		}
		return fmt.Errorf("creating temp file in %s: %w", dir, err)
	}
	tmp := f.Name()
	cleanup := func() {
		_ = f.Close()
		_ = os.Remove(tmp)
	}
	// CreateTemp makes the file 0600; set the mode explicitly (chmod is not
	// subject to umask) so an exec bit survives the rename.
	if setMode {
		if err := f.Chmod(perm); err != nil {
			cleanup()
			return fmt.Errorf("setting permissions on %s: %w", tmp, err)
		}
	}
	if _, err := f.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("writing %s: %w", tmp, err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("closing %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("renaming %s to %s: %w", tmp, path, err)
	}
	return nil
}

// writeInPlace truncates and writes path the way the results writer did
// before writes became atomic. It follows a symlink and creates a missing file
// with perm less the umask.
func writeInPlace(path string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return fmt.Errorf("opening %s: %w", path, err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("closing %s: %w", path, err)
	}
	return nil
}

// createTempMode creates a new file in dir with a name that starts with prefix
// and a random suffix, with mode perm less the umask, like os.OpenFile.
// os.CreateTemp cannot do this: it always uses 0600.
func createTempMode(dir, prefix string, perm os.FileMode) (*os.File, error) {
	for range 100 {
		name := filepath.Join(dir, prefix+strconv.FormatUint(rand.Uint64(), 36))
		f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, perm)
		if !errors.Is(err, os.ErrExist) {
			return f, err
		}
	}
	return nil, fmt.Errorf("no unused temporary name in %s", dir)
}
