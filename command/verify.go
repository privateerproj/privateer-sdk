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
	"github.com/privateerproj/privateer-sdk/internal/install"
	"github.com/privateerproj/privateer-sdk/internal/manifest"
)

// Verify statuses. The values are part of `pvtr verify --json` output.
const (
	// VerifyStatusVerified: the binary matches the digest recorded at install.
	VerifyStatusVerified = "verified"
	// VerifyStatusUnrecorded: no digest was recorded (installed by an older
	// pvtr), so there is nothing to check the binary against.
	VerifyStatusUnrecorded = "unrecorded"
	// VerifyStatusModified: the binary does not match the recorded digest.
	VerifyStatusModified = "modified"
	// VerifyStatusMissing: the binary is not on disk.
	VerifyStatusMissing = "missing"
	// VerifyStatusRefused: require-signed-plugins refuses the entry.
	VerifyStatusRefused = "refused"
	// VerifyStatusError: the binary could not be checked.
	VerifyStatusError = "error"
)

// ErrVerifyFailed is returned by VerifyInstalledPlugins when at least one
// checked plugin is modified, missing, refused or could not be checked.
var ErrVerifyFailed = errors.New("plugin verification failed")

// VerifyOptions controls VerifyInstalledPlugins.
type VerifyOptions struct {
	// Plugins limits the check to these installed plugins, each a name (every
	// installed version) or name@version; empty checks every installed plugin.
	Plugins []string
	// JSON prints the results as JSON instead of a table.
	JSON bool
}

// VerifyResult is the outcome for one installed plugin version.
type VerifyResult struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	// Signed is true when plugins.json records a signature-verified install.
	Signed     bool   `json:"signed"`
	Status     string `json:"status"`
	BinaryPath string `json:"binaryPath"`
	// RecordedDigest is the digest plugins.json recorded at install, empty
	// when none was. ActualDigest is the sha256 digest verify computed for the
	// binary on disk, whatever the status: for a verified binary it equals
	// RecordedDigest, and for an unrecorded or refused one it is the only hash
	// on record. It is empty only when the binary could not be hashed: missing,
	// a directory, or unreadable.
	RecordedDigest string `json:"recordedDigest,omitempty"`
	ActualDigest   string `json:"actualDigest,omitempty"`
	// Message explains any status other than verified, with the fix.
	Message string `json:"message,omitempty"`
}

// Failed reports whether the result should fail verification.
func (r VerifyResult) Failed() bool {
	switch r.Status {
	case VerifyStatusVerified, VerifyStatusUnrecorded:
		return false
	default:
		return true
	}
}

// VerifyInstalledPlugins re-checks installed plugins against plugins.json
// without running them: each binary must be on disk and match the digest
// recorded at install, and each entry must pass require-signed-plugins when
// it is on. That is the check `pvtr run` applies just before it starts a
// plugin (verifyInstalledBinary), so a CI step can catch a modified or
// missing plugin before a run. Binaries resolving outside binaries-path
// (through a non-local binaryPath or a symlink) are hashed with
// manifest.DigestFile, matching `pvtr run`. It writes a report to w and returns
// an error wrapping ErrVerifyFailed when any plugin fails. It only reads.
//
// The recorded digests live in plugins.json next to the binaries, so this
// catches accidental or out-of-band changes to a binary, not someone who can
// also rewrite plugins.json.
func VerifyInstalledPlugins(w io.Writer, opts VerifyOptions) error {
	// An unreadable config would read as require-signed-plugins off.
	if err := install.EnsureConfigLoaded(); err != nil {
		return &ExitCodeError{Code: BadUsage, Err: err}
	}
	binDir := config.GetBinariesPath()
	m, err := manifest.Load(binDir)
	if err != nil {
		return fmt.Errorf("loading plugin manifest: %w", err)
	}
	entries, err := entriesToVerify(m, binDir, opts.Plugins)
	if err != nil {
		// A plugin named on the command line that is not installed is a
		// usage error, as it is for outdated and update.
		if errors.Is(err, install.ErrNotInstalled) {
			return &ExitCodeError{Code: BadUsage, Err: err}
		}
		return err
	}

	requireSigned := config.RequireSignedPlugins()
	results := make([]VerifyResult, 0, len(entries))
	if len(entries) > 0 {
		// Every binary is read through this root, so neither a recorded path
		// nor a symlink can make verify check a file outside binaries-path.
		root, err := os.OpenRoot(binDir)
		if err != nil {
			return fmt.Errorf("opening binaries-path: %w", err)
		}
		defer func() { _ = root.Close() }()
		for i := range entries {
			results = append(results, verifyEntry(&entries[i], binDir, root, requireSigned))
		}
	}

	if opts.JSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		if err := enc.Encode(results); err != nil {
			return &ExitCodeError{Code: InternalError, Err: fmt.Errorf("writing JSON: %w", err)}
		}
	} else {
		if err := writeVerifyTable(w, results, binDir, requireSigned); err != nil {
			return &ExitCodeError{Code: InternalError, Err: fmt.Errorf("writing verify output: %w", err)}
		}
	}

	var failed []string
	for _, r := range results {
		if r.Failed() {
			failed = append(failed, r.Name+"@"+r.Version)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("%w: %s", ErrVerifyFailed, strings.Join(failed, ", "))
	}
	return nil
}

