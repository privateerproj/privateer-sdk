package manifest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"golang.org/x/mod/semver"

	pkgmanifest "github.com/privateerproj/privateer-sdk/manifest"
	"github.com/privateerproj/privateer-sdk/utils"
)

const filename = "plugins.json"

// Plugin represents an installed plugin entry in the manifest.
type Plugin = pkgmanifest.Plugin

// InstalledPlugins returns the plugins recorded in {binariesPath}/plugins.json.
// A missing manifest returns an empty list.
var InstalledPlugins = pkgmanifest.InstalledPlugins

// DigestBytes returns the "sha256:<hex>" digest of b, the form BinaryDigest
// records.
func DigestBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// DigestFile streams the file at path through sha256 and returns its
// "sha256:<hex>" digest.
func DigestFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	return DigestReader(f)
}

// DigestReader streams r through sha256 and returns its "sha256:<hex>"
// digest. DigestFile and any caller that opens the file its own way (verify
// opens it inside binaries-path) share it, so every binary is hashed the same.
func DigestReader(r io.Reader) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		return "", err
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

// Manifest tracks installed plugins, keyed by "<name>@<version>" so multiple
// installed versions of the same plugin can coexist.
type Manifest struct {
	Plugins map[string]Plugin `json:"plugins"`
}

// key is the manifest map key for a plugin entry. Keying by name+version (rather
// than name alone) is what lets two versions of the same plugin coexist.
func key(name, version string) string {
	return fmt.Sprintf("%s@%s", name, version)
}

// Load reads the manifest from {binariesPath}/plugins.json.
// Returns an empty manifest if the file does not exist.
//
// If the file contains the legacy array format (Plugins was []Plugin before it
// became map[string]Plugin), Load migrates it in-memory. The next Save writes
// the new map format, so the migration is transparent to callers.
func Load(binariesPath string) (*Manifest, error) {
	plugins, err := pkgmanifest.InstalledPlugins(binariesPath)
	if err != nil {
		return nil, err
	}
	m := &Manifest{Plugins: make(map[string]Plugin, len(plugins))}
	for _, p := range plugins {
		m.Plugins[key(p.Name, p.Version)] = p
	}
	return m, nil
}

// Save writes the manifest to {binariesPath}/plugins.json atomically via
// utils.WriteFileAtomic (temp + rename) so a crash mid-write can never leave a
// partial manifest that causes the next run to error on JSON parse.
func (m *Manifest) Save(binariesPath string) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("marshalling manifest: %w", err)
	}
	data = append(data, '\n')

	dest := filepath.Join(binariesPath, filename)
	return utils.WriteFileAtomic(dest, data, 0o644)
}

// updateMu serializes the read-modify-write performed by Update. The manifest is
// rewritten whole, so two unsynchronized Load -> mutate -> Save sequences clobber
// each other: the second Save overwrites the entry the first added. Update closes
// that window by re-reading inside the lock.
//
// This guards in-process concurrency only (multiple goroutines, e.g. the
// concurrent installer behind `pvtr install --from-config` / autoinstall). Two
// separate pvtr processes sharing one binaries dir would still need an OS-level
// file lock; that is intentionally out of scope here.
var updateMu sync.Mutex

// Update applies mutate to a freshly-loaded manifest and saves the result while
// holding updateMu, so concurrent in-process installers serialize cleanly. The
// load happens INSIDE the lock — callers must route mutations through Update
// rather than doing their own Load/mutate/Save, or they reintroduce the
// lost-update race Update exists to prevent.
func Update(binariesPath string, mutate func(*Manifest) error) error {
	updateMu.Lock()
	defer updateMu.Unlock()

	m, err := Load(binariesPath)
	if err != nil {
		return err
	}
	if err := mutate(m); err != nil {
		return err
	}
	return m.Save(binariesPath)
}

// Add upserts a plugin entry. The entry is keyed by name@version, so adding a
// new version of an already-installed plugin coexists with the old one, while
// re-adding an identical name+version replaces it in place.
func (m *Manifest) Add(p Plugin) {
	if m.Plugins == nil {
		m.Plugins = make(map[string]Plugin)
	}
	m.Plugins[key(p.Name, p.Version)] = p
}

// RemoveAllVersions deletes every entry for a plugin name, across all installed
// versions. No-op if the name is not present.
func (m *Manifest) RemoveAllVersions(name string) {
	for k, p := range m.Plugins {
		if p.Name == name {
			delete(m.Plugins, k)
		}
	}
}

