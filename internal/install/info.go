package install

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/internal/manifest"
	"github.com/privateerproj/privateer-sdk/internal/oci"
)

// InfoOptions controls Info.
type InfoOptions struct {
	// JSON prints the report as JSON instead of text.
	JSON bool
}

// PluginInfo is what Info reports for one grc.store plugin: the hub's record
// next to what is installed locally. Its JSON form is the output of
// `pvtr info --json`.
type PluginInfo struct {
	Coordinate string `json:"coordinate"`
	Hub        string `json:"hub"`
	// Published is false when the hub has no plugin at Coordinate. The local
	// fields are still filled in, so an installed plugin that was removed from
	// the hub is reported rather than hidden.
	Published      bool          `json:"published"`
	LatestVersion  string        `json:"latestVersion,omitempty"`
	SignerIdentity string        `json:"signerIdentity,omitempty"`
	Releases       []InfoRelease `json:"releases"`
	Installed      []InfoInstall `json:"installed"`
	// PinnedIdentity is the signer identity pvtr install enforces for the
	// coordinate, and PinnedFrom the installed entry ("name@version") it comes
	// from. Install takes the pin from the newest entry with the coordinate's
	// name, which can be one of OtherInstalls.
	PinnedIdentity string         `json:"pinnedIdentity,omitempty"`
	PinnedFrom     string         `json:"pinnedFrom,omitempty"`
	Identity       IdentityStatus `json:"identity"`
	// UpdateAvailable is true when the hub's latest version is newer than the
	// newest installed one.
	UpdateAvailable bool `json:"updateAvailable"`
	// OtherInstalls lists installed entries with the same name that did not
	// come from grc.store (no coordinate), such as GitHub Releases installs.
	// They are a different plugin as far as the hub is concerned.
	OtherInstalls []string `json:"otherInstalls,omitempty"`
}

// InfoRelease is one published release.
type InfoRelease struct {
	Version     string `json:"version"`
	Signed      bool   `json:"signed"`
	IndexDigest string `json:"indexDigest,omitempty"`
	Installed   bool   `json:"installed"`
}

// InfoInstall is one installed version of the plugin.
type InfoInstall struct {
	Version string `json:"version"`
	// Signed is true when plugins.json records a signature-verified install.
	Signed bool `json:"signed"`
	// Published is true when the version is in the hub's release list. It is
	// false when the hub no longer lists it, and when the hub has no record of
	// the plugin at all, so it never disagrees with the report's Published.
	Published bool `json:"published"`
}

// IdentityStatus compares the hub's declared signer identity with the one
// pinned locally at first install.
type IdentityStatus string

// IdentityStatus values. They are part of `pvtr info --json` output.
const (
	IdentityMatch         IdentityStatus = "match"
	IdentityChanged       IdentityStatus = "changed"
	IdentityNotInstalled  IdentityStatus = "not-installed"
	IdentityNotPinned     IdentityStatus = "not-pinned"
	IdentityHubUndeclared IdentityStatus = "hub-undeclared"
	// IdentityNotPublished is a local pin with no hub record to compare it
	// with, because the hub has no plugin at the coordinate.
	IdentityNotPublished IdentityStatus = "not-published"
)

// ErrNotPublished is returned by Info when the hub has no plugin at the
// coordinate. The report is still written first.
var ErrNotPublished = errors.New("not published on grc.store")

// ErrInvalidArgument marks an error in the argument Info was given, such as
// a malformed coordinate or one with a version, so a caller can tell it from
// a lookup failure with errors.Is. The error's message is unchanged.
var ErrInvalidArgument = errors.New("invalid argument")

// invalidArgument wraps err so errors.Is matches both err and
// ErrInvalidArgument, keeping err's message as the whole message.
type invalidArgument struct{ err error }

func (e invalidArgument) Error() string   { return e.err.Error() }
func (e invalidArgument) Unwrap() []error { return []error{e.err, ErrInvalidArgument} }

// Info writes what grc.store publishes for one plugin coordinate, and how it
// relates to what is installed: installed versions, the pinned signer
// identity, and whether an update is available. It only reads.
func Info(ctx context.Context, w io.Writer, arg string, opts InfoOptions) error {
	return info(ctx, w, oci.NewClient(), oci.HubURL(), arg, opts)
}

