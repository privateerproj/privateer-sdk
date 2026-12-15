package install

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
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
	// than the one pinned locally, and update does not attempt the release.
	// pvtr install would still try it, enforcing the pin against the real
	// signature; update leaves that choice to the user.
	UpdateStatusIdentityChanged = "identity-changed"
	// UpdateStatusFailed: the hub lookup or the install failed.
	UpdateStatusFailed = "failed"
)

// ErrUpdateFailed is returned by Update when at least one plugin could not be
// updated: its lookup or install failed, its signer identity changed, or an
// old version it replaced could not be pruned. The other plugins are still
// updated, and the report is written first.
var ErrUpdateFailed = errors.New("plugin update failed")

// UpdateOptions controls Update.
type UpdateOptions struct {
	// Plugins limits the update to these installed names; empty updates
	// every installed plugin.
	Plugins []string
	// DryRun reports what would be installed and pruned without changing
	// anything.
	DryRun bool
	// Prune removes the versions an update replaced, except any version a
	// target in the active config pins with its version key. Only the active
	// config's pins are seen, and Update refuses to run when that config was
	// found but could not be read.
	Prune bool
	// JSON prints the results as JSON instead of text.
	JSON bool
}

// UpdateResult is the outcome for one installed plugin.
type UpdateResult struct {
	Name string `json:"name"`
	// From is the installed version checked (the newest grc.store-sourced
	// version, or the latest installed version when none came from grc.store)
	// before the update.
	From string `json:"from"`
	// To is the version installed, or that would be with --dry-run. It is
	// empty when there is nothing newer to install.
	To     string `json:"to,omitempty"`
	Status string `json:"status"`
	// Reason explains a skipped, identity-changed or failed status. A failed
	// reason can carry text from the hub or the install, so the text report
	// prints it quoted, as outdated prints a lookup error.
	Reason string `json:"reason,omitempty"`
	// Pruned lists the old versions --prune removed, or would remove with
	// --dry-run.
	Pruned []string `json:"pruned,omitempty"`
	// Kept lists the old versions --prune kept because a target pins them.
	Kept []string `json:"kept,omitempty"`
	// PruneErrors describes each old version that could not be removed.
	PruneErrors []string `json:"pruneErrors,omitempty"`
	// ConfigPins lists the targets whose config pins a version older than To.
	// pvtr run keeps using the pinned version until the config changes.
	ConfigPins []ConfigPin `json:"configPins,omitempty"`
	// RetainedDefault is set when a higher-versioned install from another
	// source (such as GitHub Releases) remains installed after the update and
	// continues to be selected by unversioned `pvtr run`.
	RetainedDefault *RetainedDefault `json:"retainedDefault,omitempty"`
	// Warnings holds the warnings install printed for this plugin, such as a
	// release with no recorded index digest or a hub identity that differs
	// from the local pin, without their "Warning: " prefix. It is filled with
	// --json, where install's progress is not printed; the text report shows
	// them as install prints them.
	Warnings []string `json:"warnings,omitempty"`

	// coordinate is the grc.store coordinate the update installed. It is not
	// reported; prune uses it to remove only versions of the plugin that was
	// actually replaced, not same-name installs from another source.
	coordinate string
}

// ConfigPin is a target in the active config that pins a plugin version with
// its version key.
type ConfigPin struct {
	Target  string `json:"target"`
	Version string `json:"version"`
}

// RetainedDefault describes a newer install from another source that remains
// installed after a grc.store update and continues to be selected by
// unversioned `pvtr run` (targets that pin a version keep using their pinned
// version).
type RetainedDefault struct {
	Version string `json:"version"`
	Source  string `json:"source"`
	Note    string `json:"note"`
}

// failed reports whether the result makes Update return ErrUpdateFailed.
func (r UpdateResult) failed() bool {
	return r.Status == UpdateStatusFailed || r.Status == UpdateStatusIdentityChanged || len(r.PruneErrors) > 0
}

// updater holds what Update calls out to, so tests can replace the hub and
// the installer.
type updater struct {
	hub pluginDetailSource
	// install installs "<coordinate>@<version>" the way `pvtr install` does,
	// writing progress to w.
	install func(ctx context.Context, w io.Writer, arg string) error
	// uninstall removes "<name>@<version>" the way `pvtr uninstall` does.
	uninstall func(ctx context.Context, w io.Writer, arg string, opts UninstallOptions) error
}

// Update installs the newest grc.store release of each installed plugin that
// has one, or of the named plugins only. When a plugin has both grc.store and
// other-source installs (such as GitHub Releases), it checks and updates from
// the newest grc.store-sourced install. It decides what is out of date with
// the same lookup as Outdated, so the two agree, and installs through
// FromStore, so the signature, digest chain and the locally pinned signer
// identity are enforced as they are for `pvtr install`. A plugin whose
// declared identity on the hub no longer matches the local pin is not
// attempted. Install would warn and enforce the pin against the release's
// real signature, so a release still signed by the pinned identity would
// install; update does not decide that unattended, and leaves it to the user.
//
// It reads the active config for targets that pin a plugin version: pvtr run
// keeps using a pinned version after an update, so those targets are named in
// the report, and --prune keeps the versions they pin. --prune removes the
// other replaced versions through Uninstall, after the new release is
// installed.
//
// One plugin failing does not stop the others. Update writes a report to w
// and returns an error wrapping ErrUpdateFailed when any plugin failed. It
// also returns any report write error, even when the updates succeeded.
func Update(ctx context.Context, w io.Writer, opts UpdateOptions) error {
	return update(ctx, w, updater{hub: oci.NewClient(), install: FromStore, uninstall: UninstallContext}, opts)
}

