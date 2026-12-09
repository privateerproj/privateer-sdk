package install

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/internal/manifest"
	"github.com/privateerproj/privateer-sdk/internal/oci"
)

// pluginBrowser is the hub listing Search needs; *oci.Client is one.
type pluginBrowser interface {
	Browse(ctx context.Context) ([]oci.BrowseItem, error)
}

// SearchOptions controls Search.
type SearchOptions struct {
	// Terms filter the hub's plugins: each must appear, ignoring case, in the
	// plugin's <namespace>/<plugin_id> coordinate. No terms lists every plugin.
	Terms []string
	// SignedOnly drops plugins whose latest release is not signed.
	SignedOnly bool
	// JSON prints the results as JSON instead of a table.
	JSON bool
}

// SearchResult is one plugin published on grc.store that matched. Its JSON
// form is an element of `pvtr search --json` output.
type SearchResult struct {
	Coordinate string `json:"coordinate"`
	// LatestVersion is empty when the hub sent one that is not valid semver.
	LatestVersion string `json:"latestVersion,omitempty"`
	Signed        bool   `json:"signed"`
	// Installed lists the versions installed from this coordinate, newest
	// first.
	Installed []string `json:"installed"`
}

// Search lists the plugins grc.store publishes whose coordinate matches the
// search terms, marking the ones already installed. It only reads.
func Search(ctx context.Context, w io.Writer, opts SearchOptions) error {
	return search(ctx, w, oci.NewClient(), oci.HubURL(), opts)
}

func search(ctx context.Context, w io.Writer, hub pluginBrowser, hubURL string, opts SearchOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	terms := searchTerms(opts.Terms)

	m, err := manifest.Load(config.GetBinariesPath())
	if err != nil {
		return fmt.Errorf("loading plugin manifest: %w", err)
	}
	items, err := hub.Browse(ctx)
	if err != nil {
		return fmt.Errorf("listing plugins on grc.store: %w", err)
	}

	results, scan := matchPlugins(items, terms, opts.SignedOnly, installedByCoordinate(m))

	if opts.JSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		if err := enc.Encode(results); err != nil {
			return fmt.Errorf("writing JSON: %w", err)
		}
		return nil
	}
	writeSearchResults(w, results, scan, terms, opts.SignedOnly, hubURL)
	return nil
}

// searchScan counts what matchPlugins saw, for the summary line.
type searchScan struct {
	// Listed is how many valid plugins the hub listed.
	Listed int
	// Skipped is how many hub entries were dropped because their coordinate
	// is not a valid grc.store coordinate.
	Skipped int
	// BadVersions is how many matches had a latest version that is not semver.
	BadVersions int
}

// searchTerms lowercases the terms and drops empty ones. A term given as
// several words in one argument is split, so `pvtr search "github repo"`
// matches like `pvtr search github repo`.
func searchTerms(args []string) []string {
	var terms []string
	for _, arg := range args {
		terms = append(terms, strings.Fields(strings.ToLower(arg))...)
	}
	return terms
}

// installedByCoordinate maps each grc.store coordinate in the manifest to its
// installed versions, newest first. Entries without a coordinate (GitHub
// Releases or local installs) are not hub plugins and are left out.
func installedByCoordinate(m *manifest.Manifest) map[string][]string {
	out := make(map[string][]string)
	for _, p := range m.Plugins {
		if p.Coordinate != "" {
			out[p.Coordinate] = append(out[p.Coordinate], p.Version)
		}
	}
	for coord, versions := range out {
		sort.Slice(versions, func(i, j int) bool { return searchVersionLess(versions[j], versions[i]) })
		out[coord] = versions
	}
	return out
}

