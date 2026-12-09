package install

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/internal/manifest"
	"github.com/privateerproj/privateer-sdk/internal/oci"
)

// Update statuses. The values are part of `pvtr update --json` output.
const (
	// UpdateStatusUpdated: the newer release was installed.
	UpdateStatusUpdated = "updated"
	// UpdateStatusWouldUpdate: --dry-run; the newer release would be installed.
	UpdateStatusWouldUpdate = "would-update"
	// UpdateStatusUpToDate: the latest installed version is the hub's latest.
	UpdateStatusUpToDate = "up-to-date"
	// UpdateStatusSkipped: not a grc.store plugin that update can act on (a
	// --local install, a GitHub Releases install, or a plugin no longer
	// published on the hub).
	UpdateStatusSkipped = "skipped"
	// UpdateStatusIdentityChanged: the hub declares a signer identity other
	// than the one pinned locally, so the update was not attempted.
	UpdateStatusIdentityChanged = "identity-changed"
	// UpdateStatusFailed: the hub lookup or the install failed.
	UpdateStatusFailed = "failed"
)

// ErrUpdateFailed is returned by Update when at least one plugin could not be
// updated: its lookup or install failed, or its signer identity changed. The
// other plugins are still updated, and the report is written first.
var ErrUpdateFailed = errors.New("plugin update failed")

// UpdateOptions controls Update.
type UpdateOptions struct {
	// Plugins limits the update to these installed names; empty updates
	// every installed plugin.
	Plugins []string
	// DryRun reports what would be installed without changing anything.
	DryRun bool
	// JSON prints the results as JSON instead of text.
	JSON bool
}

// UpdateResult is the outcome for one installed plugin.
type UpdateResult struct {
	Name string `json:"name"`
	// From is the latest version installed before the update.
	From string `json:"from"`
	// To is the version installed, or that would be with --dry-run. It is
	// empty when there is nothing newer to install.
	To     string `json:"to,omitempty"`
	Status string `json:"status"`
	// Reason explains a skipped, identity-changed or failed status.
	Reason string `json:"reason,omitempty"`
}

// failed reports whether the result makes Update return ErrUpdateFailed.
func (r UpdateResult) failed() bool {
	return r.Status == UpdateStatusFailed || r.Status == UpdateStatusIdentityChanged
}

// updater holds what Update calls out to, so tests can replace the hub and
// the installer.
type updater struct {
	hub pluginDetailSource
	// install installs "<coordinate>@<version>" the way `pvtr install` does,
	// writing progress to w.
	install func(ctx context.Context, w io.Writer, arg string) error
}

// Update installs the newest grc.store release of each installed plugin that
// has one, or of the named plugins only. It decides what is out of date with
// the same lookup as Outdated, so the two agree, and installs through
// FromStore, so the signature, digest chain and the locally pinned signer
// identity are enforced as they are for `pvtr install`. A plugin whose
// identity on the hub no longer matches the local pin is not attempted:
// install would refuse its new release, and accepting a rotated identity is
// left to the user.
//
// One plugin failing does not stop the others. Update writes a report to w
// and returns an error wrapping ErrUpdateFailed when any plugin failed.
func Update(ctx context.Context, w io.Writer, opts UpdateOptions) error {
	return update(ctx, w, updater{hub: oci.NewClient(), install: FromStore}, opts)
}

func update(ctx context.Context, w io.Writer, u updater, opts UpdateOptions) error {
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

	// Install progress goes to w for the text report. JSON output must stay
	// parseable, so progress is dropped there; the result says what happened.
	progress := w
	if opts.JSON {
		progress = io.Discard
	}

	results := make([]UpdateResult, 0, len(names))
	for _, name := range names {
		r := updateOne(ctx, progress, u, m.Latest(name), opts)
		if !opts.JSON {
			writeUpdateResult(w, r)
		}
		results = append(results, r)
	}

	if opts.JSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		if err := enc.Encode(results); err != nil {
			return fmt.Errorf("writing JSON: %w", err)
		}
	} else {
		writeUpdateSummary(w, results, binDir, opts.DryRun)
	}

	var failed []string
	for _, r := range results {
		if r.failed() {
			failed = append(failed, r.Name)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("%w: %s", ErrUpdateFailed, strings.Join(failed, ", "))
	}
	return nil
}