func update(ctx context.Context, w io.Writer, u updater, opts UpdateOptions) error {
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

	// Install progress goes to w for the text report. JSON output must stay
	// parseable, so progress is captured there instead, and install's
	// warnings are kept on the result.
	var captured bytes.Buffer
	text := &updateReportWriter{out: w}
	var progress io.Writer = text
	if opts.JSON {
		progress = &captured
	}

	pins := configPins()
	results := make([]UpdateResult, 0, len(names))
	for _, name := range names {
		captured.Reset()
		r := updateOne(ctx, progress, u, entryToCheck(m, name), opts)
		if opts.JSON {
			r.Warnings = installWarnings(captured.String())
		}
		if r.Status == UpdateStatusUpdated || r.Status == UpdateStatusWouldUpdate {
			r.ConfigPins = olderPins(pins[name], r.To)
			if opts.Prune {
				prune(ctx, u, m, &r, pins[name], opts.DryRun)
			}
			r.RetainedDefault = retainedOtherDefault(m, r.Name, r.coordinate, r.To, opts.DryRun)
		}
		if !opts.JSON {
			writeUpdateResult(text, r)
		}
		results = append(results, r)
	}

	var outputErr error
	if opts.JSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		if err := enc.Encode(results); err != nil {
			outputErr = fmt.Errorf("writing JSON: %w", err)
		}
	} else {
		writeUpdateSummary(text, results, binDir, opts.DryRun)
		if text.err != nil {
			outputErr = fmt.Errorf("writing update report: %w", text.err)
		}
	}

	var failed []string
	for _, r := range results {
		if r.failed() {
			failed = append(failed, r.Name)
		}
	}
	if len(failed) > 0 {
		return errors.Join(fmt.Errorf("%w: %s", ErrUpdateFailed, strings.Join(failed, ", ")), outputErr)
	}
	return outputErr
}

// updateReportWriter records the first text write error while allowing the
// update loop and its best-effort progress reporting to continue.
type updateReportWriter struct {
	out io.Writer
	err error
}