func info(ctx context.Context, w io.Writer, hub pluginDetailSource, hubURL, arg string, opts InfoOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := EnsureConfigLoaded(); err != nil {
		return err
	}
	namespace, pluginID, version, err := parseCoordinate(arg)
	if err != nil {
		return invalidArgument{err}
	}
	if version != "" {
		return invalidArgument{fmt.Errorf("pvtr info takes a plugin, not a version: use %s/%s", namespace, pluginID)}
	}
	coordinate := namespace + "/" + pluginID

	binDir := config.GetBinariesPath()
	m, err := manifest.Load(binDir)
	if err != nil {
		return fmt.Errorf("loading plugin manifest: %w", err)
	}

	detail, err := hub.GetPluginDetails(ctx, namespace, pluginID)
	if err != nil && !errors.Is(err, oci.ErrPluginNotFound) {
		return fmt.Errorf("looking up %s on grc.store: %w", coordinate, err)
	}
	report, err := buildPluginInfo(coordinate, hubURL, detail, m)
	if err != nil {
		return err
	}

	if opts.JSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			return fmt.Errorf("writing JSON: %w", err)
		}
	} else {
		var text strings.Builder
		writePluginInfo(&text, report)
		if _, err := io.WriteString(w, text.String()); err != nil {
			return fmt.Errorf("writing output: %w", err)
		}
	}

	if !report.Published {
		return fmt.Errorf("%s is %w (%s)", coordinate, ErrNotPublished, hubURL)
	}
	return nil
}

// buildPluginInfo combines the hub's record (nil when the hub has none) with
// the manifest's entries for the coordinate.
func buildPluginInfo(coordinate, hubURL string, detail *oci.PluginDetail, m *manifest.Manifest) (PluginInfo, error) {
	report := PluginInfo{
		Coordinate: coordinate,
		Hub:        hubURL,
		Releases:   []InfoRelease{},
		Installed:  []InfoInstall{},
	}

	// Newest first.
	installed := m.FromCoordinate(coordinate)
	slices.Reverse(installed)
	for _, p := range m.Versions(coordinate) {
		if p.Coordinate == "" {
			report.OtherInstalls = append(report.OtherInstalls, p.Name+"@"+p.Version)
		}
	}

	if detail != nil {
		// Hub versions are printed, and the latest one into a command the
		// user is told to run, so a record whose versions are not semver is
		// refused rather than shown. The hub URL is configurable.
		if detail.LatestVersion != "" && !isSemver(detail.LatestVersion) {
			return report, fmt.Errorf("grc.store returned a latest version for %s that is not valid semver: %s", coordinate, hubText(detail.LatestVersion))
		}
		for _, r := range detail.Releases {
			if !isSemver(r.Version) {
				return report, fmt.Errorf("grc.store returned a release of %s that is not valid semver: %s", coordinate, hubText(r.Version))
			}
		}
		report.Published = true
		report.LatestVersion = detail.LatestVersion
		report.SignerIdentity = detail.SignerIdentity
		for _, r := range detail.Releases {
			report.Releases = append(report.Releases, InfoRelease{
				Version:     r.Version,
				Signed:      r.Signed,
				IndexDigest: r.IndexDigest,
				Installed:   hasInstalledVersion(installed, r.Version),
			})
		}
		sort.SliceStable(report.Releases, func(i, j int) bool {
			return manifest.CompareVersions(report.Releases[i].Version, report.Releases[j].Version) > 0
		})
	}

	for _, p := range installed {
		report.Installed = append(report.Installed, InfoInstall{
			Version:   p.Version,
			Signed:    p.Signed(),
			Published: detail != nil && hasRelease(detail, p.Version),
		})
	}

	// Read the pin the way install does, so info never reports a pin that
	// install would not enforce, or misses one it would.
	if pin := pinEntry(m, coordinate); pin != nil && pin.SignerIdentity != "" {
		report.PinnedIdentity = pin.SignerIdentity
		report.PinnedFrom = pin.Name + "@" + pin.Version
	}
	switch {
	case report.PinnedIdentity == "" && len(installed) == 0:
		report.Identity = IdentityNotInstalled
	case report.PinnedIdentity == "":
		report.Identity = IdentityNotPinned
	case !report.Published:
		report.Identity = IdentityNotPublished
	case report.SignerIdentity == "":
		report.Identity = IdentityHubUndeclared
	case report.PinnedIdentity == report.SignerIdentity:
		report.Identity = IdentityMatch
	default:
		report.Identity = IdentityChanged
	}

	report.UpdateAvailable = len(installed) > 0 && report.LatestVersion != "" &&
		manifest.CompareVersions(report.LatestVersion, installed[0].Version) > 0
	return report, nil
}

