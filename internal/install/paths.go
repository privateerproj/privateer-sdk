package install

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// pathInBinariesDir checks that p, a path relative to binDir taken from the
// manifest or a verified plugin config, names something inside binDir, and
// returns it cleaned. It refuses an absolute path, one that climbs out with
// "..", and binDir itself. Install uses it before writing a binary and
// uninstall before deleting one, so both agree on what "inside" means.
//
// The check is lexical: it cannot see a symlink inside binDir that points
// elsewhere. Code that changes files at the path must also go through an
// os.Root opened on binDir (see openBinariesDir), which refuses to follow a
// link out of it.
func pathInBinariesDir(binDir, p string) (string, error) {
	if filepath.IsAbs(p) {
		return "", fmt.Errorf("binary path %q is absolute; expected a path inside %s", p, binDir)
	}
	clean := filepath.Clean(p)
	if clean == "." || !filepath.IsLocal(clean) {
		return "", fmt.Errorf("binary path %q escapes %s", p, binDir)
	}
	return clean, nil
}

// openBinariesDir opens binDir as an os.Root, so that every file operation
// through it stays inside binDir even when a path crosses a symlink. It
// returns nil and no error when binDir does not exist: there is nothing in it
// to change.
func openBinariesDir(binDir string) (*os.Root, error) {
	root, err := os.OpenRoot(binDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("opening binaries directory: %w", err)
	}
	return root, nil
}
