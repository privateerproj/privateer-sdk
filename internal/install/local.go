package install

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/internal/catalog"
	"github.com/privateerproj/privateer-sdk/internal/manifest"
	"github.com/privateerproj/privateer-sdk/internal/oci"
	"github.com/privateerproj/privateer-sdk/pluginkit"
)

// ErrUnsignedLocalInstall is returned by Local when require-signed-plugins is
// enabled: a local binary carries no signature to verify, so it can never
// satisfy the policy.
var ErrUnsignedLocalInstall = errors.New("refusing to install a local plugin binary: require-signed-plugins is enabled and local binaries are not signed; publish the plugin to grc.store (or your internal mirror) and install it by coordinate")

// maxLocalBinaryBytes caps the local plugin binary Local will read into memory,
// matching the remote pull path's oci.MaxBinaryBytes. Tests lower it to
// exercise the limit without allocating 500 MiB.
var maxLocalBinaryBytes = oci.MaxBinaryBytes

// Local installs a plugin from a local binary path: it copies the binary into
// the SDK's binaries dir (atomically), registers it in the manifest as
// local/<name> at version "local", then caches the grc.store catalogs it
// declares. A local binary has no signed config to read those from, so it is
// asked directly via its publish-manifest subcommand (--catalogs-only, so a
// plugin with no Publisher yet still gets its catalogs) — it is the user's own
// build, the same trust `pvtr publish` extends. Progress is written to w; the
// caller owns flushing w.
func Local(ctx context.Context, w io.Writer, binaryPath string) error {
	if err := EnsureConfigLoaded(); err != nil {
		return err
	}
	if config.RequireSignedPlugins() {
		return ErrUnsignedLocalInstall
	}
	binaryName, err := getSourceName(binaryPath)
	if err != nil {
		return err
	}

	binDirPath := config.GetBinariesPath()
	fileName := localFileName(runtime.GOOS, binaryName)
	data, err := readLocalBinary(binaryPath, maxLocalBinaryBytes)
	if err != nil {
		return err
	}
	entry := manifest.Plugin{
		Name:         "local/" + binaryName,
		Version:      "local",
		BinaryPath:   filepath.Join("local", fileName),
		BinaryDigest: manifest.DigestBytes(data),
	}
	if err := installStoreBinary(ctx, binDirPath, entry, data); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(w, "Installed local plugin %s as local/%s\n", binaryName, binaryName)

	declared, err := ReadDeclaredCatalogs(ctx, filepath.Join(binDirPath, entry.BinaryPath))
	if err != nil {
		// Any failure to ASK the plugin is non-fatal: it may predate the
		// publish-manifest command (older SDK, embeds its catalogs and needs
		// nothing cached), or it may have timed out, crashed, or printed
		// unparseable JSON. We cannot tell which, and the binary is installed and
		// usable either way, so report and move on rather than undoing the
		// install. Not knowing which catalogs a plugin wants is different from
		// knowing and being unable to get one: the catalog install below is not
		// best-effort, and a catalog the plugin names but the hub does not have
		// fails this command.
		_, _ = fmt.Fprintf(w, "Warning: could not read the plugin's catalogs (%v); skipping catalog install\n", err)
		return nil
	}
	coords := make([]pluginkit.CatalogCoordinate, 0, len(declared))
	for _, raw := range declared {
		c, err := pluginkit.ParseCatalogCoordinate(raw)
		if err != nil {
			return fmt.Errorf("plugin declares an invalid catalog: %w", err)
		}
		coords = append(coords, c)
	}
	return installDeclaredCatalogs(ctx, w, catalog.NewFetcher(w, oci.NewClient(), nil), binDirPath, coords)
}

// installDeclaredCatalogs caches the catalogs a local plugin declares and fails
// naming every one the hub does not have. These coordinates come only from
// AddCatalogs, so each one names a catalog that is meant to be on grc.store.
// Skipping a missing one would exit 0 here and fail every later `pvtr run`.
func installDeclaredCatalogs(ctx context.Context, w io.Writer, src catalog.Source, binDirPath string, coords []pluginkit.CatalogCoordinate) error {
	unpublished, err := catalog.Install(ctx, w, src, binDirPath, coords)
	if err != nil {
		return err
	}
	return errors.Join(unpublished...)
}

func getSourceName(binaryPath string) (string, error) {
	info, err := os.Stat(binaryPath)
	if err != nil {
		return "", fmt.Errorf("cannot access %s: %w", binaryPath, err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("%s is a directory, not a binary", binaryPath)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", binaryPath)
	}
	if info.Size() > maxLocalBinaryBytes {
		return "", fmt.Errorf("reading %s: binary exceeds maximum allowed size (%d bytes)", binaryPath, maxLocalBinaryBytes)
	}

	binaryName := filepath.Base(binaryPath)
	if !validNameSegmentRegex.MatchString(binaryName) {
		return "", fmt.Errorf("invalid binary name %q", binaryName)
	}
	return binaryName, err
}

// readLocalBinary opens binaryPath, re-checks on the open descriptor that it is
// a regular file within limit, and reads at most limit+1 bytes so a file that
// grows after stat fails explicitly instead of exhausting memory.
func readLocalBinary(binaryPath string, limit int64) ([]byte, error) {
	f, err := os.Open(binaryPath)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", binaryPath, err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", binaryPath, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", binaryPath)
	}
	if info.Size() > limit {
		return nil, fmt.Errorf("reading %s: binary exceeds maximum allowed size (%d bytes)", binaryPath, limit)
	}
	data, err := readBounded(f, info.Size(), limit)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", binaryPath, err)
	}
	return data, nil
}

// readBounded reads at most limit+1 bytes from r, preallocating from sizeHint
// (clamped to [0, limit]) so a normal read does not double its buffer the way
// io.ReadAll does. It returns an error if r produces more than limit bytes,
// catching a file that grows after stat.
func readBounded(r io.Reader, sizeHint, limit int64) ([]byte, error) {
	var buf bytes.Buffer
	if sizeHint > 0 {
		grow := min(sizeHint, limit)
		buf.Grow(int(grow) + bytes.MinRead)
	}
	if _, err := buf.ReadFrom(io.LimitReader(r, limit+1)); err != nil {
		return nil, err
	}
	if int64(buf.Len()) > limit {
		return nil, fmt.Errorf("binary exceeds maximum allowed size (%d bytes)", limit)
	}
	return buf.Bytes(), nil
}

// localFileName returns the file name a local plugin is installed under.
// On Windows os/exec does not run a file with no extension, which is what
// `go build -o my-plugin .` produces, so that file gets .exe. The plugin keeps
// the name it was given, as a grc.store install does.
func localFileName(goos, binaryName string) string {
	if goos == "windows" && filepath.Ext(binaryName) == "" {
		return binaryName + ".exe"
	}
	return binaryName
}
