package install

import (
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
	"github.com/privateerproj/privateer-sdk/utils"
)

// ErrUnsignedLocalInstall is returned by Local when require-signed-plugins is
// enabled: a local binary carries no signature to verify, so it can never
// satisfy the policy.
var ErrUnsignedLocalInstall = errors.New("refusing to install a local plugin binary: require-signed-plugins is enabled and local binaries are not signed; publish the plugin to grc.store (or your internal mirror) and install it by coordinate")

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
	destDir := filepath.Join(binDirPath, "local")

	err = os.MkdirAll(destDir, 0o755)
	if err != nil {
		return fmt.Errorf("creating local plugin directory: %w", err)
	}

	fileName := localFileName(runtime.GOOS, binaryName)
	digest, err := moveFileWithCrashProtection(binaryPath, destDir, fileName)
	if err != nil {
		return err
	}

	err = saveManifestInMem(binDirPath, binaryName, fileName, digest)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(w, "Installed local plugin %s as local/%s\n", binaryName, binaryName)

	declared, err := ReadDeclaredCatalogs(ctx, filepath.Join(destDir, fileName))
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

	binaryName := filepath.Base(binaryPath)
	if !validNameSegmentRegex.MatchString(binaryName) {
		return "", fmt.Errorf("invalid binary name %q", binaryName)
	}
	return binaryName, err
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

// Read file and then write it to the new location with atomic write
// (temp + rename) so a crash mid-copy can't leave a partial binary
// that would be detected as if it were a complete plugin. It returns the
// digest of the bytes written, recorded so `pvtr run` can detect later tampering.
func moveFileWithCrashProtection(binaryPath, destDir, binaryName string) (string, error) {
	src, err := os.ReadFile(binaryPath)
	if err != nil {
		return "", fmt.Errorf("reading %s: %w", binaryPath, err)
	}

	destPath := filepath.Join(destDir, binaryName)
	err = utils.WriteFileAtomic(destPath, src, 0o755)
	if err != nil {
		return "", fmt.Errorf("writing %s: %w", destPath, err)
	}
	return manifest.DigestBytes(src), nil
}

func saveManifestInMem(binDirPath, binaryName, fileName, digest string) error {
	manifestBinaryPath := filepath.Join("local", fileName)
	if err := manifest.Update(binDirPath, func(m *manifest.Manifest) error {
		// On Windows my-plugin and my-plugin.exe are the same file. Drop the
		// other name, since its digest is for the binary just replaced.
		for _, p := range m.Plugins {
			if p.BinaryPath == manifestBinaryPath {
				m.RemoveVersion(p.Name, p.Version)
			}
		}
		m.Add(manifest.Plugin{
			Name:         "local/" + binaryName,
			Version:      "local",
			BinaryPath:   manifestBinaryPath,
			BinaryDigest: digest,
		})
		return nil
	}); err != nil {
		return fmt.Errorf("saving plugin manifest: %w", err)
	}
	return nil
}
