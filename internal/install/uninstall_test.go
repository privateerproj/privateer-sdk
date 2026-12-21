package install

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/configload"
	"github.com/privateerproj/privateer-sdk/internal/manifest"
)

const testPin = "keyless:https://token.actions.githubusercontent.com#.github/workflows/release.yml"

// setupInstalled points binaries-path at a temp dir holding the given
// manifest entries, creating each entry's binary unless skipBinary says not to.
func setupInstalled(t *testing.T, entries []manifest.Plugin, skipBinary ...string) string {
	t.Helper()
	t.Cleanup(viper.Reset)
	binDir := t.TempDir()
	viper.Set("binaries-path", binDir)

	m := &manifest.Manifest{Plugins: map[string]manifest.Plugin{}}
	for _, e := range entries {
		m.Add(e)
		skip := e.BinaryPath == "" || filepath.IsAbs(e.BinaryPath) || strings.Contains(e.BinaryPath, "..")
		for _, s := range skipBinary {
			skip = skip || s == e.BinaryPath
		}
		if !skip {
			writeTestFile(t, filepath.Join(binDir, e.BinaryPath), "#!/bin/sh\n")
		}
	}
	if err := m.Save(binDir); err != nil {
		t.Fatalf("saving manifest: %v", err)
	}
	return binDir
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatalf("write: %v", err)
	}
}

// grcEntry is a grc.store install at the layout install uses.
func grcEntry(coordinate, version string) manifest.Plugin {
	return manifest.Plugin{
		Name:           coordinate,
		Version:        version,
		BinaryPath:     filepath.Join(coordinate, version, "scanner"),
		Coordinate:     coordinate,
		SignerIdentity: testPin,
	}
}

func installedKeys(t *testing.T, binDir string) []string {
	t.Helper()
	m, err := manifest.Load(binDir)
	if err != nil {
		t.Fatalf("loading manifest: %v", err)
	}
	var keys []string
	for _, p := range m.Plugins {
		keys = append(keys, p.Name+"@"+p.Version)
	}
	return sortedStrings(keys)
}

func sortedStrings(s []string) []string {
	out := append([]string(nil), s...)
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// A config that failed to load leaves viper empty, so binaries-path falls back
// to the default store and uninstall would remove a same-named plugin from the
// wrong place. It must refuse instead, as install, update, verify and list do.
func TestUninstall_RefusesAConfigThatDidNotLoad(t *testing.T) {
	for _, tt := range []struct {
		name string
		opts UninstallOptions
	}{
		{name: "remove"},
		{name: "dry run", opts: UninstallOptions{DryRun: true}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			binDir := setupInstalled(t, []manifest.Plugin{grcEntry("acme/scanner", "1.0.0")})
			t.Cleanup(func() { configload.Record(nil) })
			loadErr := errors.New("parse error")
			configload.Record(loadErr)

			err := Uninstall(io.Discard, "acme/scanner", tt.opts)
			if err == nil {
				t.Fatal("Uninstall accepted a config that did not load")
			}
			if !errors.Is(err, ErrConfigUnreadable) || !errors.Is(err, loadErr) {
				t.Errorf("error = %v, want it to match ErrConfigUnreadable and the load error", err)
			}
			if got := installedKeys(t, binDir); strings.Join(got, ",") != "acme/scanner@1.0.0" {
				t.Errorf("remaining entries = %v; nothing should have been removed", got)
			}
		})
	}
}

func TestUninstall_SingleVersion(t *testing.T) {
	binDir := setupInstalled(t, []manifest.Plugin{grcEntry("acme/scanner", "1.0.0"), grcEntry("acme/other", "2.0.0")})

	var out bytes.Buffer
	if err := Uninstall(&out, "acme/scanner", UninstallOptions{}); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}

	if got := installedKeys(t, binDir); strings.Join(got, ",") != "acme/other@2.0.0" {
		t.Errorf("remaining entries = %v", got)
	}
	// The binary and the directories it leaves empty are gone, up to binDir.
	for _, gone := range []string{"acme/scanner/1.0.0/scanner", "acme/scanner/1.0.0", "acme/scanner"} {
		if exists(filepath.Join(binDir, gone)) {
			t.Errorf("expected %s to be removed", gone)
		}
	}
	for _, kept := range []string{"acme", "acme/other/2.0.0/scanner"} {
		if !exists(filepath.Join(binDir, kept)) {
			t.Errorf("expected %s to be kept", kept)
		}
	}
	for _, want := range []string{
		"Removed acme/scanner 1.0.0 (" + filepath.Join("acme", "scanner", "1.0.0", "scanner") + ")",
		"The signer identity pinned for acme/scanner (" + testPin + ") was removed",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("expected output to contain %q, got:\n%s", want, out.String())
		}
	}
}