func hasInstalledVersion(installed []manifest.Plugin, version string) bool {
	for _, p := range installed {
		if normalizeVersion(p.Version) == normalizeVersion(version) {
			return true
		}
	}
	return false
}

// writePluginInfo prints the report as text. Values from the hub other than
// semver versions are quoted, so control characters such as ANSI escapes are
// shown escaped.
func writePluginInfo(w io.Writer, r PluginInfo) {
	_, _ = fmt.Fprintf(w, "Plugin:    %s\n", r.Coordinate)
	_, _ = fmt.Fprintf(w, "Hub:       %s\n", r.Hub)
	if !r.Published {
		_, _ = fmt.Fprintf(w, "Status:    not published on this hub\n")
	} else {
		latest := r.LatestVersion
		if latest == "" {
			latest = "-"
		}
		_, _ = fmt.Fprintf(w, "Latest:    %s\n", latest)
		signer := "(none declared)"
		if r.SignerIdentity != "" {
			signer = hubText(r.SignerIdentity)
		}
		_, _ = fmt.Fprintf(w, "Signer:    %s\n", signer)
	}

	if r.Published {
		_, _ = fmt.Fprintln(w)
		if len(r.Releases) == 0 {
			_, _ = fmt.Fprintln(w, "No releases are published.")
		} else {
			_, _ = fmt.Fprintln(w, "VERSION\tSIGNED\tINSTALLED")
			for _, rel := range r.Releases {
				_, _ = fmt.Fprintf(w, "%s\t%s\t%s\n", rel.Version, yesNo(rel.Signed), yesNo(rel.Installed))
			}
		}
	}

	_, _ = fmt.Fprintln(w)
	if len(r.Installed) == 0 {
		_, _ = fmt.Fprintf(w, "Not installed. Install it with: pvtr install %s\n", r.Coordinate)
		if r.PinnedIdentity != "" {
			_, _ = fmt.Fprintf(w, "Pinned:    %s, from %s\n", identityText(r), r.PinnedFrom)
		}
	} else {
		versions := make([]string, 0, len(r.Installed))
		for _, in := range r.Installed {
			versions = append(versions, in.Version)
		}
		_, _ = fmt.Fprintf(w, "Installed: %s\n", strings.Join(versions, ", "))
		pinned := identityText(r)
		if r.PinnedIdentity != "" && r.PinnedFrom != r.Coordinate+"@"+r.Installed[0].Version {
			pinned += ", from " + r.PinnedFrom
		}
		_, _ = fmt.Fprintf(w, "Pinned:    %s\n", pinned)
		if r.UpdateAvailable {
			_, _ = fmt.Fprintf(w, "Update available: pvtr install %s@%s\n", r.Coordinate, r.LatestVersion)
		}
		for _, in := range r.Installed {
			// Without a hub record the status line already says so; one note
			// per version would only repeat it.
			if r.Published && !in.Published {
				_, _ = fmt.Fprintf(w, "Installed version %s is no longer published on grc.store.\n", in.Version)
			}
		}
	}
	for _, other := range r.OtherInstalls {
		_, _ = fmt.Fprintf(w, "%s is also installed, but not from grc.store, so it is a different plugin to the hub.\n", other)
	}
}

func identityText(r PluginInfo) string {
	switch r.Identity {
	case IdentityMatch:
		return hubText(r.PinnedIdentity) + " (matches the hub)"
	case IdentityChanged:
		return hubText(r.PinnedIdentity) + "; the hub now declares " + hubText(r.SignerIdentity) +
			". Install will enforce your pinned identity, so verify the rotation with the publisher before re-pinning"
	case IdentityHubUndeclared:
		return hubText(r.PinnedIdentity) + " (the hub declares no identity to compare with)"
	case IdentityNotPublished:
		return hubText(r.PinnedIdentity) + " (the hub has no record of this plugin to compare with)"
	default:
		return "none (installed without a signer pin)"
	}
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}
