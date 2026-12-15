package install

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/internal/manifest"
	"github.com/privateerproj/privateer-sdk/internal/oci"
)

// Outdated statuses. The values are part of `pvtr outdated --json` output.
const (
	StatusUpToDate        = "up-to-date"
	StatusUpdateAvailable = "update-available"
	StatusNotOnHub        = "not-found"
	StatusLocal           = "local"
	// StatusNotFromHub is an entry with no grc.store coordinate: a GitHub
	// Releases install, whose owner/repo name may match an unrelated plugin on
	// the hub, so it is not looked up.
	StatusNotFromHub = "not-from-hub"
	StatusError      = "error"
)

// pluginDetailSource is the hub lookup Outdated and Info need; *oci.Client is
// one.
type pluginDetailSource interface {
	GetPluginDetails(ctx context.Context, namespace, pluginID string) (*oci.PluginDetail, error)
}

// OutdatedOptions controls Outdated.
type OutdatedOptions struct {
	// Plugins limits the check to these installed names; empty checks all.
	Plugins []string
	// JSON prints the report as JSON instead of a table.
	JSON bool
	// ExitCode makes Outdated return ErrUpdatesAvailable when an update is
	// available, so CI can fail on it.
	ExitCode bool
}

// Errors Outdated returns, so a caller can tell the outcomes apart (the
// command maps each to its own exit code). When lookups fail and updates are
// also found with ExitCode set, the error wraps both.
var (
	// ErrUpdatesAvailable means at least one installed plugin has a newer
	// version on grc.store. Only returned with ExitCode set.
	ErrUpdatesAvailable = errors.New("updates are available")
	// ErrHubLookup means at least one plugin could not be checked: the hub
	// lookup failed or returned a version that is not valid semver.
	ErrHubLookup = errors.New("grc.store lookup failed")
	// ErrNotInstalled means a plugin named on the command line is not
	// installed.
	ErrNotInstalled = errors.New("not installed")
)

// OutdatedPlugin is one installed plugin compared with grc.store.
type OutdatedPlugin struct {
	Name      string `json:"name"`
	Installed string `json:"installed"`
	Latest    string `json:"latest,omitempty"`
	Status    string `json:"status"`
	// InstalledUnpublished is true when the installed version is no longer
	// in the hub's release list.
	InstalledUnpublished bool `json:"installedUnpublished,omitempty"`
	// IdentityChanged is true when the hub's declared signer identity differs
	// from the identity pinned locally at first install. Install keeps
	// enforcing the local pin and only warns about the difference.
	IdentityChanged bool   `json:"identityChanged,omitempty"`
	PinnedIdentity  string `json:"pinnedIdentity,omitempty"`
	HubIdentity     string `json:"hubIdentity,omitempty"`
	// Error holds the lookup error when Status is "error".
	Error string `json:"error,omitempty"`

	// coordinate is the grc.store coordinate the update command installs.
	coordinate string
}

// Outdated compares the newest grc.store-installed version of each installed
// plugin (falling back to the latest installed version when a plugin has no
// grc.store entry, so --local and GitHub Releases installs still appear in the
// report) with the latest version grc.store publishes and writes a report to w.
// It only reads: nothing is installed or changed. A lookup that fails for one
// plugin is reported for that plugin and makes Outdated return an error
// wrapping ErrHubLookup after the report, so one unreachable entry does not
// hide the rest.
func Outdated(ctx context.Context, w io.Writer, opts OutdatedOptions) error {
	return outdated(ctx, w, oci.NewClient(), opts)
}

func outdated(ctx context.Context, w io.Writer, hub pluginDetailSource, opts OutdatedOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := EnsureConfigLoaded(); err != nil {
		return err
	}
	binDir := config.GetBinariesPath()
	m, err := manifest.Load(binDir)
	if err != nil {
		return fmt.Errorf("loading plugin manifest: %w", err)
	}

	names, err := pluginsToCheck(m, binDir, opts.Plugins)
	if err != nil {
		return err
	}

	report := make([]OutdatedPlugin, 0, len(names))
	for _, name := range names {
		report = append(report, checkOutdated(ctx, hub, entryToCheck(m, name)))
	}

	if opts.JSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			return fmt.Errorf("writing JSON: %w", err)
		}
	} else {
		var text strings.Builder
		writeOutdatedTable(&text, report, binDir)
		if _, err := io.WriteString(w, text.String()); err != nil {
			return fmt.Errorf("writing output: %w", err)
		}
	}

	var failed []string
	updates := 0
	for _, p := range report {
		switch p.Status {
		case StatusError:
			failed = append(failed, p.Name)
		case StatusUpdateAvailable:
			updates++
		}
	}
	var errs []error
	if len(failed) > 0 {
		errs = append(errs, fmt.Errorf("could not check %s on grc.store: %w", strings.Join(failed, ", "), ErrHubLookup))
	}
	if opts.ExitCode && updates > 0 {
		errs = append(errs, ErrUpdatesAvailable)
	}
	return errors.Join(errs...)
}

// pluginsToCheck returns the installed plugin names to check, sorted: the
// requested ones (each must be installed) or every installed plugin.
func pluginsToCheck(m *manifest.Manifest, binDir string, requested []string) ([]string, error) {
	installed := make(map[string]bool)
	for _, p := range m.Plugins {
		if p.Name != "" {
			installed[p.Name] = true
		}
	}

	var names []string
	if len(requested) == 0 {
		for name := range installed {
			names = append(names, name)
		}
	} else {
		seen := make(map[string]bool)
		for _, r := range requested {
			name := strings.TrimSpace(r)
			if !installed[name] {
				return nil, fmt.Errorf("%s is %w in %s", name, ErrNotInstalled, binDir)
			}
			if !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}
	}
	sort.Strings(names)
	return names, nil
}