func TestUninstall_OneOfSeveralVersionsKeepsPin(t *testing.T) {
	binDir := setupInstalled(t, []manifest.Plugin{grcEntry("acme/scanner", "1.0.0"), grcEntry("acme/scanner", "1.1.0")})

	var out bytes.Buffer
	if err := Uninstall(&out, "acme/scanner@v1.0.0", UninstallOptions{}); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}

	if got := installedKeys(t, binDir); strings.Join(got, ",") != "acme/scanner@1.1.0" {
		t.Errorf("remaining entries = %v", got)
	}
	if exists(filepath.Join(binDir, "acme/scanner/1.0.0")) {
		t.Error("expected the 1.0.0 directory to be removed")
	}
	if !exists(filepath.Join(binDir, "acme/scanner/1.1.0/scanner")) {
		t.Error("expected the 1.1.0 binary to be kept")
	}
	// Another version still carries the pin, so it is not lost.
	if strings.Contains(out.String(), "signer identity") {
		t.Errorf("expected no pin note while a version remains, got:\n%s", out.String())
	}
}

func TestUninstall_SeveralVersionsNeedAll(t *testing.T) {
	binDir := setupInstalled(t, []manifest.Plugin{grcEntry("acme/scanner", "1.0.0"), grcEntry("acme/scanner", "1.1.0")})

	err := Uninstall(&bytes.Buffer{}, "acme/scanner", UninstallOptions{})
	if err == nil || !strings.Contains(err.Error(), "has 2 versions installed (1.0.0, 1.1.0)") || !strings.Contains(err.Error(), "--all") {
		t.Fatalf("expected a refusal listing the versions, got: %v", err)
	}
	if got := installedKeys(t, binDir); len(got) != 2 {
		t.Errorf("expected the manifest to be unchanged, got %v", got)
	}

	var out bytes.Buffer
	if err := Uninstall(&out, "acme/scanner", UninstallOptions{All: true}); err != nil {
		t.Fatalf("Uninstall --all: %v", err)
	}
	if got := installedKeys(t, binDir); len(got) != 0 {
		t.Errorf("expected every version removed, got %v", got)
	}
	if exists(filepath.Join(binDir, "acme")) {
		t.Error("expected the emptied plugin tree to be removed")
	}
	if strings.Count(out.String(), "Removed acme/scanner") != 2 || !strings.Contains(out.String(), "signer identity") {
		t.Errorf("unexpected output:\n%s", out.String())
	}
}

func TestUninstall_NotInstalled(t *testing.T) {
	setupInstalled(t, []manifest.Plugin{grcEntry("acme/scanner", "1.0.0")})

	tests := map[string]string{
		"acme/missing":       "acme/missing is not installed in",
		"acme/scanner@9.9.9": "acme/scanner@9.9.9 is not installed in",
		"acme/missing@1.0.0": "acme/missing@1.0.0 is not installed in",
	}
	for arg, want := range tests {
		err := Uninstall(&bytes.Buffer{}, arg, UninstallOptions{})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Uninstall(%q): expected %q, got %v", arg, want, err)
		}
	}
	if err := Uninstall(&bytes.Buffer{}, "acme/scanner@9.9.9", UninstallOptions{}); err == nil ||
		!strings.Contains(err.Error(), "installed versions: 1.0.0") {
		t.Errorf("expected the installed versions to be listed, got %v", err)
	}
}