// updateOne looks up one installed plugin and installs its newer release.
func updateOne(ctx context.Context, w io.Writer, u updater, entry *manifest.Plugin, opts UpdateOptions) UpdateResult {
	o := checkOutdated(ctx, u.hub, entry)
	r := UpdateResult{Name: entry.Name, From: entry.Version}

	switch o.Status {
	case StatusLocal:
		r.Status, r.Reason = UpdateStatusSkipped, "installed with --local; reinstall it from its binary to change it"
		return r
	case StatusNotFromHub:
		r.Status, r.Reason = UpdateStatusSkipped, "not installed from grc.store"
		return r
	case StatusNotOnHub:
		r.Status, r.Reason = UpdateStatusSkipped, "not published on grc.store"
		return r
	case StatusError:
		r.Status, r.Reason = UpdateStatusFailed, "could not check grc.store: "+o.Error
		return r
	case StatusUpToDate:
		r.Status = UpdateStatusUpToDate
		return r
	}

	r.To = o.Latest
	if o.IdentityChanged {
		r.Status = UpdateStatusIdentityChanged
		r.Reason = fmt.Sprintf("grc.store now declares signer %s, but %s is pinned locally, so install would refuse %s; verify the rotation with the publisher before re-pinning",
			hubText(o.HubIdentity), hubText(o.PinnedIdentity), o.Latest)
		return r
	}
	if opts.DryRun {
		r.Status = UpdateStatusWouldUpdate
		return r
	}
	if err := u.install(ctx, w, o.coordinate+"@"+o.Latest); err != nil {
		r.Status, r.Reason = UpdateStatusFailed, err.Error()
		return r
	}
	r.Status = UpdateStatusUpdated
	return r
}

// writeUpdateResult prints one plugin's outcome as it completes, so it lands
// next to that plugin's install progress.
func writeUpdateResult(w io.Writer, r UpdateResult) {
	switch r.Status {
	case UpdateStatusUpdated:
		_, _ = fmt.Fprintf(w, "Updated %s %s -> %s\n", r.Name, r.From, r.To)
	case UpdateStatusWouldUpdate:
		_, _ = fmt.Fprintf(w, "Would update %s %s -> %s\n", r.Name, r.From, r.To)
	case UpdateStatusUpToDate:
		_, _ = fmt.Fprintf(w, "%s %s is up to date\n", r.Name, r.From)
	case UpdateStatusSkipped:
		_, _ = fmt.Fprintf(w, "Skipped %s %s: %s\n", r.Name, r.From, r.Reason)
	case UpdateStatusIdentityChanged:
		_, _ = fmt.Fprintf(w, "Not updating %s %s: %s\n", r.Name, r.From, r.Reason)
	case UpdateStatusFailed:
		_, _ = fmt.Fprintf(w, "Failed to update %s %s: %s\n", r.Name, r.From, r.Reason)
	}
}

// writeUpdateSummary prints a one-line count of the outcomes.
func writeUpdateSummary(w io.Writer, results []UpdateResult, binDir string, dryRun bool) {
	if len(results) == 0 {
		_, _ = fmt.Fprintf(w, "No plugins installed in %s.\n", binDir)
		return
	}
	counts := map[string]int{}
	for _, r := range results {
		counts[r.Status]++
	}
	parts := []string{}
	add := func(n int, label string) {
		if n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, label))
		}
	}
	if dryRun {
		add(counts[UpdateStatusWouldUpdate], "to update")
	} else {
		add(counts[UpdateStatusUpdated], "updated")
	}
	add(counts[UpdateStatusUpToDate], "up to date")
	add(counts[UpdateStatusSkipped], "skipped")
	add(counts[UpdateStatusIdentityChanged]+counts[UpdateStatusFailed], "failed")
	suffix := "."
	if dryRun {
		suffix = " (dry run, nothing changed)."
	}
	_, _ = fmt.Fprintf(w, "\n%s%s\n", strings.Join(parts, ", "), suffix)
}
