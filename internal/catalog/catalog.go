// Package catalog fetches Gemara control catalogs from grc.store, verifies
// them, and caches them where plugins read them at run time. `pvtr install`
// uses it to install the catalogs a plugin declares; `pvtr publish` uses it to
// read each declared catalog while building the plugin's evaluates linkage.
package catalog

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/internal/oci"
	"github.com/privateerproj/privateer-sdk/internal/verify"
	"github.com/privateerproj/privateer-sdk/pluginkit"
	"github.com/privateerproj/privateer-sdk/utils"
)

// Source fetches and verifies one catalog, returning it with Catalog parsed.
// *Fetcher is the real one; tests supply a stub, so install and publish can run
// without a hub or a signature.
type Source interface {
	Fetch(ctx context.Context, c pluginkit.CatalogCoordinate) (*verify.VerifiedCatalog, error)
}

// Fetcher pulls catalogs from the hub's registry and verifies them. One
// Fetcher serves a whole run, so the sigstore trust root is parsed once however
// many catalogs a plugin declares.
type Fetcher struct {
	w           io.Writer
	hub         *oci.Client
	verifier    *verify.Verifier
	binariesDir string

	// pull and verifyCatalog default to the real registry pull and sigstore
	// verification. Tests replace them so the pin logic in Fetch, including
	// the identity-mismatch branch, runs without a registry or a signature.
	pull          func(ctx context.Context, repository, tag string, opts oci.PullOptions) (*oci.FetchedIndex, error)
	verifyCatalog func(ctx context.Context, fetched *oci.FetchedIndex, policy verify.IdentityPolicy) (*verify.VerifiedCatalog, error)
}

// NewFetcher returns a Fetcher that writes warnings to w. Pass the verifier the
// caller already built, if any; with nil, one is built on the first catalog
// that reaches verification.
func NewFetcher(w io.Writer, hub *oci.Client, verifier *verify.Verifier) *Fetcher {
	f := &Fetcher{w: w, hub: hub, verifier: verifier, pull: oci.PullManifest}
	f.verifyCatalog = f.sigstoreVerify
	return f
}

// sigstoreVerify is the real verifyCatalog: it builds the verifier on first
// use, so a lookup that ends at the hub never parses the trust root.
func (f *Fetcher) sigstoreVerify(ctx context.Context, fetched *oci.FetchedIndex, policy verify.IdentityPolicy) (*verify.VerifiedCatalog, error) {
	if f.verifier == nil {
		var err error
		if f.verifier, err = verify.NewVerifier(); err != nil {
			return nil, fmt.Errorf("initializing verifier: %w", err)
		}
	}
	return f.verifier.Catalog(ctx, fetched, policy)
}

// WithBinariesDir overrides the binaries directory used for local catalog pinning.
func (f *Fetcher) WithBinariesDir(dir string) *Fetcher {
	f.binariesDir = dir
	return f
}

func (f *Fetcher) binariesPath() string {
	if f.binariesDir != "" {
		return f.binariesDir
	}
	return config.GetBinariesPath()
}

// pinnedIdentity picks the identity Fetch enforces for c: the local pin if
// there is one, else the hub's declared identity (else open TOFU). A pin file
// that exists but cannot be read is an error, never "no pin".
func (f *Fetcher) pinnedIdentity(c pluginkit.CatalogCoordinate, hubIdentity string) (pin, warn string, err error) {
	pinPath := pluginkit.CatalogPinPath(f.binariesPath(), c)
	localPin, err := readCatalogPin(pinPath)
	if err != nil {
		return "", "", err
	}
	pin, warn = verify.PinnedIdentityFor(localPin, hubIdentity, rotateHint(pinPath))
	return pin, warn, nil
}

// rotateHint tells the user how to accept a new signer after a legitimate
// rotation. The pin is per catalog (<ns>/<id>), not per version, so deleting
// cached YAMLs is not enough: the .signer file itself must go.
func rotateHint(pinPath string) string {
	return fmt.Sprintf("if the publisher legitimately rotated its signer, delete %s and reinstall to pin the new identity", pinPath)
}

// Fetch pulls <namespace>/<id>:<version> from the hub's registry and verifies
// it end-to-end: keyless signature against the pinned trust root, signer
// identity against the local pin (the hub's declared identity only seeds the
// first pin), and the manifest digest against the hub's record. It fails
// closed; a catalog the hub does not know is ErrCatalogNotFound.
//
// Fetch only enforces the pin; it never writes one. Install records the pin
// after caching the catalog, so `pvtr publish`, which also reads catalogs
// through Fetch, leaves no pin files behind.
func (f *Fetcher) Fetch(ctx context.Context, c pluginkit.CatalogCoordinate) (*verify.VerifiedCatalog, error) {
	// The version is the whole of a coordinate's meaning here: it picks the OCI
	// tag to pull and the cache file to write. Rejecting an empty one at this
	// single choke point means no path can quietly resolve "whatever is latest
	// today" into the cache a plugin pinned to an exact version will read.
	if c.Version == "" {
		return nil, fmt.Errorf("catalog %s has no version; name it as <namespace>/<id>@<version>", c.Repository())
	}

	detail, err := f.hub.GetCatalogDetails(ctx, c.Namespace, c.ID)
	if err != nil {
		return nil, err
	}
	release, err := detail.Release(c.Version)
	if err != nil {
		return nil, err
	}

	host, plainHTTP, err := f.hub.Registry(ctx)
	if err != nil {
		return nil, err
	}
	fetched, err := f.pull(ctx, c.Repository(), release.Version, oci.PullOptions{RegistryHost: host, PlainHTTP: plainHTTP})
	if err != nil {
		return nil, fmt.Errorf("pulling catalog: %w", err)
	}
	if err := checkHubDigest(f.w, c, release.ManifestDigest, fetched.IndexDescriptor.Digest.String()); err != nil {
		return nil, err
	}

	pin, warn, err := f.pinnedIdentity(c, detail.SignerIdentity)
	if err != nil {
		return nil, err
	}
	if warn != "" {
		_, _ = fmt.Fprintf(f.w, "Warning: %s\n", warn)
	}

	verified, err := f.verifyCatalog(ctx, fetched, verify.IdentityPolicy{PinnedIdentity: pin})
	if errors.Is(err, verify.ErrIdentityMismatch) {
		return nil, fmt.Errorf("verifying %s: %w; %s", c, err, rotateHint(pluginkit.CatalogPinPath(f.binariesPath(), c)))
	}
	if err != nil {
		return nil, fmt.Errorf("verifying %s: %w", c, err)
	}
	return verified, nil
}