// RemoveVersion deletes the entry for one specific name+version, leaving any
// other installed versions of the same plugin in place. No-op if that exact
// version is not present.
func (m *Manifest) RemoveVersion(name, version string) {
	delete(m.Plugins, key(name, version))
}

// Find returns the latest installed version of a plugin by its full owner/repo
// name, or nil if absent. It is a convenience wrapper over Latest for callers
// that want version-independent data (e.g. the pinned signer identity, which is
// the same across versions); Latest makes the choice deterministic.
func (m *Manifest) Find(name string) *Plugin {
	return m.Latest(name)
}

// FindVersion returns the entry for an exact name+version, or nil if absent.
func (m *Manifest) FindVersion(name, version string) *Plugin {
	if p, ok := m.Plugins[key(name, version)]; ok {
		return &p
	}
	return nil
}

// Latest returns the highest installed version of a plugin by name, or nil if
// none is installed. Versions are compared as semver (a leading "v" is supplied
// since manifests store bare versions like "1.4.0"); entries whose versions are
// not valid semver rank below every semver version and compare lexically among
// themselves (see CompareVersions).
func (m *Manifest) Latest(name string) *Plugin {
	var best *Plugin
	for k := range m.Plugins {
		p := m.Plugins[k]
		if p.Name != name {
			continue
		}
		if best == nil || sortVersions(p.Version, best.Version) > 0 {
			entry := p
			best = &entry
		}
	}
	return best
}

// Versions returns every installed entry for name, oldest first, ordered by
// CompareVersions so 1.10.0 sorts after 1.9.0. The result is empty when none
// is installed.
func (m *Manifest) Versions(name string) []Plugin {
	var out []Plugin
	for _, p := range m.Plugins {
		if p.Name == name {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b Plugin) int { return sortVersions(a.Version, b.Version) })
	return out
}

// FromCoordinate returns every entry installed from the grc.store coordinate,
// oldest first, ordered as Versions orders them. It matches the recorded
// Coordinate, not the name, so an entry with the same name that did not come
// from grc.store (a GitHub Releases install has no coordinate) is left out.
// The result is empty when none is installed, and for an empty coordinate,
// which would otherwise match every entry that has none.
func (m *Manifest) FromCoordinate(coordinate string) []Plugin {
	var out []Plugin
	if coordinate == "" {
		return out
	}
	for _, p := range m.Plugins {
		if p.Coordinate == coordinate {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b Plugin) int { return sortVersions(a.Version, b.Version) })
	return out
}

// FindByBinary returns every entry whose binary entrypoint (the basename of its
// BinaryPath) matches entrypoint — i.e. all installed version options that share
// that binary name. The result is empty when none match.
func (m *Manifest) FindByBinary(entrypoint string) []Plugin {
	var out []Plugin
	for k := range m.Plugins {
		p := m.Plugins[k]
		if filepath.Base(p.BinaryPath) == entrypoint {
			out = append(out, p)
		}
	}
	return out
}

// CompareVersions orders two version strings, with or without a leading "v".
// Semver versions compare as semver and sort after every non-semver version,
// which compare lexically among themselves, so a stray non-semver tag never
// outranks a real release. Versions that semver treats as equal ("v1.2.0" and
// "1.2.0", or "1.2" and "1.2.0") compare as 0, which callers rely on to match
// a pinned version; use sortVersions where a deterministic order is needed.
// It is the one version ordering used for installed plugins.
func CompareVersions(a, b string) int {
	av, bv := semverize(a), semverize(b)
	aValid, bValid := semver.IsValid(av), semver.IsValid(bv)
	switch {
	case aValid && bValid:
		return semver.Compare(av, bv)
	case aValid:
		return 1
	case bValid:
		return -1
	}
	return strings.Compare(a, b)
}

// sortVersions is CompareVersions with ties broken by the raw string, so
// distinct manifest keys never compare equal and Latest and the sorted lists
// do not depend on map iteration order.
func sortVersions(a, b string) int {
	if c := CompareVersions(a, b); c != 0 {
		return c
	}
	return strings.Compare(a, b)
}

// semverize prefixes a bare version with "v" so it can be passed to the semver
// package, which requires the leading "v".
func semverize(v string) string {
	if strings.HasPrefix(v, "v") {
		return v
	}
	return "v" + v
}