func TestUninstall_BareLocalNameSuggestsLocalNamespace(t *testing.T) {
	binDir := setupInstalled(t, []manifest.Plugin{
		{Name: "local/scan", Version: "local", BinaryPath: filepath.Join("local", "scan")},
	})

	tests := map[string]string{
		"scan":       "scan is not installed in " + binDir + "; did you mean local/scan?",
		"scan@local": "scan@local is not installed in " + binDir + "; did you mean local/scan@local?",
	}
	for arg, want := range tests {
		err := Uninstall(&bytes.Buffer{}, arg, UninstallOptions{})
		if err == nil || err.Error() != want {
			t.Errorf("Uninstall(%q): expected %q, got %v", arg, want, err)
		}
	}
	if got := installedKeys(t, binDir); len(got) != 1 {
		t.Errorf("expected local/scan to stay installed, got %v", got)
	}
}

func TestUninstall_DryRunChangesNothing(t *testing.T) {
	binDir := setupInstalled(t, []manifest.Plugin{grcEntry("acme/scanner", "1.0.0")})
	before, err := os.ReadFile(filepath.Join(binDir, "plugins.json"))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}

	var out bytes.Buffer
	if err := Uninstall(&out, "acme/scanner", UninstallOptions{DryRun: true}); err != nil {
		t.Fatalf("Uninstall --dry-run: %v", err)
	}

	after, err := os.ReadFile(filepath.Join(binDir, "plugins.json"))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Error("dry run changed the manifest")
	}
	if !exists(filepath.Join(binDir, "acme/scanner/1.0.0/scanner")) {
		t.Error("dry run deleted the binary")
	}
	if !strings.Contains(out.String(), "Would remove acme/scanner 1.0.0") || strings.Contains(out.String(), "Removed") {
		t.Errorf("unexpected dry-run output:\n%s", out.String())
	}
}

func TestUninstall_DryRunReportsErrors(t *testing.T) {
	setupInstalled(t, []manifest.Plugin{grcEntry("acme/scanner", "1.0.0")})
	if err := Uninstall(&bytes.Buffer{}, "acme/missing", UninstallOptions{DryRun: true}); err == nil {
		t.Error("expected a dry run of a missing plugin to fail")
	}
}

func TestUninstall_MissingBinaryStillRemovesEntry(t *testing.T) {
	entry := grcEntry("acme/scanner", "1.0.0")
	binDir := setupInstalled(t, []manifest.Plugin{entry}, entry.BinaryPath)

	if err := Uninstall(&bytes.Buffer{}, "acme/scanner", UninstallOptions{}); err != nil {
		t.Fatalf("expected a missing binary not to fail uninstall, got %v", err)
	}
	if got := installedKeys(t, binDir); len(got) != 0 {
		t.Errorf("expected the entry removed, got %v", got)
	}
}

func TestUninstall_KeepsBinarySharedWithAnotherEntry(t *testing.T) {
	shared := filepath.Join("local", "scanner")
	binDir := setupInstalled(t, []manifest.Plugin{
		{Name: "local/scanner", Version: "local", BinaryPath: shared},
		{Name: "legacy/scanner", Version: "0.1.0", BinaryPath: shared},
	})

	var out bytes.Buffer
	if err := Uninstall(&out, "legacy/scanner", UninstallOptions{}); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if !exists(filepath.Join(binDir, shared)) {
		t.Error("expected the shared binary to be kept")
	}
	if !strings.Contains(out.String(), "binary kept: another installed entry uses it") {
		t.Errorf("expected a kept-binary note, got:\n%s", out.String())
	}
}

func TestUninstall_LocalPlugin(t *testing.T) {
	binDir := setupInstalled(t, []manifest.Plugin{{Name: "local/my-plugin", Version: "local", BinaryPath: filepath.Join("local", "my-plugin")}})

	var out bytes.Buffer
	if err := Uninstall(&out, "local/my-plugin", UninstallOptions{}); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if exists(filepath.Join(binDir, "local")) {
		t.Error("expected the emptied local directory to be removed")
	}
	if !exists(binDir) {
		t.Error("the binaries directory itself must never be removed")
	}
	if strings.Contains(out.String(), "signer identity") {
		t.Errorf("a local install has no pin to report, got:\n%s", out.String())
	}
}

