package pluginkit

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// CatalogCoordinate names a control catalog published on grc.store:
// <namespace>/<id>@<version>. The version is the catalog's OCI tag exactly as
// published (e.g. "v2026.08.26"); it is never normalized, because it is also
// the cache filename.
type CatalogCoordinate struct {
	Namespace string
	ID        string
	Version   string
}

// catalogSegmentRegex bounds each coordinate segment to a safe path component,
// since namespace, id and version all become directory or file names in the
// install cache.
var catalogSegmentRegex = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)

// ParseCatalogCoordinate parses "<namespace>/<id>[@<version>]". The version is
// optional here so a policy.catalogs entry can name a bare catalog; AddCatalogs
// requires it.
func ParseCatalogCoordinate(s string) (CatalogCoordinate, error) {
	s = strings.TrimSpace(s)
	repo, version, _ := strings.Cut(s, "@")
	ns, id, ok := strings.Cut(repo, "/")
	if !ok {
		return CatalogCoordinate{}, fmt.Errorf("%q is not a grc.store catalog coordinate; want <namespace>/<id>@<version>", s)
	}
	c := CatalogCoordinate{Namespace: ns, ID: id, Version: version}
	for _, seg := range []string{ns, id} {
		if !catalogSegmentRegex.MatchString(seg) {
			return CatalogCoordinate{}, fmt.Errorf("invalid segment %q in catalog coordinate %q", seg, s)
		}
	}
	if version != "" && !catalogSegmentRegex.MatchString(version) {
		return CatalogCoordinate{}, fmt.Errorf("invalid version %q in catalog coordinate %q", version, s)
	}
	return c, nil
}

// Repository returns "<namespace>/<id>", the catalog's OCI repository path on
// the grc.store registry (catalogs carry no reserved segment; plugins do).
func (c CatalogCoordinate) Repository() string { return c.Namespace + "/" + c.ID }

// String returns the canonical "<namespace>/<id>@<version>" form (no "@" when
// the version is empty).
func (c CatalogCoordinate) String() string {
	if c.Version == "" {
		return c.Repository()
	}
	return c.Repository() + "@" + c.Version
}

// CatalogCachePath is where `pvtr install` writes a verified catalog and where a
// plugin reads it at run time: <binariesDir>/catalogs/<namespace>/<id>/<version>.yaml.
// Both sides go through here so the layout cannot drift.
func CatalogCachePath(binariesDir string, c CatalogCoordinate) string {
	return filepath.Join(binariesDir, "catalogs", c.Namespace, c.ID, c.Version+".yaml")
}

// CatalogPinPath is where `pvtr install` writes the first-seen signer identity
// and where subsequent fetches read it to enforce trust-on-first-use:
// <binariesDir>/catalogs/<namespace>/<id>/.signer.
func CatalogPinPath(binariesDir string, c CatalogCoordinate) string {
	return filepath.Join(binariesDir, "catalogs", c.Namespace, c.ID, ".signer")
}

// CatalogDigestPath is where `pvtr install` writes the sha256 digest of a
// verified cached catalog and where plugins and `pvtr verify --catalogs` read
// it: <binariesDir>/catalogs/<namespace>/<id>/<version>.sha256.
func CatalogDigestPath(binariesDir string, c CatalogCoordinate) string {
	return filepath.Join(binariesDir, "catalogs", c.Namespace, c.ID, c.Version+".sha256")
}

// CatalogDigestBytes returns the "sha256:<hex>" digest of data, matching the
// format stored at CatalogDigestPath.
func CatalogDigestBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// ParseCatalogDigest validates and returns the "sha256:<hex>" digest stored in
// a .sha256 sidecar file. Empty or malformed contents fail closed.
func ParseCatalogDigest(data []byte) (string, error) {
	d := strings.TrimSpace(string(data))
	hexPart, ok := strings.CutPrefix(d, "sha256:")
	if !ok || len(hexPart) != sha256.Size*2 {
		return "", fmt.Errorf("invalid catalog digest %q: want sha256:<64 lowercase hex chars>", d)
	}
	for i := range len(hexPart) {
		ch := hexPart[i]
		if (ch < '0' || ch > '9') && (ch < 'a' || ch > 'f') {
			return "", fmt.Errorf("invalid catalog digest %q: want sha256:<64 lowercase hex chars>", d)
		}
	}
	return d, nil
}
