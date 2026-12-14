package command

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/internal/manifest"
	"github.com/privateerproj/privateer-sdk/pluginkit"
)

const maxCatalogMetaBytes = 4096

// catalogVerifyError reports failed cached-catalog checks with catalog-specific
// wording while still matching errors.Is(err, ErrVerifyFailed).
type catalogVerifyError struct {
	failed []string
}

func (e catalogVerifyError) Error() string {
	return fmt.Sprintf("catalog verification failed: %s", strings.Join(e.failed, ", "))
}

func (e catalogVerifyError) Unwrap() error { return ErrVerifyFailed }

// CatalogVerifyResult is the outcome for one cached control catalog version.
type CatalogVerifyResult struct {
	Coordinate     string `json:"coordinate"`
	Version        string `json:"version"`
	Signed         bool   `json:"signed"`
	PinnedSigner   string `json:"pinnedSigner,omitempty"`
	Status         string `json:"status"`
	Path           string `json:"path"`
	RecordedDigest string `json:"recordedDigest,omitempty"`
	ActualDigest   string `json:"actualDigest,omitempty"`
	Message        string `json:"message,omitempty"`
}

// Failed reports whether the result should fail verification.
func (r CatalogVerifyResult) Failed() bool {
	switch r.Status {
	case VerifyStatusVerified, VerifyStatusUnrecorded:
		return false
	default:
		return true
	}
}

func verifyCachedCatalogs(w io.Writer, opts VerifyOptions) error {
	wants, err := parseCatalogRequests(opts.Plugins)
	if err != nil {
		return err
	}

	binDir := config.GetBinariesPath()
	requireSigned := config.RequireSignedPlugins()

	var results []CatalogVerifyResult
	root, err := os.OpenRoot(binDir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if len(wants) > 0 {
			return fmt.Errorf("%s is not cached in %s", wants[0].String(), binDir)
		}
		results = []CatalogVerifyResult{}
	case err != nil:
		return fmt.Errorf("opening binaries-path: %w", err)
	default:
		defer func() { _ = root.Close() }()
		var coords []pluginkit.CatalogCoordinate
		if len(wants) > 0 {
			coords, err = discoverRequestedCatalogs(root, binDir, wants)
		} else {
			coords, err = discoverAllCachedCatalogs(root, binDir)
		}
		if err != nil {
			return err
		}
		sortCatalogCoords(coords)
		results = make([]CatalogVerifyResult, 0, len(coords))
		for _, c := range coords {
			results = append(results, verifyCatalogEntry(root, binDir, c, requireSigned))
		}
	}

	if opts.JSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		if err := enc.Encode(results); err != nil {
			return fmt.Errorf("writing JSON: %w", err)
		}
	} else {
		writeCatalogVerifyTable(w, results, binDir, requireSigned)
	}

	var failed []string
	for _, r := range results {
		if r.Failed() {
			failed = append(failed, r.Coordinate+"@"+r.Version)
		}
	}
	if len(failed) > 0 {
		return catalogVerifyError{failed: failed}
	}
	return nil
}

func parseCatalogRequests(requested []string) ([]pluginkit.CatalogCoordinate, error) {
	if len(requested) == 0 {
		return nil, nil
	}
	wants := make([]pluginkit.CatalogCoordinate, 0, len(requested))
	for _, raw := range requested {
		c, err := pluginkit.ParseCatalogCoordinate(strings.TrimSpace(raw))
		if err != nil {
			return nil, err
		}
		wants = append(wants, c)
	}
	return wants, nil
}

func discoverAllCachedCatalogs(root *os.Root, binDir string) ([]pluginkit.CatalogCoordinate, error) {
	catEntries, err := readDirInRoot(root, binDir, "catalogs")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading catalog cache: %w", err)
	}

	seen := make(map[string]bool)
	var coords []pluginkit.CatalogCoordinate
	for _, nsEntry := range catEntries {
		if !nsEntry.IsDir() && nsEntry.Type()&fs.ModeSymlink == 0 {
			continue
		}
		ns := nsEntry.Name()
		idEntries, err := readDirInRoot(root, binDir, filepath.Join("catalogs", ns))
		if err != nil {
			if errors.Is(err, errNotDir) {
				continue
			}
			return nil, fmt.Errorf("reading catalog cache namespace %s: %w", ns, err)
		}
		for _, idEntry := range idEntries {
			if !idEntry.IsDir() && idEntry.Type()&fs.ModeSymlink == 0 {
				continue
			}
			id := idEntry.Name()
			found, err := readCatalogVersionsInRoot(root, binDir, ns, id)
			if err != nil {
				if errors.Is(err, errNotDir) {
					continue
				}
				return nil, fmt.Errorf("reading catalog cache %s/%s: %w", ns, id, err)
			}
			for _, c := range found {
				if key := c.String(); !seen[key] {
					seen[key] = true
					coords = append(coords, c)
				}
			}
		}
	}
	return coords, nil
}