func TestUninstall_RefusesPathsOutsideBinariesDir(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "precious")
	writeTestFile(t, outside, "do not delete")

	for name, binaryPath := range map[string]string{
		"dot-dot":  filepath.Join("..", "..", "etc", "passwd"),
		"absolute": outside,
	} {
		t.Run(name, func(t *testing.T) {
			binDir := setupInstalled(t, []manifest.Plugin{{Name: "evil/plugin", Version: "1.0.0", BinaryPath: binaryPath}})

			err := Uninstall(&bytes.Buffer{}, "evil/plugin", UninstallOptions{})
			if err == nil || !strings.Contains(err.Error(), "refusing to uninstall") {
				t.Fatalf("expected a refusal, got %v", err)
			}
			if got := installedKeys(t, binDir); len(got) != 1 {
				t.Errorf("expected the manifest to be unchanged, got %v", got)
			}
			if !exists(outside) {
				t.Error("a file outside the binaries directory was deleted")
			}
		})
	}
}

func TestUninstall_DeleteFailureIsReported(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory removal semantics differ on Windows")
	}
	entry := grcEntry("acme/scanner", "1.0.0")
	binDir := setupInstalled(t, []manifest.Plugin{entry}, entry.BinaryPath)
	// A non-empty directory where the binary should be cannot be removed.
	writeTestFile(t, filepath.Join(binDir, entry.BinaryPath, "inner"), "x")

	var out bytes.Buffer
	err := Uninstall(&out, "acme/scanner", UninstallOptions{})
	if err == nil || !strings.Contains(err.Error(), "deleting") {
		t.Fatalf("expected the delete failure to be returned, got %v", err)
	}
	// The manifest no longer lists it, so run reports it as not installed
	// rather than trying to execute a broken path.
	if got := installedKeys(t, binDir); len(got) != 0 {
		t.Errorf("expected the entry removed, got %v", got)
	}
}

func TestUninstall_KeepsDirsWithOtherFiles(t *testing.T) {
	entry := grcEntry("acme/scanner", "1.0.0")
	binDir := setupInstalled(t, []manifest.Plugin{entry})
	extra := filepath.Join(binDir, "acme", "scanner", "1.0.0", "README")
	writeTestFile(t, extra, "kept")

	if err := Uninstall(&bytes.Buffer{}, "acme/scanner", UninstallOptions{}); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if !exists(extra) {
		t.Error("expected a directory with other files to be kept")
	}
}

func TestParseUninstallArg(t *testing.T) {
	valid := map[string][2]string{
		"acme/x":          {"acme/x", ""},
		" acme/x@1.0.0 ":  {"acme/x", "1.0.0"},
		"local/my-plugin": {"local/my-plugin", ""},
	}
	for arg, want := range valid {
		name, version, err := parseUninstallArg(arg)
		if err != nil || name != want[0] || version != want[1] {
			t.Errorf("parseUninstallArg(%q) = %q, %q, %v; want %q, %q", arg, name, version, err, want[0], want[1])
		}
	}
	for _, bad := range []string{"", "  ", "@1.0.0", "acme/x@"} {
		if _, _, err := parseUninstallArg(bad); err == nil {
			t.Errorf("parseUninstallArg(%q): expected an error", bad)
		}
	}
	if err := Uninstall(&bytes.Buffer{}, "acme/x@", UninstallOptions{}); err == nil {
		t.Error("expected Uninstall to reject an empty version")
	}
}

func TestPathInBinariesDir(t *testing.T) {
	root := t.TempDir()
	for in, want := range map[string]string{
		filepath.Join("a", "b"):            filepath.Join("a", "b"),
		filepath.Join("a", ".", "b"):       filepath.Join("a", "b"),
		filepath.Join("a", "x", "..", "b"): filepath.Join("a", "b"),
	} {
		if got, err := pathInBinariesDir(root, in); err != nil || got != want {
			t.Errorf("pathInBinariesDir(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", ".", "..", filepath.Join("a", "..", ".."), filepath.Join(root, "x")} {
		if _, err := pathInBinariesDir(root, bad); err == nil {
			t.Errorf("pathInBinariesDir(%q): expected an error", bad)
		}
	}
}

// symlinkOrSkip creates link pointing at target, skipping the test where the
// platform or user cannot create symlinks.
func symlinkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot create symlinks here: %v", err)
	}
}