// matchPlugins filters and ranks the hub's listing. Hub entries are
// untrusted: one whose namespace or plugin id is not a valid coordinate
// segment, or names a reserved namespace, is skipped rather than printed,
// and a latest version that is not semver is dropped.
func matchPlugins(items []oci.BrowseItem, terms []string, signedOnly bool, installed map[string][]string) ([]SearchResult, searchScan) {
	var scan searchScan
	type ranked struct {
		SearchResult
		rank int
	}
	var matches []ranked
	seen := make(map[string]bool)
	for _, it := range items {
		if !validNameSegmentRegex.MatchString(it.Namespace) || !validNameSegmentRegex.MatchString(it.PluginID) ||
			checkReservedNamespace(it.Namespace) != nil {
			scan.Skipped++
			continue
		}
		coord := it.Coordinate()
		if seen[coord] {
			continue
		}
		seen[coord] = true
		scan.Listed++

		rank, ok := searchRank(strings.ToLower(it.Namespace), strings.ToLower(it.PluginID), terms)
		if !ok || (signedOnly && !it.Signed) {
			continue
		}
		latest := it.LatestVersion
		if latest != "" && !semver.IsValid("v"+normalizeVersion(latest)) {
			latest = ""
			scan.BadVersions++
		}
		versions := installed[coord]
		if versions == nil {
			versions = []string{}
		}
		matches = append(matches, ranked{SearchResult{Coordinate: coord, LatestVersion: latest, Signed: it.Signed, Installed: versions}, rank})
	}

	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].rank != matches[j].rank {
			return matches[i].rank < matches[j].rank
		}
		return matches[i].Coordinate < matches[j].Coordinate
	})
	results := make([]SearchResult, 0, len(matches))
	for _, r := range matches {
		results = append(results, r.SearchResult)
	}
	return results, scan
}

// searchRank reports whether every term matches the coordinate and how well,
// lower being better: 0 when a term is the whole plugin id or coordinate, 1
// when the plugin id starts with a term, 2 for any other match. No terms
// matches everything at rank 2, so the listing is alphabetical.
func searchRank(namespace, pluginID string, terms []string) (rank int, ok bool) {
	coord := namespace + "/" + pluginID
	rank = 2
	for _, t := range terms {
		if !strings.Contains(coord, t) {
			return 0, false
		}
		switch {
		case t == pluginID || t == coord:
			rank = 0
		case strings.HasPrefix(pluginID, t) && rank > 1:
			rank = 1
		}
	}
	return rank, true
}

// searchVersionLess orders versions as semver when both are, and as strings
// otherwise.
func searchVersionLess(a, b string) bool {
	va, vb := "v"+normalizeVersion(a), "v"+normalizeVersion(b)
	if semver.IsValid(va) && semver.IsValid(vb) {
		return semver.Compare(va, vb) < 0
	}
	return a < b
}

// writeSearchResults prints the matches as tab-separated columns (the
// harness writer aligns them) and a summary.
func writeSearchResults(w io.Writer, results []SearchResult, scan searchScan, terms []string, signedOnly bool, hubURL string) {
	what := "plugins"
	if signedOnly {
		what = "signed plugins"
	}
	query := ""
	if len(terms) > 0 {
		query = fmt.Sprintf(" matching %q", strings.Join(terms, " "))
	}

	if len(results) == 0 {
		_, _ = fmt.Fprintf(w, "No %s%s on %s (%d listed).\n", what, query, hubURL, scan.Listed)
	} else {
		_, _ = fmt.Fprintln(w, "PLUGIN\tLATEST\tSIGNED\tINSTALLED")
		for _, r := range results {
			latest := r.LatestVersion
			if latest == "" {
				latest = "-"
			}
			signed := "no"
			if r.Signed {
				signed = "yes"
			}
			installed := "-"
			if len(r.Installed) > 0 {
				installed = strings.Join(r.Installed, ", ")
			}
			_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", r.Coordinate, latest, signed, installed)
		}
		_, _ = fmt.Fprintln(w)
		_, _ = fmt.Fprintf(w, "%d of %d %s on %s%s.\n", len(results), scan.Listed, what, hubURL, query)
		_, _ = fmt.Fprintln(w, "Install one with: pvtr install <plugin>. See its releases and signer with: pvtr info <plugin>.")
	}
	if scan.BadVersions > 0 {
		_, _ = fmt.Fprintf(w, "%d matching plugins have a latest version that is not valid semver; it is not shown.\n", scan.BadVersions)
	}
	if scan.Skipped > 0 {
		_, _ = fmt.Fprintf(w, "%d hub entries were skipped because their names are not valid plugin coordinates.\n", scan.Skipped)
	}
}