// discoverRequestedCatalogs inspects only the directories for requested
// coordinates, so an unrelated broken or escaping symlink elsewhere under
// catalogs/ does not block verifying a specific catalog.
func discoverRequestedCatalogs(root *os.Root, binDir string, wants []pluginkit.CatalogCoordinate) ([]pluginkit.CatalogCoordinate, error) {
	seen := make(map[string]bool)
	var out []pluginkit.CatalogCoordinate
	for _, want := range wants {
		found, err := readCatalogVersionsInRoot(root, binDir, want.Namespace, want.ID)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errNotDir) {
			return nil, fmt.Errorf("%s is not cached in %s", want.String(), binDir)
		}
		if err != nil {
			return nil, fmt.Errorf("reading catalog cache %s: %w", want.Repository(), err)
		}
		var matches []pluginkit.CatalogCoordinate
		for _, c := range found {
			if want.Version == "" || c.Version == want.Version {
				matches = append(matches, c)
			}
		}
		if len(matches) == 0 {
			return nil, fmt.Errorf("%s is not cached in %s", want.String(), binDir)
		}
		for _, m := range matches {
			if key := m.String(); !seen[key] {
				seen[key] = true
				out = append(out, m)
			}
		}
	}
	return out, nil
}

func readCatalogVersionsInRoot(root *os.Root, binDir, ns, id string) ([]pluginkit.CatalogCoordinate, error) {
	verEntries, err := readDirInRoot(root, binDir, filepath.Join("catalogs", ns, id))
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	var coords []pluginkit.CatalogCoordinate
	for _, f := range verEntries {
		name := f.Name()
		var ver string
		switch {
		case strings.HasSuffix(name, ".yaml"):
			ver = strings.TrimSuffix(name, ".yaml")
		case strings.HasSuffix(name, ".sha256"):
			ver = strings.TrimSuffix(name, ".sha256")
		default:
			continue
		}
		c, err := pluginkit.ParseCatalogCoordinate(ns + "/" + id + "@" + ver)
		if err != nil || c.Version == "" {
			continue
		}
		if key := c.String(); !seen[key] {
			seen[key] = true
			coords = append(coords, c)
		}
	}
	return coords, nil
}

func sortCatalogCoords(coords []pluginkit.CatalogCoordinate) {
	sort.Slice(coords, func(i, j int) bool {
		if coords[i].Repository() != coords[j].Repository() {
			return coords[i].Repository() < coords[j].Repository()
		}
		return manifest.CompareVersions(coords[i].Version, coords[j].Version) < 0
	})
}

var errNotDir = errors.New("not a directory")

func readDirInRoot(root *os.Root, binDir, rel string) ([]fs.DirEntry, error) {
	info, err := statInRoot(root, binDir, rel)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errNotDir
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return f.ReadDir(-1)
}

