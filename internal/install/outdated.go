package install

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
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
	StatusError           = "error"
)

// pluginDetailSource is the hub lookup Outdated needs; *oci.Client is one.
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

// ErrUpdatesAvailable is returned by Outdated with ExitCode set when at least
// one installed plugin has a newer version on grc.store.
var ErrUpdatesAvailable = errors.New("updates are available")

// OutdatedPlugin is one installed plugin compared with grc.store.
type OutdatedPlugin struct {
	Name      string `json:"name"`
	Installed string `json:"installed"`
	Latest    string `json:"latest,omitempty"`
	Status    string `json:"status"`
	// InstalledUnpublished is true when the installed version is no longer
	// in the hub's release list.
	InstalledUnpublished bool `json:"installedUnpublished,omitempty"`
	// IdentityChanged is true when the hub's signer identity differs from the
	// identity pinned locally at first install; install will refuse an update
	// signed by the new identity until the plugin is uninstalled.
	IdentityChanged bool   `json:"identityChanged,omitempty"`
	PinnedIdentity  string `json:"pinnedIdentity,omitempty"`
	HubIdentity     string `json:"hubIdentity,omitempty"`
	// Error holds the lookup error when Status is "error".
	Error string `json:"error,omitempty"`
}

// Outdated compares the latest installed version of each installed plugin
// with the latest version grc.store publishes and writes a report to w. It
// only reads: nothing is installed or changed. A lookup that fails for one
// plugin is reported for that plugin and makes Outdated return an error after
// the report, so one unreachable entry does not hide the rest.
func Outdated(ctx context.Context, w io.Writer, opts OutdatedOptions) error {
	return outdated(ctx, w, oci.NewClient(), opts)
}

func outdated(ctx context.Context, w io.Writer, hub pluginDetailSource, opts OutdatedOptions) error {
	if ctx == nil {
		ctx = context.Background()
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
		report = append(report, checkOutdated(ctx, hub, m.Latest(name)))
	}

	if opts.JSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			return fmt.Errorf("writing JSON: %w", err)
		}
	} else {
		writeOutdatedTable(w, report, binDir)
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
	if len(failed) > 0 {
		return fmt.Errorf("could not check %s on grc.store", strings.Join(failed, ", "))
	}
	if opts.ExitCode && updates > 0 {
		return ErrUpdatesAvailable
	}
	return nil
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
				return nil, fmt.Errorf("%s is not installed in %s", name, binDir)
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

// checkOutdated compares one installed entry with the hub's record.
func checkOutdated(ctx context.Context, hub pluginDetailSource, entry *manifest.Plugin) OutdatedPlugin {
	p := OutdatedPlugin{Name: entry.Name, Installed: entry.Version, PinnedIdentity: entry.SignerIdentity}

	// --local installs have no grc.store coordinate to compare against.
	coordinate := entry.Coordinate
	if coordinate == "" && !strings.HasPrefix(entry.Name, "local/") {
		// Older grc.store installs may predate the coordinate field; the name
		// is the coordinate for them.
		coordinate = entry.Name
	}
	namespace, pluginID, ok := strings.Cut(coordinate, "/")
	if strings.HasPrefix(entry.Name, "local/") || !ok || namespace == "" || pluginID == "" {
		p.Status = StatusLocal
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

	p.Latest = detail.LatestVersion
	p.HubIdentity = detail.SignerIdentity
	p.IdentityChanged = entry.SignerIdentity != "" && detail.SignerIdentity != "" &&
		entry.SignerIdentity != detail.SignerIdentity
	p.InstalledUnpublished = len(detail.Releases) > 0 && !hasRelease(detail, entry.Version)

	if detail.LatestVersion != "" && compareSemver(detail.LatestVersion, entry.Version) > 0 {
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

// compareSemver orders two versions as semver, accepting them with or without
// a leading "v". If either is not valid semver it falls back to comparing the
// strings, like the manifest's own version ordering.
func compareSemver(a, b string) int {
	va, vb := "v"+normalizeVersion(a), "v"+normalizeVersion(b)
	if semver.IsValid(va) && semver.IsValid(vb) {
		return semver.Compare(va, vb)
	}
	return strings.Compare(a, b)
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
			note := fmt.Sprintf("Update %s with: pvtr install %s@%s", p.Name, p.Name, p.Latest)
			if p.IdentityChanged {
				note += fmt.Sprintf(" (this will fail: the hub's signer identity %s differs from the one pinned at install, %s; "+
					"if the publisher really changed it, run pvtr uninstall %s first)", p.HubIdentity, p.PinnedIdentity, p.Name)
			}
			notes = append(notes, note)
		case StatusUpToDate:
			if p.IdentityChanged {
				notes = append(notes, fmt.Sprintf("%s: the hub's signer identity %s differs from the one pinned at install, %s",
					p.Name, p.HubIdentity, p.PinnedIdentity))
			}
		case StatusError:
			notes = append(notes, fmt.Sprintf("%s: %s", p.Name, p.Error))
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
	default:
		return "check failed"
	}
}
