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
	binDir := config.GetBinariesPath()
	requireSigned := config.RequireSignedPlugins()

	var results []CatalogVerifyResult
	root, err := os.OpenRoot(binDir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if len(opts.Plugins) > 0 {
			return fmt.Errorf("%s is not cached in %s", strings.TrimSpace(opts.Plugins[0]), binDir)
		}
		results = []CatalogVerifyResult{}
	case err != nil:
		return fmt.Errorf("opening binaries-path: %w", err)
	default:
		defer func() { _ = root.Close() }()
		coords, err := discoverCachedCatalogs(root, binDir)
		if err != nil {
			return err
		}
		coords, err = filterCachedCatalogs(coords, binDir, opts.Plugins)
		if err != nil {
			return err
		}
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
		return fmt.Errorf("%w: %s", ErrVerifyFailed, strings.Join(failed, ", "))
	}
	return nil
}

func discoverCachedCatalogs(root *os.Root, binDir string) ([]pluginkit.CatalogCoordinate, error) {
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
			verEntries, err := readDirInRoot(root, binDir, filepath.Join("catalogs", ns, id))
			if err != nil {
				if errors.Is(err, errNotDir) {
					continue
				}
				return nil, fmt.Errorf("reading catalog cache %s/%s: %w", ns, id, err)
			}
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
		}
	}

	sort.Slice(coords, func(i, j int) bool {
		if coords[i].Repository() != coords[j].Repository() {
			return coords[i].Repository() < coords[j].Repository()
		}
		return manifest.CompareVersions(coords[i].Version, coords[j].Version) < 0
	})
	return coords, nil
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

func filterCachedCatalogs(coords []pluginkit.CatalogCoordinate, binDir string, requested []string) ([]pluginkit.CatalogCoordinate, error) {
	if len(requested) == 0 {
		return coords, nil
	}
	seen := make(map[string]bool)
	var out []pluginkit.CatalogCoordinate
	for _, raw := range requested {
		arg := strings.TrimSpace(raw)
		want, err := pluginkit.ParseCatalogCoordinate(arg)
		if err != nil {
			return nil, err
		}
		var matches []pluginkit.CatalogCoordinate
		for _, c := range coords {
			if c.Namespace == want.Namespace && c.ID == want.ID && (want.Version == "" || c.Version == want.Version) {
				matches = append(matches, c)
			}
		}
		if len(matches) == 0 {
			return nil, fmt.Errorf("%s is not cached in %s", arg, binDir)
		}
		for _, m := range matches {
			if key := m.String(); !seen[key] {
				seen[key] = true
				out = append(out, m)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Repository() != out[j].Repository() {
			return out[i].Repository() < out[j].Repository()
		}
		return manifest.CompareVersions(out[i].Version, out[j].Version) < 0
	})
	return out, nil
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
		r.Message = fmt.Sprintf("cannot read %s signer pin: %v", ref, err)
		return r
	}
	if hasPin {
		pin := strings.TrimSpace(string(pinRaw))
		if pin == "" {
			r.Status = VerifyStatusError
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
		r.Message = fmt.Sprintf("cannot read %s digest file: %v", ref, err)
		return r
	}
	if hasDigest {
		want, err := pluginkit.ParseCatalogDigest(digestRaw)
		if err != nil {
			r.Status = VerifyStatusError
			r.Message = fmt.Sprintf("%s has an invalid digest file at %s (%v); remove the cached catalog and re-run `pvtr install`", ref, filepath.Join(binDir, digestRel), err)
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
			r.Message = fmt.Sprintf("%s has no pinned signer identity and require-signed-plugins is enabled; remove the cached catalog and re-run `pvtr install`", ref)
			return r
		}
		if r.RecordedDigest == "" {
			r.Status = VerifyStatusRefused
			r.Message = fmt.Sprintf("%s has no recorded digest (cached by an older pvtr); remove it and re-run `pvtr install` to run with require-signed-plugins enabled", ref)
			return r
		}
	}

	if r.RecordedDigest == "" {
		r.Status = VerifyStatusUnrecorded
		r.Message = fmt.Sprintf("%s has no recorded digest (cached by an older pvtr), so it cannot be checked; remove it and re-run `pvtr install` to record one", ref)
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