// entryToCheck selects the manifest entry for name that outdated and update
// compare against grc.store: the highest installed version with a non-empty
// grc.store Coordinate, or the highest installed version overall when no
// grc.store-sourced entry exists (preserving skipped status reporting for
// --local and GitHub Releases installs).
func entryToCheck(m *manifest.Manifest, name string) *manifest.Plugin {
	if m == nil {
		return nil
	}
	versions := m.Versions(name)
	if len(versions) == 0 {
		return nil
	}
	for i := len(versions) - 1; i >= 0; i-- {
		if versions[i].Coordinate != "" {
			entry := versions[i]
			return &entry
		}
	}
	latest := versions[len(versions)-1]
	return &latest
}

// checkOutdated compares one installed entry with the hub's record.
func checkOutdated(ctx context.Context, hub pluginDetailSource, entry *manifest.Plugin) OutdatedPlugin {
	p := OutdatedPlugin{Name: entry.Name, Installed: entry.Version, PinnedIdentity: entry.SignerIdentity, coordinate: entry.Coordinate}

	// --local installs have no grc.store coordinate to compare against.
	if strings.HasPrefix(entry.Name, "local/") {
		p.Status = StatusLocal
		return p
	}
	// The coordinate field landed with the grc.store installer, so an entry
	// without one is a GitHub Releases install. Its owner/repo name is not a
	// hub coordinate and could match an unrelated plugin, so it is skipped.
	namespace, pluginID, ok := strings.Cut(entry.Coordinate, "/")
	if !ok || namespace == "" || pluginID == "" {
		p.Status = StatusNotFromHub
		return p
	}

	detail, err := hub.GetPluginDetails(ctx, namespace, pluginID)
	switch {
	case errors.Is(err, oci.ErrPluginNotFound):
		p.Status = StatusNotOnHub
		return p
	case err != nil:
		p.Status = StatusError
		p.Error = err.Error()
		return p
	}

	// The latest version is printed into a command the user is told to run,
	// and the hub URL is configurable, so anything but semver is rejected
	// rather than passed on. Semver allows only [0-9A-Za-z.+-].
	if detail.LatestVersion != "" && !isSemver(detail.LatestVersion) {
		p.Status = StatusError
		p.Error = fmt.Sprintf("grc.store returned a latest version that is not valid semver: %q", detail.LatestVersion)
		return p
	}

	p.Latest = detail.LatestVersion
	p.HubIdentity = detail.SignerIdentity
	p.IdentityChanged = entry.SignerIdentity != "" && detail.SignerIdentity != "" &&
		entry.SignerIdentity != detail.SignerIdentity
	p.InstalledUnpublished = len(detail.Releases) > 0 && !hasRelease(detail, entry.Version)

	if detail.LatestVersion != "" && manifest.CompareVersions(detail.LatestVersion, entry.Version) > 0 {
		p.Status = StatusUpdateAvailable
	} else {
		p.Status = StatusUpToDate
	}
	return p
}

func hasRelease(detail *oci.PluginDetail, version string) bool {
	for _, r := range detail.Releases {
		if normalizeVersion(r.Version) == normalizeVersion(version) {
			return true
		}
	}
	return false
}

// isSemver reports whether v is a semver version, with or without a leading
// "v".
func isSemver(v string) bool {
	return semver.IsValid("v" + normalizeVersion(v))
}

// hubText quotes a string that came from the hub for printing, so control
// characters such as ANSI escapes are shown escaped rather than interpreted.
func hubText(s string) string {
	return strconv.Quote(s)
}

// writeOutdatedTable prints the report as tab-separated columns (the harness
// writer aligns them) followed by notes on anything that needs attention.
func writeOutdatedTable(w io.Writer, report []OutdatedPlugin, binDir string) {
	if len(report) == 0 {
		_, _ = fmt.Fprintf(w, "No plugins are installed in %s.\n", binDir)
		return
	}

	_, _ = fmt.Fprintln(w, "PLUGIN\tINSTALLED\tLATEST\tSTATUS")
	for _, p := range report {
		latest := p.Latest
		if latest == "" {
			latest = "-"
		}
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", p.Name, p.Installed, latest, statusText(p))
	}

	var notes []string
	for _, p := range report {
		switch p.Status {
		case StatusUpdateAvailable:
			// p.Latest passed isSemver, so it is safe to print in a command.
			notes = append(notes, fmt.Sprintf("Update %s with: pvtr install %s@%s", p.Name, p.coordinate, p.Latest))
		case StatusError:
			notes = append(notes, fmt.Sprintf("%s: %s", p.Name, hubText(p.Error)))
		}
		if p.IdentityChanged {
			notes = append(notes, fmt.Sprintf("%s: grc.store declares signer identity %s, which differs from the identity pinned at install, %s; "+
				"install will enforce your pinned identity, so verify the rotation with the publisher before re-pinning",
				p.Name, hubText(p.HubIdentity), hubText(p.PinnedIdentity)))
		}
		if p.InstalledUnpublished {
			notes = append(notes, fmt.Sprintf("%s: installed version %s is no longer published on grc.store", p.Name, p.Installed))
		}
	}
	if len(notes) > 0 {
		_, _ = fmt.Fprintln(w)
		for _, n := range notes {
			_, _ = fmt.Fprintln(w, n)
		}
	}
}

func statusText(p OutdatedPlugin) string {
	switch p.Status {
	case StatusUpdateAvailable:
		return "update available"
	case StatusUpToDate:
		return "up to date"
	case StatusNotOnHub:
		return "not on grc.store"
	case StatusLocal:
		return "local install (not checked)"
	case StatusNotFromHub:
		return "not from grc.store (not checked)"
	default:
		return "check failed"
	}
}