// entriesToVerify returns the manifest entries to check, sorted by name and
// then by version (manifest.CompareVersions, so 1.9.0 comes before 1.10.0):
// the requested ones, or every installed entry.
func entriesToVerify(m *manifest.Manifest, binDir string, requested []string) ([]manifest.Plugin, error) {
	var out []manifest.Plugin
	if len(requested) == 0 {
		for _, p := range m.Plugins {
			out = append(out, p)
		}
	} else {
		seen := make(map[string]bool)
		for _, arg := range requested {
			arg = strings.TrimSpace(arg)
			name, version, pinned := strings.Cut(arg, "@")
			var matches []manifest.Plugin
			for _, p := range m.Plugins {
				if p.Name == name && (!pinned || manifest.CompareVersions(p.Version, version) == 0) {
					matches = append(matches, p)
				}
			}
			if len(matches) == 0 {
				if local := m.LocalName(name); local != "" {
					suggest := local
					if pinned {
						suggest += "@" + version
					}
					return nil, fmt.Errorf("%s is %w in %s; did you mean %s?", arg, install.ErrNotInstalled, binDir, suggest)
				}
				return nil, fmt.Errorf("%s is %w in %s", arg, install.ErrNotInstalled, binDir)
			}
			for _, p := range matches {
				if key := p.Name + "@" + p.Version; !seen[key] {
					seen[key] = true
					out = append(out, p)
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return manifest.CompareVersions(out[i].Version, out[j].Version) < 0
	})
	return out, nil
}

// verifyEntry applies the run-time checks to one entry, reading its binary
// through root (binaries-path) when it resolves inside it and falling back to
// manifest.DigestFile when it resolves outside binaries-path (matching pvtr run).
func verifyEntry(entry *manifest.Plugin, binDir string, root *os.Root, requireSigned bool) VerifyResult {
	r := VerifyResult{
		Name:       entry.Name,
		Version:    entry.Version,
		Signed:     entry.Signed(),
		BinaryPath: filepath.Join(binDir, entry.BinaryPath),

		RecordedDigest: entry.BinaryDigest,
	}
	ref := entry.Name + "@" + entry.Version

	// The check pvtr run makes just before it starts a plugin: policy, then
	// digest. Its typed errors say which part failed.
	var mismatch *digestMismatchError
	var failure *binaryCheckError
	digest := func(string) (string, error) {
		d, err := digestBinary(root, binDir, entry.BinaryPath)
		r.ActualDigest = d
		return d, err
	}
	switch err := checkInstalledBinary(entry, r.BinaryPath, requireSigned, digest); {
	case errors.As(err, &mismatch):
		r.ActualDigest = mismatch.got
		r.Status = VerifyStatusModified
		r.Message = fmt.Sprintf("%s binary at %s does not match the digest recorded at install (got %s, want %s); it may have been tampered with. pvtr run will refuse it: %s",
			ref, r.BinaryPath, mismatch.got, entry.BinaryDigest, reinstallHint(entry))
		return r
	case errors.As(err, &failure):
		r.Message = failure.reason
		switch failure.kind {
		case checkRefused:
			r.Status = VerifyStatusRefused
			// The policy refused it before hashing; hash it anyway so an
			// auditor gets the digest of what is on disk.
			r.ActualDigest, _ = digestBinary(root, binDir, entry.BinaryPath)
		case checkMissing:
			r.Status = VerifyStatusMissing
		default:
			r.Status = VerifyStatusError
		}
		return r
	case err != nil:
		r.Status = VerifyStatusError
		r.Message = err.Error()
		return r
	}

	// The run check has nothing to compare when no digest is recorded, so
	// check the binary is there, as pvtr run does when it resolves it.
	info, err := statBinary(root, binDir, entry.BinaryPath)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		r.Status = VerifyStatusMissing
		r.Message = fmt.Sprintf("%s binary is missing at %s; %s", ref, r.BinaryPath, reinstallHint(entry))
		return r
	case err != nil:
		r.Status = VerifyStatusError
		r.Message = fmt.Sprintf("cannot read %s binary: %v", ref, err)
		return r
	case info.IsDir():
		r.Status = VerifyStatusError
		r.Message = fmt.Sprintf("%s binary path %s is a directory; %s", ref, r.BinaryPath, reinstallHint(entry))
		return r
	}

	if entry.BinaryDigest == "" {
		r.Status = VerifyStatusUnrecorded
		r.ActualDigest, _ = digestBinary(root, binDir, entry.BinaryPath)
		r.Message = fmt.Sprintf("%s has no recorded binary digest (installed by an older pvtr), so it cannot be checked; %s to record one", ref, reinstallHint(entry))
		return r
	}
	// ActualDigest was set by the digest the check just compared.
	r.Status = VerifyStatusVerified
	return r
}

// errEscapesBinariesPath marks a symlink rejected by os.Root because it
// resolves outside binaries-path, so callers can fall back to manifest.DigestFile.
var errEscapesBinariesPath = errors.New("resolves outside binaries-path")

// statBinary stats rel through root when it stays inside binaries-path, or
// directly via os.Stat when binaryPath is non-local or escapes through a
// symlink (matching pvtr run).
func statBinary(root *os.Root, binDir, rel string) (fs.FileInfo, error) {
	if !filepath.IsLocal(rel) {
		return os.Stat(filepath.Join(binDir, rel))
	}
	info, err := statInRoot(root, binDir, rel)
	if errors.Is(err, errEscapesBinariesPath) {
		return os.Stat(filepath.Join(binDir, rel))
	}
	return info, err
}

// digestBinary hashes rel through root when it stays inside binaries-path, or
// directly with manifest.DigestFile when binaryPath is non-local or escapes
// through a symlink (matching pvtr run).
func digestBinary(root *os.Root, binDir, rel string) (string, error) {
	if !filepath.IsLocal(rel) {
		return digestOutsideRoot(filepath.Join(binDir, rel))
	}
	d, err := digestInRoot(root, binDir, rel)
	if errors.Is(err, errEscapesBinariesPath) {
		return digestOutsideRoot(filepath.Join(binDir, rel))
	}
	return d, err
}

func digestOutsideRoot(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("%s is a directory", path)
	}
	return manifest.DigestFile(path)
}