// checkHubDigest cross-checks the manifest digest the registry served against
// the one the hub recorded at ingest. A missing hub digest is reported on w
// rather than skipped silently: the plugin path says so out loud, and the same
// hub state must not read as "verified" on one path and "verified plus
// digest-checked" on the other.
func checkHubDigest(w io.Writer, c pluginkit.CatalogCoordinate, hubDigest, registryDigest string) error {
	if hubDigest == "" {
		_, _ = fmt.Fprintf(w, "Warning: hub recorded no manifest digest for %s; skipping registry-divergence cross-check\n", c)
		return nil
	}
	if registryDigest != hubDigest {
		return fmt.Errorf("registry diverged from hub for %s: registry manifest digest %s != hub-recorded %q — refusing to use it",
			c, registryDigest, hubDigest)
	}
	return nil
}

// Install caches every coordinate under binariesDir (see
// pluginkit.CatalogCachePath), fetching and verifying the ones not already
// there; a published version is immutable, so a cached file is never
// re-fetched. A catalog src reports as not published is collected into
// unpublished (each error wraps oci.ErrCatalogNotFound and carries the hub's
// detail) while the rest are cached; what a missing catalog means is the
// caller's call. Any other failure aborts. Progress is written to w.
func Install(ctx context.Context, w io.Writer, src Source, binariesDir string, coords []pluginkit.CatalogCoordinate) (unpublished []error, err error) {
	if f, ok := src.(*Fetcher); ok && f.binariesDir == "" {
		f.binariesDir = binariesDir
	}
	for _, c := range coords {
		path := pluginkit.CatalogCachePath(binariesDir, c)
		if _, err := os.Stat(path); err == nil {
			continue
		}
		verified, err := src.Fetch(ctx, c)
		if errors.Is(err, oci.ErrCatalogNotFound) {
			// The hub's 404 names no version, so say which coordinate was asked for.
			unpublished = append(unpublished, fmt.Errorf("%s: %w", c, err))
			continue
		}
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, fmt.Errorf("creating catalog cache dir: %w", err)
		}
		// Write the digest sidecar before the YAML so a crash mid-install cannot
		// leave a cached catalog on disk without its recorded digest. Remove the
		// sidecar if writing the YAML fails so no orphan .sha256 is left behind.
		digestPath := pluginkit.CatalogDigestPath(binariesDir, c)
		if err := writeCatalogDigest(digestPath, verified.YAML); err != nil {
			return nil, fmt.Errorf("saving catalog digest for %s: %w", c, err)
		}
		if err := utils.WriteFileAtomic(path, verified.YAML, 0o644); err != nil {
			_ = os.Remove(digestPath)
			return nil, fmt.Errorf("writing catalog %s: %w", c, err)
		}
		// Pin on first install: Fetch enforced any existing pin, so only write
		// when there is none. A failure here is fatal, like Fetch's errors.
		pinPath := pluginkit.CatalogPinPath(binariesDir, c)
		localPin, err := readCatalogPin(pinPath)
		if err != nil {
			return nil, err
		}
		if localPin == "" {
			if err := writeCatalogPin(pinPath, verified.SignerIdentity); err != nil {
				return nil, fmt.Errorf("saving catalog signer pin for %s: %w", c, err)
			}
		}
		_, _ = fmt.Fprintf(w, "Installed catalog %s (signed by %s)\n", c, verified.SignerIdentity)
	}
	return unpublished, nil
}

// readCatalogPin returns the pinned signer identity at path. Only a missing
// file means "no pin" (""). Any other read error, such as a permission error
// or a directory at the path, and an empty pin file are returned as errors,
// so they fail closed instead of silently falling back to trusting the hub.
func readCatalogPin(path string) (string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("reading catalog signer pin %s: %w", path, err)
	}
	pin := strings.TrimSpace(string(data))
	if pin == "" {
		return "", fmt.Errorf("catalog signer pin %s is empty; delete it and reinstall to pin again", path)
	}
	return pin, nil
}

func writeCatalogPin(path, identity string) error {
	if identity == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("creating catalog dir for signer pin: %w", err)
	}
	return utils.WriteFileAtomic(path, []byte(strings.TrimSpace(identity)+"\n"), 0o644)
}

func writeCatalogDigest(path string, data []byte) error {
	return utils.WriteFileAtomic(path, []byte(pluginkit.CatalogDigestBytes(data)+"\n"), 0o644)
}