// A directory inside binaries-path that is a symlink to somewhere else must
// not let uninstall delete files there. The path passes the lexical check, so
// the refusal comes from resolving it inside the binaries directory.
func TestUninstall_RefusesSymlinkedDirLeavingBinariesDir(t *testing.T) {
	outside := t.TempDir()
	victim := filepath.Join(outside, "scanner", "1.0.0", "scanner")
	writeTestFile(t, victim, "not ours")
	neighbour := filepath.Join(outside, "other", "keep")
	writeTestFile(t, neighbour, "not ours either")

	entry := grcEntry("acme/scanner", "1.0.0")
	binDir := setupInstalled(t, []manifest.Plugin{entry}, entry.BinaryPath)
	symlinkOrSkip(t, outside, filepath.Join(binDir, "acme"))

	for _, opts := range []UninstallOptions{{DryRun: true}, {}} {
		err := Uninstall(&bytes.Buffer{}, "acme/scanner", opts)
		if err == nil || !strings.Contains(err.Error(), "refusing to uninstall") {
			t.Fatalf("dry-run=%v: expected a refusal, got %v", opts.DryRun, err)
		}
	}
	if got := installedKeys(t, binDir); len(got) != 1 {
		t.Errorf("expected the manifest to be unchanged, got %v", got)
	}
	for _, path := range []string{victim, neighbour, filepath.Join(binDir, "acme")} {
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("%s should still exist: %v", path, err)
		}
	}
}

// A binary that is itself a symlink to a file outside binaries-path is
// unlinked; the file it points at is left alone.
func TestUninstall_SymlinkedBinaryRemovesOnlyTheLink(t *testing.T) {
	target := filepath.Join(t.TempDir(), "real-scanner")
	writeTestFile(t, target, "not ours")

	entry := grcEntry("acme/scanner", "1.0.0")
	binDir := setupInstalled(t, []manifest.Plugin{entry}, entry.BinaryPath)
	link := filepath.Join(binDir, entry.BinaryPath)
	symlinkOrSkip(t, target, link)

	if err := Uninstall(&bytes.Buffer{}, "acme/scanner", UninstallOptions{}); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Errorf("expected the link removed, got %v", err)
	}
	if !exists(target) {
		t.Error("the link target outside the binaries directory was deleted")
	}
}

// A symlinked directory that stays inside binaries-path (a relative link) is
// followed for the delete, but the empty-directory cleanup stops at it:
// removing the link would cut off the other plugins reached through it.
func TestUninstall_CleanupKeepsSymlinkedDir(t *testing.T) {
	entry := grcEntry("acme/scanner", "1.0.0")
	other := grcEntry("acme/other", "2.0.0")
	binDir := setupInstalled(t, []manifest.Plugin{entry, other}, entry.BinaryPath, other.BinaryPath)
	store := filepath.Join(binDir, "store", "acme")
	writeTestFile(t, filepath.Join(store, "scanner", "1.0.0", "scanner"), "#!/bin/sh\n")
	writeTestFile(t, filepath.Join(store, "other", "2.0.0", "scanner"), "#!/bin/sh\n")
	// Relative, as os.Root treats any absolute link target as leaving it.
	link := filepath.Join(binDir, "acme")
	symlinkOrSkip(t, filepath.Join("store", "acme"), link)

	if err := Uninstall(&bytes.Buffer{}, "acme/scanner", UninstallOptions{}); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if exists(filepath.Join(store, "scanner")) {
		t.Error("expected the emptied plugin directory behind the link to be removed")
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected the symlinked directory kept, got %v, %v", info, err)
	}
	if !exists(filepath.Join(binDir, other.BinaryPath)) {
		t.Error("the other plugin is no longer reachable through the link")
	}
}

// Versions in messages follow semver, not string order.
func TestUninstall_ListsVersionsInSemverOrder(t *testing.T) {
	setupInstalled(t, []manifest.Plugin{
		grcEntry("acme/scanner", "1.10.0"),
		grcEntry("acme/scanner", "1.9.0"),
		grcEntry("acme/scanner", "1.2.0"),
	})
	const want = "1.2.0, 1.9.0, 1.10.0"

	err := Uninstall(&bytes.Buffer{}, "acme/scanner", UninstallOptions{})
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("expected %q in the --all hint, got %v", want, err)
	}
	err = Uninstall(&bytes.Buffer{}, "acme/scanner@3.0.0", UninstallOptions{})
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("expected %q in the not-installed error, got %v", want, err)
	}
}