// statInRoot stats rel inside root, following symlinks only while they stay
// inside it. When root refuses a path that exists outside it, the binary or
// one of its parent directories is a symlink out of binaries-path, and the
// error wraps errEscapesBinariesPath so callers can match pvtr run.
func statInRoot(root *os.Root, binDir, rel string) (fs.FileInfo, error) {
	info, err := root.Stat(rel)
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		return info, err
	}
	if _, serr := os.Stat(filepath.Join(binDir, rel)); serr == nil {
		return nil, fmt.Errorf("%s %w through a symlink", filepath.Join(binDir, rel), errEscapesBinariesPath)
	}
	return nil, err
}

// digestInRoot opens rel inside root and hashes it with manifest.DigestReader,
// the code manifest.DigestFile uses for run, refusing a directory or a binary
// that resolves outside binaries-path.
func digestInRoot(root *os.Root, binDir, rel string) (string, error) {
	info, err := statInRoot(root, binDir, rel)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("%s is a directory", filepath.Join(binDir, rel))
	}
	f, err := root.Open(rel)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	return manifest.DigestReader(f)
}

// writeVerifyTable prints the results as tab-separated columns (the harness
// writer aligns them), a note for each result that needs attention, and a
// summary line.
func writeVerifyTable(w io.Writer, results []VerifyResult, binDir string, requireSigned bool) error {
	if len(results) == 0 {
		_, err := fmt.Fprintf(w, "No plugins are installed in %s.\n", binDir)
		return err
	}
	if _, err := fmt.Fprintln(w, "PLUGIN\tVERSION\tSIGNED\tSTATUS"); err != nil {
		return err
	}
	for _, r := range results {
		signed := "no"
		if r.Signed {
			signed = "yes"
		}
		if _, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", r.Name, r.Version, signed, r.Status); err != nil {
			return err
		}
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
		if _, err := fmt.Fprintln(w); err != nil {
			return err
		}
		for _, n := range notes {
			if _, err := fmt.Fprintln(w, n); err != nil {
				return err
			}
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
		summary += " Unsigned plugins are allowed; set require-signed-plugins to refuse them."
	}
	if _, err := fmt.Fprintln(w); err != nil {
		return err
	}
	_, err := fmt.Fprintln(w, summary)
	return err
}
