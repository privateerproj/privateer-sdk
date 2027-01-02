package install

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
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
	// binary is the path to delete, relative to the binaries directory, or
	// "" when it must be kept because another remaining entry uses the same
	// file.
	binary string
}

// Uninstall removes an installed plugin: its manifest entry and its binary.
// arg is the plugin's installed name (the grc.store coordinate, or
// "local/<binary>" for --local installs), optionally with "@<version>".
//
// It refuses to run when the active config could not be read: viper would be
// empty, binaries-path would fall back to the default store, and a same-named
// plugin there would be removed instead of the one the config names.
//
// The manifest is updated first so it never points at a binary that is gone.
// The lock stays held until its files have been deleted. A binary path is only
// deleted when it resolves inside the binaries directory, so a tampered
// manifest cannot make uninstall delete files elsewhere; deletes go through an
// os.Root on the binaries directory, so a symlink inside it cannot send them
// outside either. Emptied version and plugin directories are removed too, but
// never a symlinked one. Cached catalogs are kept, since other plugins may
// evaluate them.
func Uninstall(w io.Writer, arg string, opts UninstallOptions) error {
	return UninstallContext(context.Background(), w, arg, opts)
}

// UninstallContext gives command callers cancellation while waiting for the
// store lock. After a removal commits, its file cleanup runs to completion.
func UninstallContext(ctx context.Context, w io.Writer, arg string, opts UninstallOptions) error {
	if err := EnsureConfigLoaded(); err != nil {
		return err
	}
	name, version, err := parseUninstallArg(arg)
	if err != nil {
		return err
	}
	binDir := config.GetBinariesPath()
	root, err := openBinariesDir(binDir)
	if err != nil {
		return err
	}
	if root != nil {
		defer func() { _ = root.Close() }()
	}

	if opts.DryRun {
		m, err := manifest.Load(binDir)
		if err != nil {
			return fmt.Errorf("loading plugin manifest: %w", err)
		}
		removals, err := planUninstall(m, root, binDir, name, version, opts.All)
		if err != nil {
			return err
		}
		for _, r := range removals {
			_, _ = fmt.Fprintf(w, "Would remove %s %s%s\n", r.entry.Name, r.entry.Version, binaryNote(r))
		}
		return nil
	}
	if root == nil {
		return notInstalledError(&manifest.Manifest{}, binDir, name, version)
	}

	var removals []removal
	var removedLast bool
	err = manifest.WithWriteLock(ctx, binDir, func(m *manifest.Manifest) error {
		planned, err := planUninstall(m, root, binDir, name, version, opts.All)
		if err != nil {
			return err
		}
		committed, err := commitRemovals(m, root, binDir, planned)
		if committed {
			removals = planned
			removedLast = len(m.Versions(name)) == 0
		}
		return err
	})
	for _, r := range removals {
		_, _ = fmt.Fprintf(w, "Removed %s %s%s\n", r.entry.Name, r.entry.Version, binaryNote(r))
	}
	if pin := droppedPin(removals); removedLast && pin != "" {
		_, _ = fmt.Fprintf(w, "The signer identity pinned for %s (%s) was removed with it; the next install trusts the identity grc.store reports.\n", name, pin)
	}
	return err
}

// commitRemovals publishes the manifest before deleting files. The caller
// holds the store write lock. Restore the in-memory entries on a save failure
// so a caller pruning several versions can continue from the persisted state.
func commitRemovals(m *manifest.Manifest, root *os.Root, binDir string, removals []removal) (bool, error) {
	for _, r := range removals {
		m.RemoveVersion(r.entry.Name, r.entry.Version)
	}
	if err := m.Save(binDir); err != nil {
		for _, r := range removals {
			m.Add(r.entry)
		}
		return false, err
	}
	var errs []error
	for _, r := range removals {
		if r.binary != "" {
			if err := removeBinary(root, r.binary); err != nil {
				errs = append(errs, fmt.Errorf("deleting %s: %w", filepath.Join(binDir, r.binary), err))
			}
		}
	}
	return true, errors.Join(errs...)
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
// given) and the binaries that can be deleted with them. root is the binaries
// directory opened as an os.Root, or nil when it does not exist.
func planUninstall(m *manifest.Manifest, root *os.Root, binDir, name, version string, all bool) ([]removal, error) {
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
		entries = m.Versions(name)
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
			rel, err := deletablePath(root, binDir, e.BinaryPath)
			if err != nil {
				return nil, fmt.Errorf("refusing to uninstall %s %s: %w", e.Name, e.Version, err)
			}
			r.binary = rel
		}
		removals = append(removals, r)
	}
	return removals, nil
}

func versionsOf(entries []manifest.Plugin) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Version
	}
	return out
}

// notInstalledError says what is not installed and, when the name itself is
// installed, which versions are. A bare name that is installed as
// local/<name> gets that name suggested.
func notInstalledError(m *manifest.Manifest, binDir, name, version string) error {
	if local := m.LocalName(name); local != "" {
		arg, suggest := name, local
		if version != "" {
			arg, suggest = name+"@"+version, local+"@"+version
		}
		return fmt.Errorf("%s is %w in %s; did you mean %s?", arg, ErrNotInstalled, binDir, suggest)
	}
	if version != "" {
		if have := m.Versions(name); len(have) > 0 {
			return fmt.Errorf("%s@%s is %w in %s; installed versions: %s",
				name, version, ErrNotInstalled, binDir, strings.Join(versionsOf(have), ", "))
		}
		return fmt.Errorf("%s@%s is %w in %s", name, version, ErrNotInstalled, binDir)
	}
	return fmt.Errorf("%s is %w in %s", name, ErrNotInstalled, binDir)
}

// deletablePath checks a manifest binaryPath before anything changes: it
// must name a path inside binDir (pathInBinariesDir), and, looked up through
// root, must not cross a symlink that leads out of binDir. A binary that is
// already gone is fine; uninstall then only drops the manifest entry. It
// returns the path relative to binDir.
func deletablePath(root *os.Root, binDir, binaryPath string) (string, error) {
	rel, err := pathInBinariesDir(binDir, binaryPath)
	if err != nil {
		return "", err
	}
	if root == nil {
		return rel, nil
	}
	if _, err := root.Lstat(rel); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("binary path %q does not stay inside %s: %w", binaryPath, binDir, err)
	}
	return rel, nil
}

// removeBinary deletes rel inside root, treating an already-missing file as
// removed, then deletes the directories it leaves empty, up to but excluding
// the root. Going through root keeps every delete inside the binaries
// directory: a parent that is a symlink out of it makes Remove fail instead of
// following it. The cleanup stops at the first directory that is not a plain
// directory, so it never deletes a symlink that other plugins are reached
// through.
func removeBinary(root *os.Root, rel string) error {
	if err := root.Remove(rel); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for dir := filepath.Dir(rel); dir != "."; dir = filepath.Dir(dir) {
		info, err := root.Lstat(dir)
		if err != nil || !info.IsDir() {
			break
		}
		// Remove only removes an empty directory; stop at the first that
		// still holds something (another version, or a sibling plugin).
		if err := root.Remove(dir); err != nil {
			break
		}
	}
	return nil
}

// binaryNote describes what happens to a removal's binary, for the output.
func binaryNote(r removal) string {
	if r.binary == "" {
		if r.entry.BinaryPath == "" {
			return ""
		}
		return " (binary kept: another installed entry uses it)"
	}
	return " (" + r.binary + ")"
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
