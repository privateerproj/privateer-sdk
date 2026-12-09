package install

import (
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
)

// UninstallOptions controls what Uninstall removes.
type UninstallOptions struct {
	// All removes every installed version when no version is given. Without
	// it, a plugin with more than one installed version is refused, so a bare
	// name cannot remove more than the user expects.
	All bool
	// DryRun reports what would be removed without changing anything.
	DryRun bool
}

// removal is one manifest entry Uninstall takes out, with the binary to delete.
type removal struct {
	entry manifest.Plugin
	// binary is the absolute path to delete, or "" when it must be kept
	// because another remaining entry uses the same file.
	binary string
}

// Uninstall removes an installed plugin: its manifest entry and its binary.
// arg is the plugin's installed name (the grc.store coordinate, or
// "local/<binary>" for --local installs), optionally with "@<version>".
//
// The manifest is updated first, under its lock, so it never points at a
// binary that is gone; files are deleted afterwards. A binary path is only
// deleted when it resolves inside the binaries directory, so a tampered
// manifest cannot make uninstall delete files elsewhere. Emptied version and
// plugin directories are removed too. Cached catalogs are kept, since other
// plugins may evaluate them.
func Uninstall(w io.Writer, arg string, opts UninstallOptions) error {
	name, version, err := parseUninstallArg(arg)
	if err != nil {
		return err
	}
	binDir := config.GetBinariesPath()

	var removals []removal
	var removedLast bool // no version of name is left installed
	plan := func(m *manifest.Manifest) error {
		removals, err = planUninstall(m, binDir, name, version, opts.All)
		if err != nil {
			return err
		}
		for _, r := range removals {
			m.RemoveVersion(r.entry.Name, r.entry.Version)
		}
		removedLast = len(installedVersions(m, name)) == 0
		return nil
	}

	if opts.DryRun {
		m, err := manifest.Load(binDir)
		if err != nil {
			return fmt.Errorf("loading plugin manifest: %w", err)
		}
		if err := plan(m); err != nil {
			return err
		}
		for _, r := range removals {
			_, _ = fmt.Fprintf(w, "Would remove %s %s%s\n", r.entry.Name, r.entry.Version, binaryNote(binDir, r))
		}
		return nil
	}

	if err := manifest.Update(binDir, plan); err != nil {
		return err
	}

	var errs []error
	for _, r := range removals {
		if r.binary != "" {
			if err := removeBinary(binDir, r.binary); err != nil {
				errs = append(errs, err)
			}
		}
		_, _ = fmt.Fprintf(w, "Removed %s %s%s\n", r.entry.Name, r.entry.Version, binaryNote(binDir, r))
	}
	if pin := droppedPin(removals); removedLast && pin != "" {
		_, _ = fmt.Fprintf(w, "The signer identity pinned for %s (%s) was removed with it; the next install trusts the identity grc.store reports.\n", name, pin)
	}
	return errors.Join(errs...)
}

// parseUninstallArg splits "<name>[@<version>]". The version is normalized the
// way install normalizes it, so "v1.4.0" matches a manifest entry "1.4.0".
func parseUninstallArg(arg string) (name, version string, err error) {
	arg = strings.TrimSpace(arg)
	name, version, pinned := strings.Cut(arg, "@")
	name = strings.TrimSpace(name)
	version = strings.TrimSpace(version)
	if name == "" || (pinned && version == "") {
		return "", "", fmt.Errorf("invalid plugin %q: use <namespace>/<plugin_id>[@<version>]", arg)
	}
	return name, version, nil
}