func (w *updateReportWriter) Write(p []byte) (int, error) {
	n, err := w.out.Write(p)
	if w.err == nil {
		w.err = err
	}
	return n, err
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
	r.coordinate = o.coordinate
	if o.IdentityChanged {
		r.Status = UpdateStatusIdentityChanged
		r.Reason = fmt.Sprintf("grc.store now declares signer %s, but %s is pinned locally, so update does not attempt %s. pvtr install %s@%s still checks the release against your pin; verify the rotation with the publisher before re-pinning",
			hubText(o.HubIdentity), hubText(o.PinnedIdentity), o.Latest, o.coordinate, o.Latest)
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
	// --prune removes the old versions of entry.Name, and with them its
	// signer pin, so a nil error is not enough: the new version must be in
	// plugins.json under this name before the update counts.
	if err := installRecorded(entry.Name, o.Latest); err != nil {
		r.Status, r.Reason = UpdateStatusFailed, err.Error()
		return r
	}
	r.Status = UpdateStatusUpdated
	return r
}

// installRecorded reloads plugins.json and reports an error unless it records
// version of the plugin named name.
func installRecorded(name, version string) error {
	binDir := config.GetBinariesPath()
	m, err := manifest.Load(binDir)
	if err != nil {
		return fmt.Errorf("install finished, but plugins.json could not be read to confirm it: %w; old versions were left in place", err)
	}
	for _, p := range m.Versions(name) {
		if manifest.CompareVersions(p.Version, version) == 0 {
			return nil
		}
	}
	return fmt.Errorf("install finished, but plugins.json in %s records no %s@%s; old versions were left in place", binDir, name, version)
}

// installWarnings returns the "Warning: " lines of install's progress output,
// without the prefix.
func installWarnings(progress string) []string {
	var out []string
	for _, line := range strings.Split(progress, "\n") {
		if w, ok := strings.CutPrefix(line, "Warning: "); ok {
			out = append(out, w)
		}
	}
	return out
}

// configPins returns, for each plugin, the targets in the active config that
// pin a version of it, sorted by target name.
func configPins() map[string][]ConfigPin {
	targets := make([]string, 0)
	for target := range config.GetServices() {
		targets = append(targets, target)
	}
	sort.Strings(targets)
	pins := make(map[string][]ConfigPin)
	for _, target := range targets {
		plugin, version := config.GetServicePlugin(target), config.GetServiceVersion(target)
		if plugin != "" && version != "" {
			pins[plugin] = append(pins[plugin], ConfigPin{Target: target, Version: version})
		}
	}
	return pins
}

// olderPins returns the pins for a version older than to.
func olderPins(pins []ConfigPin, to string) []ConfigPin {
	var out []ConfigPin
	for _, p := range pins {
		if manifest.CompareVersions(p.Version, to) < 0 {
			out = append(out, p)
		}
	}
	return out
}

// pinsVersion reports whether a target pins version.
func pinsVersion(pins []ConfigPin, version string) bool {
	for _, p := range pins {
		if manifest.CompareVersions(p.Version, version) == 0 {
			return true
		}
	}
	return false
}

// retainedOtherDefault reports whether another-source install of name has a
// higher-ranked version than to under m.Latest(name) and will therefore continue
// to be selected by unversioned `pvtr run`.
func retainedOtherDefault(m *manifest.Manifest, name, coordinate, to string, dryRun bool) *RetainedDefault {
	if m == nil {
		return nil
	}
	// Simulate the post-update manifest entries for name using Manifest.Latest,
	// the same selector unversioned `pvtr run` uses in command/types.go.
	postUpdate := &manifest.Manifest{Plugins: map[string]manifest.Plugin{}}
	for _, p := range m.Versions(name) {
		postUpdate.Add(p)
	}
	postUpdate.Add(manifest.Plugin{Name: name, Version: to, Coordinate: coordinate})

	winner := postUpdate.Latest(name)
	if winner == nil || winner.Coordinate == coordinate {
		return nil
	}

	source := "other"
	fromSource := "another installation source (not from grc.store)"
	if winner.Coordinate != "" {
		source = winner.Coordinate
		fromSource = "grc.store coordinate " + winner.Coordinate
	}
	verb := "remains installed and is still"
	if dryRun {
		verb = "would remain installed and continue to be"
	}
	return &RetainedDefault{
		Version: winner.Version,
		Source:  source,
		Note: fmt.Sprintf("version %s from %s %s selected by unversioned pvtr run (targets that pin a version keep using their pinned version)",
			winner.Version, fromSource, verb),
	}
}

// prune removes the versions of r's plugin that were installed before the
// update (m is the manifest as loaded before any install), keeping the ones a
// target pins. Only entries recorded from the same grc.store coordinate count:
// a same-name install from another source (a GitHub Releases install, a legacy
// entry, a local binary) is a different plugin to the hub, and the update did
// not replace it. Each removal goes through Uninstall, so its manifest-first
// ordering and symlink-safe deletes apply; with dryRun it goes through
// Uninstall's dry run, so the same planning and containment checks decide
// what would be pruned, and a version the real run would refuse is reported
// as a prune error rather than listed. Uninstall's own output is dropped; the
// result reports each version.
func prune(ctx context.Context, u updater, m *manifest.Manifest, r *UpdateResult, pins []ConfigPin, dryRun bool) {
	for _, old := range m.FromCoordinate(r.coordinate) {
		switch {
		case manifest.CompareVersions(old.Version, r.To) == 0:
			// Already the new version; nothing to prune.
		case pinsVersion(pins, old.Version):
			r.Kept = append(r.Kept, old.Version)
		default:
			if err := u.uninstall(ctx, io.Discard, r.Name+"@"+old.Version, UninstallOptions{DryRun: dryRun}); err != nil {
				r.PruneErrors = append(r.PruneErrors, fmt.Sprintf("%s: %v", old.Version, err))
				continue
			}
			r.Pruned = append(r.Pruned, old.Version)
		}
	}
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
		_, _ = fmt.Fprintf(w, "Failed to update %s %s: %s\n", r.Name, r.From, hubText(r.Reason))
	}
	prunedVerb := "Pruned"
	if r.Status == UpdateStatusWouldUpdate {
		prunedVerb = "Would prune"
	}
	for _, v := range r.Pruned {
		_, _ = fmt.Fprintf(w, "  %s %s %s\n", prunedVerb, r.Name, v)
	}
	for _, v := range r.Kept {
		_, _ = fmt.Fprintf(w, "  Kept %s %s: a target in the config pins it\n", r.Name, v)
	}
	for _, e := range r.PruneErrors {
		_, _ = fmt.Fprintf(w, "  Could not prune %s %s\n", r.Name, e)
	}
	for _, p := range r.ConfigPins {
		_, _ = fmt.Fprintf(w, "  Note: target %q pins version %s, so pvtr run keeps using it; set its version to %s to use the update\n", p.Target, p.Version, r.To)
	}
	if r.RetainedDefault != nil {
		_, _ = fmt.Fprintf(w, "  Note: %s.\n", r.RetainedDefault.Note)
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
	pruned := 0
	for _, r := range results {
		pruned += len(r.Pruned)
	}
	oldVersions := "old versions"
	if pruned == 1 {
		oldVersions = "old version"
	}
	if dryRun {
		add(pruned, oldVersions+" to prune")
	} else {
		add(pruned, oldVersions+" pruned")
	}
	suffix := "."
	if dryRun {
		suffix = " (dry run, nothing changed)."
	}
	_, _ = fmt.Fprintf(w, "\n%s%s\n", strings.Join(parts, ", "), suffix)
}