func verifyCatalogEntry(root *os.Root, binDir string, c pluginkit.CatalogCoordinate, requireSigned bool) CatalogVerifyResult {
	yamlRel := filepath.Join("catalogs", c.Namespace, c.ID, c.Version+".yaml")
	digestRel := filepath.Join("catalogs", c.Namespace, c.ID, c.Version+".sha256")
	pinRel := filepath.Join("catalogs", c.Namespace, c.ID, ".signer")
	ref := c.String()

	r := CatalogVerifyResult{
		Coordinate: c.Repository(),
		Version:    c.Version,
		Path:       filepath.Join(binDir, yamlRel),
	}

	// Read signer pin if present; an empty or unreadable pin file fails closed.
	pinRaw, hasPin, err := readMetaFileInRoot(root, binDir, pinRel)
	if err != nil {
		r.Status = VerifyStatusError
		r.ActualDigest, _ = digestInRoot(root, binDir, yamlRel)
		r.Message = fmt.Sprintf("cannot read %s signer pin: %v", ref, err)
		return r
	}
	if hasPin {
		pin := strings.TrimSpace(string(pinRaw))
		if pin == "" {
			r.Status = VerifyStatusError
			r.ActualDigest, _ = digestInRoot(root, binDir, yamlRel)
			r.Message = fmt.Sprintf("%s signer pin at %s is empty; delete it and re-run `pvtr install`", ref, filepath.Join(binDir, pinRel))
			return r
		}
		r.Signed = true
		r.PinnedSigner = pin
	}

	// Read recorded digest sidecar if present; a malformed or unreadable sidecar fails closed.
	digestRaw, hasDigest, err := readMetaFileInRoot(root, binDir, digestRel)
	if err != nil {
		r.Status = VerifyStatusError
		r.ActualDigest, _ = digestInRoot(root, binDir, yamlRel)
		r.Message = fmt.Sprintf("cannot read %s digest file: %v", ref, err)
		return r
	}
	if hasDigest {
		want, err := pluginkit.ParseCatalogDigest(digestRaw)
		if err != nil {
			r.Status = VerifyStatusError
			r.ActualDigest, _ = digestInRoot(root, binDir, yamlRel)
			r.Message = fmt.Sprintf("%s has an invalid digest file at %s (%v); remove %s and re-run `pvtr install`", ref, filepath.Join(binDir, digestRel), err, r.Path)
			return r
		}
		r.RecordedDigest = want
	}

	// Hash the cached catalog YAML inside binaries-path.
	actual, err := digestInRoot(root, binDir, yamlRel)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		r.Status = VerifyStatusMissing
		r.Message = fmt.Sprintf("%s cached catalog is missing at %s; re-run `pvtr install` for the plugin that uses it", ref, r.Path)
		return r
	case err != nil:
		r.Status = VerifyStatusError
		r.Message = fmt.Sprintf("cannot read %s cached catalog: %v", ref, err)
		return r
	}
	r.ActualDigest = actual

	if r.RecordedDigest != "" && r.ActualDigest != r.RecordedDigest {
		r.Status = VerifyStatusModified
		r.Message = fmt.Sprintf("%s cached catalog at %s does not match the digest recorded at install (got %s, want %s); it may have been corrupted or tampered with. Remove it and re-run `pvtr install`",
			ref, r.Path, r.ActualDigest, r.RecordedDigest)
		return r
	}

	if requireSigned {
		if !r.Signed {
			r.Status = VerifyStatusRefused
			r.Message = fmt.Sprintf("%s has no pinned signer identity and require-signed-plugins is enabled; remove %s and re-run `pvtr install`", ref, r.Path)
			return r
		}
		if r.RecordedDigest == "" {
			r.Status = VerifyStatusRefused
			r.Message = fmt.Sprintf("%s has no recorded digest (cached by an older pvtr) and require-signed-plugins is enabled; remove %s and re-run `pvtr install` to record one", ref, r.Path)
			return r
		}
	}

	if r.RecordedDigest == "" {
		r.Status = VerifyStatusUnrecorded
		r.Message = fmt.Sprintf("%s has no recorded digest (cached by an older pvtr), so it cannot be checked; remove %s and re-run `pvtr install` to record one", ref, r.Path)
		return r
	}

	r.Status = VerifyStatusVerified
	return r
}

func readMetaFileInRoot(root *os.Root, binDir, rel string) ([]byte, bool, error) {
	info, err := statInRoot(root, binDir, rel)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, err
	}
	if info.IsDir() {
		return nil, true, fmt.Errorf("%s is a directory", filepath.Join(binDir, rel))
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, true, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxCatalogMetaBytes+1))
	if err != nil {
		return nil, true, err
	}
	if len(data) > maxCatalogMetaBytes {
		return nil, true, fmt.Errorf("%s exceeds %d bytes", filepath.Join(binDir, rel), maxCatalogMetaBytes)
	}
	return data, true, nil
}

func writeCatalogVerifyTable(w io.Writer, results []CatalogVerifyResult, binDir string, requireSigned bool) {
	if len(results) == 0 {
		_, _ = fmt.Fprintf(w, "No cached catalogs in %s.\n", binDir)
		return
	}
	_, _ = fmt.Fprintln(w, "CATALOG\tVERSION\tSIGNED\tSTATUS")
	for _, r := range results {
		signed := "no"
		if r.Signed {
			signed = "yes"
		}
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", r.Coordinate, r.Version, signed, r.Status)
	}

	var notes []string
	counts := map[string]int{}
	for _, r := range results {
		counts[r.Status]++
		if r.Message != "" {
			notes = append(notes, r.Message)
		}
	}
	if len(notes) > 0 {
		_, _ = fmt.Fprintln(w)
		for _, n := range notes {
			_, _ = fmt.Fprintln(w, n)
		}
	}

	failed := 0
	for _, r := range results {
		if r.Failed() {
			failed++
		}
	}
	summary := fmt.Sprintf("%d checked: %d verified", len(results), counts[VerifyStatusVerified])
	if n := counts[VerifyStatusUnrecorded]; n > 0 {
		summary += fmt.Sprintf(", %d unrecorded", n)
	}
	summary += fmt.Sprintf(", %d failed.", failed)
	if !requireSigned {
		summary += " Unsigned catalogs are allowed; set require-signed-plugins to refuse them."
	}
	_, _ = fmt.Fprintln(w)
	_, _ = fmt.Fprintln(w, summary)
}