// planUninstall picks the manifest entries to remove for name (and version, if
// given) and the binaries that can be deleted with them.
func planUninstall(m *manifest.Manifest, binDir, name, version string, all bool) ([]removal, error) {
	var entries []manifest.Plugin
	if version != "" {
		entry := m.FindVersion(name, version)
		if entry == nil {
			entry = m.FindVersion(name, normalizeVersion(version))
		}
		if entry == nil {
			return nil, notInstalledError(m, binDir, name, version)
		}
		entries = []manifest.Plugin{*entry}
	} else {
		entries = installedVersions(m, name)
		if len(entries) == 0 {
			return nil, notInstalledError(m, binDir, name, "")
		}
		if len(entries) > 1 && !all {
			return nil, fmt.Errorf("%s has %d versions installed (%s); name one as %s@<version>, or pass --all to remove them all",
				name, len(entries), strings.Join(versionsOf(entries), ", "), name)
		}
	}

	removing := make(map[string]bool, len(entries))
	for _, e := range entries {
		removing[e.Name+"@"+e.Version] = true
	}
	// A binary still referenced by an entry that stays must not be deleted.
	kept := make(map[string]bool)
	for _, p := range m.Plugins {
		if !removing[p.Name+"@"+p.Version] {
			kept[filepath.Clean(p.BinaryPath)] = true
		}
	}

	removals := make([]removal, 0, len(entries))
	for _, e := range entries {
		r := removal{entry: e}
		if e.BinaryPath != "" && !kept[filepath.Clean(e.BinaryPath)] {
			path, err := binaryPathWithin(binDir, e.BinaryPath)
			if err != nil {
				return nil, fmt.Errorf("refusing to uninstall %s %s: %w", e.Name, e.Version, err)
			}
			r.binary = path
		}
		removals = append(removals, r)
	}
	return removals, nil
}

// installedVersions returns every manifest entry for name, sorted by version.
func installedVersions(m *manifest.Manifest, name string) []manifest.Plugin {
	var out []manifest.Plugin
	for _, p := range m.Plugins {
		if p.Name == name {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	return out
}

func versionsOf(entries []manifest.Plugin) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Version
	}
	return out
}

// notInstalledError says what is not installed and, when the name itself is
// installed, which versions are.
func notInstalledError(m *manifest.Manifest, binDir, name, version string) error {
	if version != "" {
		if have := installedVersions(m, name); len(have) > 0 {
			return fmt.Errorf("%s@%s is not installed in %s; installed versions: %s",
				name, version, binDir, strings.Join(versionsOf(have), ", "))
		}
		return fmt.Errorf("%s@%s is not installed in %s", name, version, binDir)
	}
	return fmt.Errorf("%s is not installed in %s", name, binDir)
}

// binaryPathWithin resolves a manifest binaryPath against binDir and rejects
// anything that lands outside it (an absolute path, or one using "..").
func binaryPathWithin(binDir, binaryPath string) (string, error) {
	if filepath.IsAbs(binaryPath) {
		return "", fmt.Errorf("binary path %q is absolute; expected a path inside %s", binaryPath, binDir)
	}
	root := filepath.Clean(binDir)
	full := filepath.Join(root, binaryPath)
	if !strings.HasPrefix(full, root+string(filepath.Separator)) {
		return "", fmt.Errorf("binary path %q escapes %s", binaryPath, binDir)
	}
	return full, nil
}

// removeBinary deletes path, treating an already-missing file as removed,
// then deletes any directories it leaves empty, up to but excluding binDir.
func removeBinary(binDir, path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("deleting %s: %w", path, err)
	}
	root := filepath.Clean(binDir)
	for dir := filepath.Dir(path); dir != root && strings.HasPrefix(dir, root+string(filepath.Separator)); dir = filepath.Dir(dir) {
		// os.Remove only removes an empty directory; stop at the first that
		// still holds something (another version, or a sibling plugin).
		if err := os.Remove(dir); err != nil {
			break
		}
	}
	return nil
}

// binaryNote describes what happens to a removal's binary, for the output.
func binaryNote(binDir string, r removal) string {
	if r.binary == "" {
		if r.entry.BinaryPath == "" {
			return ""
		}
		return " (binary kept: another installed entry uses it)"
	}
	rel, err := filepath.Rel(binDir, r.binary)
	if err != nil {
		rel = r.binary
	}
	return " (" + rel + ")"
}

// droppedPin returns the signer identity recorded on the removed entries, or
// "" when none has one. Uninstall reports it only when no version of the
// plugin is left, since then the pin leaves the manifest: it is the
// trust-on-first-use anchor install enforces on updates, so losing it is worth
// saying out loud.
func droppedPin(removals []removal) string {
	for _, r := range removals {
		if r.entry.SignerIdentity != "" {
			return r.entry.SignerIdentity
		}
	}
	return ""
}
