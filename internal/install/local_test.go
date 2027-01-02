package install

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/configload"
	"github.com/privateerproj/privateer-sdk/internal/manifest"
	"github.com/privateerproj/privateer-sdk/internal/oci"
	"github.com/privateerproj/privateer-sdk/internal/verify"
	"github.com/privateerproj/privateer-sdk/pluginkit"
)

// stubCatalogSource serves the listed coordinates and reports the rest as not
// published.
type stubCatalogSource map[pluginkit.CatalogCoordinate]bool

func (s stubCatalogSource) Fetch(_ context.Context, c pluginkit.CatalogCoordinate) (*verify.VerifiedCatalog, error) {
	if !s[c] {
		return nil, oci.ErrCatalogNotFound
	}
	return &verify.VerifiedCatalog{YAML: []byte("metadata:\n  id: " + c.ID + "\n"), SignerIdentity: "keyless:example#wf"}, nil
}

// --local coordinates come only from AddCatalogs, so a catalog the hub does not
// have fails the install, naming every missing one, instead of exiting 0 and
// failing every later `pvtr run`.
func TestInstallDeclaredCatalogs_FailsClosedNamingEveryMissing(t *testing.T) {
	present := pluginkit.CatalogCoordinate{Namespace: "openssf", ID: "osps-baseline", Version: "v1"}
	gone1 := pluginkit.CatalogCoordinate{Namespace: "acme", ID: "gone", Version: "v1"}
	gone2 := pluginkit.CatalogCoordinate{Namespace: "acme", ID: "also-gone", Version: "v2"}
	dir := t.TempDir()

	err := installDeclaredCatalogs(context.Background(), &bytes.Buffer{}, stubCatalogSource{present: true}, dir, []pluginkit.CatalogCoordinate{gone1, present, gone2})
	if !errors.Is(err, oci.ErrCatalogNotFound) {
		t.Fatalf("got %v, want ErrCatalogNotFound", err)
	}
	for _, c := range []pluginkit.CatalogCoordinate{gone1, gone2} {
		if !strings.Contains(err.Error(), c.String()) {
			t.Errorf("error %q does not name %s", err, c)
		}
	}
	if _, err := os.Stat(pluginkit.CatalogCachePath(dir, present)); err != nil {
		t.Errorf("published catalog was not cached: %v", err)
	}
}

func TestInstallDeclaredCatalogs_AllPublished(t *testing.T) {
	c := pluginkit.CatalogCoordinate{Namespace: "openssf", ID: "osps-baseline", Version: "v1"}
	if err := installDeclaredCatalogs(context.Background(), &bytes.Buffer{}, stubCatalogSource{c: true}, t.TempDir(), []pluginkit.CatalogCoordinate{c}); err != nil {
		t.Fatalf("got %v, want nil", err)
	}
}

func TestLocal_RequireSignedRefuses(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	t.Cleanup(func() { configload.Record(nil) })
	configload.Record(nil)

	viper.Set("require-signed-plugins", true)

	err := Local(context.Background(), &bytes.Buffer{}, "/does/not/matter")
	if !errors.Is(err, ErrUnsignedLocalInstall) {
		t.Fatalf("got %v, want ErrUnsignedLocalInstall", err)
	}
}

func TestLocal_RefusesWhenConfigDidNotLoad(t *testing.T) {
	loadErr := errors.New("yaml: line 3: did not find expected node content")
	for _, tc := range []struct {
		name       string
		configPath string
		wantPrefix string
	}{
		{
			name:       "no active config path",
			wantPrefix: "the active config could not be read",
		},
		{
			name:       "explicit config path",
			configPath: filepath.Join(t.TempDir(), "broken.yml"),
			wantPrefix: "broken.yml could not be read",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			t.Cleanup(func() { configload.Record(nil) })

			binDir := t.TempDir()
			viper.Set("binaries-path", binDir)
			if tc.configPath != "" {
				viper.SetConfigFile(tc.configPath)
			}
			configload.Record(loadErr)

			src := filepath.Join(t.TempDir(), "my-unsigned-plugin")
			if err := os.WriteFile(src, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
				t.Fatal(err)
			}

			var out bytes.Buffer
			err := Local(context.Background(), &out, src)
			if err == nil {
				t.Fatal("expected Local to refuse when config failed to load, got nil")
			}
			if !errors.Is(err, ErrConfigUnreadable) {
				t.Errorf("error = %v, want it to match ErrConfigUnreadable", err)
			}
			if !errors.Is(err, loadErr) {
				t.Errorf("error = %v, want it to wrap %v", err, loadErr)
			}
			if !strings.Contains(err.Error(), tc.wantPrefix) {
				t.Errorf("error = %q, want substring %q", err, tc.wantPrefix)
			}
			if strings.Contains(out.String(), "Installed local plugin") {
				t.Errorf("unexpected install output: %q", out.String())
			}
			if _, statErr := os.Stat(filepath.Join(binDir, "local", "my-unsigned-plugin")); !os.IsNotExist(statErr) {
				t.Errorf("binary should not be installed when config failed to load (stat: %v)", statErr)
			}
		})
	}
}

func TestLocal_AllowsWhenNoConfigOrSigningDisabled(t *testing.T) {
	for _, tc := range []struct {
		name          string
		setSigningKey bool
	}{
		{name: "no config recorded", setSigningKey: false},
		{name: "valid config signing disabled", setSigningKey: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			t.Cleanup(func() { configload.Record(nil) })
			configload.Record(nil)

			binDir := t.TempDir()
			viper.Set("binaries-path", binDir)
			if tc.setSigningKey {
				viper.Set("require-signed-plugins", false)
			}

			src := filepath.Join(t.TempDir(), "my-local-plugin")
			if err := os.WriteFile(src, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
				t.Fatal(err)
			}

			var out bytes.Buffer
			if err := Local(context.Background(), &out, src); err != nil {
				t.Fatalf("Local() = %v, want nil", err)
			}
			if !strings.Contains(out.String(), "Installed local plugin my-local-plugin as local/my-local-plugin") {
				t.Errorf("unexpected output: %q", out.String())
			}
			if _, err := os.Stat(filepath.Join(binDir, "local", "my-local-plugin")); err != nil {
				t.Errorf("expected installed binary: %v", err)
			}
		})
	}
}

// `go build -o my-plugin .` gives a file with no extension on every OS, and
// Windows will not run one. The installed copy must be runnable, and the plugin
// must keep the name it was given.
func TestLocal_InstalledBinaryIsRunnable(t *testing.T) {
	binDir := setupInstalled(t, nil)
	src := filepath.Join(t.TempDir(), "my-plugin")
	if err := os.WriteFile(src, []byte("not a real binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := Local(context.Background(), &bytes.Buffer{}, src); err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Load(binDir)
	if err != nil {
		t.Fatal(err)
	}
	entry := m.Find("local/my-plugin")
	if entry == nil {
		t.Fatalf("local/my-plugin is not in the manifest: %v", m.Plugins)
	}
	if _, err := exec.LookPath(filepath.Join(binDir, entry.BinaryPath)); err != nil {
		t.Errorf("installed binary cannot be run: %v", err)
	}
	if want := manifest.DigestBytes([]byte("not a real binary")); entry.BinaryDigest != want {
		t.Errorf("recorded digest = %q, want %q", entry.BinaryDigest, want)
	}
}

// On Windows my-plugin and my-plugin.exe install to the same file. Only the
// name installed last may stay: the other one's digest no longer matches.
func TestInstallStoreBinary_DropsOtherNameForSameLocalFile(t *testing.T) {
	old := manifest.Plugin{Name: "local/my-plugin.exe", Version: "local", BinaryPath: filepath.Join("local", "my-plugin.exe"), BinaryDigest: "sha256:old"}
	other := manifest.Plugin{Name: "local/other", Version: "local", BinaryPath: filepath.Join("local", "other")}
	binDir := setupInstalled(t, []manifest.Plugin{old, other})

	data := []byte("new binary")
	entry := manifest.Plugin{Name: "local/my-plugin", Version: "local", BinaryPath: old.BinaryPath, BinaryDigest: manifest.DigestBytes(data)}
	if err := installStoreBinary(t.Context(), binDir, entry, data); err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Load(binDir)
	if err != nil {
		t.Fatal(err)
	}
	if m.Find("local/my-plugin.exe") != nil {
		t.Error("local/my-plugin.exe still points at the replaced file")
	}
	if m.Find("local/my-plugin") == nil || m.Find("local/other") == nil {
		t.Errorf("want local/my-plugin and local/other installed, got %v", m.Plugins)
	}
}

// Local plugin names differing only in case are one file on a case-insensitive
// filesystem (macOS default, Windows): the second install must drop the first
// entry, or its digest is stale and uninstalling either name deletes the file
// the other still points at. On a case-sensitive filesystem they are two files
// and both entries must stay.
func TestInstallStoreBinary_OneEntryPerLocalFile(t *testing.T) {
	binDir := setupInstalled(t, nil)

	entries := []manifest.Plugin{
		{Name: "local/Foo", Version: "local", BinaryPath: filepath.Join("local", "Foo")},
		{Name: "local/foo", Version: "local", BinaryPath: filepath.Join("local", "foo")},
	}
	for i := range entries {
		data := []byte("binary " + entries[i].Name)
		entries[i].BinaryDigest = manifest.DigestBytes(data)
		if err := installStoreBinary(t.Context(), binDir, entries[i], data); err != nil {
			t.Fatal(err)
		}
	}

	m, err := manifest.Load(binDir)
	if err != nil {
		t.Fatal(err)
	}

	// Whichever names the filesystem kept, no two entries may name one file:
	// only one of them can have the right digest.
	installed := make([]manifest.Plugin, 0, len(m.Plugins))
	for _, p := range m.Plugins {
		installed = append(installed, p)
	}
	for i := range installed {
		for j := i + 1; j < len(installed); j++ {
			a, errA := os.Stat(filepath.Join(binDir, installed[i].BinaryPath))
			b, errB := os.Stat(filepath.Join(binDir, installed[j].BinaryPath))
			if errA == nil && errB == nil && os.SameFile(a, b) {
				t.Errorf("%s and %s both name one file", installed[i].Name, installed[j].Name)
			}
		}
	}
	if m.Find("local/foo") == nil {
		t.Errorf("the last install is not in the manifest: %v", m.Plugins)
	}
}

func TestLocalFileName(t *testing.T) {
	for _, tt := range []struct{ goos, name, want string }{
		{"windows", "my-plugin", "my-plugin.exe"},
		{"windows", "my-plugin.exe", "my-plugin.exe"},
		{"windows", "my-plugin.EXE", "my-plugin.EXE"},
		{"windows", "my-plugin-1.2", "my-plugin-1.2"}, // runs as it is
		{"linux", "my-plugin", "my-plugin"},
		{"darwin", "my-plugin", "my-plugin"},
	} {
		if got := localFileName(tt.goos, tt.name); got != tt.want {
			t.Errorf("localFileName(%q, %q) = %q, want %q", tt.goos, tt.name, got, tt.want)
		}
	}
}

// installLocalStub installs a stub plugin whose publish-manifest behaves as script says,
// installed with Local into a fresh store. It returns Local's error, what it
// printed, and the store.
func installLocalStub(t *testing.T, script string) (out, binDir string, err error) {
	t.Helper()
	binDir = setupInstalled(t, nil)
	t.Cleanup(func() { configload.Record(nil) })
	configload.Record(nil)

	src := filepath.Join(t.TempDir(), "my-plugin")
	if werr := os.WriteFile(src, []byte("#!/bin/sh\n"+script), 0o755); werr != nil {
		t.Fatal(werr)
	}
	var buf bytes.Buffer
	err = Local(context.Background(), &buf, src)
	return buf.String(), binDir, err
}

func requireLocalEntry(t *testing.T, binDir string) {
	t.Helper()
	m, err := manifest.Load(binDir)
	if err != nil {
		t.Fatal(err)
	}
	if m.Find("local/my-plugin") == nil {
		t.Errorf("local/my-plugin is not in the manifest: %v", m.Plugins)
	}
}

// A plugin that hangs when asked for its catalogs is the user's own build and
// is still installed; Local says it could not ask and moves on, in the time of
// one timeout, not two.
func TestLocal_HungPluginIsInstalledWithAWarning(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("stub plugins are shell scripts")
	}
	shortenManifestBounds(t, time.Second, 100*time.Millisecond)

	start := time.Now()
	out, binDir, err := installLocalStub(t, "sleep 5\n")
	if err != nil {
		t.Fatalf("Local() = %v, want nil: the binary is installed and usable", err)
	}
	if !strings.Contains(out, "Warning: could not read the plugin's catalogs") || !strings.Contains(out, "did not finish within 1s") {
		t.Errorf("output %q does not warn that the plugin timed out", out)
	}
	if elapsed := time.Since(start); elapsed > 1900*time.Millisecond {
		t.Errorf("took %v: the plugin was waited on more than once", elapsed)
	}
	requireLocalEntry(t, binDir)
}

func TestLocal_CrashingPluginIsInstalledWithItsReason(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("stub plugin is a shell script")
	}
	out, binDir, err := installLocalStub(t, "echo 'panic: nil Publisher' >&2\nexit 2\n")
	if err != nil {
		t.Fatalf("Local() = %v, want nil", err)
	}
	if !strings.Contains(out, "Warning: could not read the plugin's catalogs") || !strings.Contains(out, "panic: nil Publisher") {
		t.Errorf("output %q does not carry the plugin's reason", out)
	}
	requireLocalEntry(t, binDir)
}

func TestLocal_UnparseableManifestIsInstalledWithAWarning(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("stub plugin is a shell script")
	}
	out, binDir, err := installLocalStub(t, "echo 'not json'\n")
	if err != nil {
		t.Fatalf("Local() = %v, want nil", err)
	}
	if !strings.Contains(out, "decoding publish manifest JSON") {
		t.Errorf("output %q does not say the manifest could not be decoded", out)
	}
	requireLocalEntry(t, binDir)
}

// A plugin that answers, but names something that is not a catalog coordinate,
// is a defect in the plugin and fails the install rather than being skipped.
func TestLocal_InvalidDeclaredCatalogFailsTheInstall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("stub plugin is a shell script")
	}
	_, _, err := installLocalStub(t, `echo '{"catalogs":["not a coordinate"]}'`+"\n")
	if err == nil || !strings.Contains(err.Error(), "plugin declares an invalid catalog") {
		t.Fatalf("Local() = %v, want an invalid catalog error", err)
	}
}

// A plugin with no catalogs has nothing to fetch, so there is nothing to warn
// about and no hub to reach.
func TestLocal_PluginWithoutCatalogsInstallsQuietly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("stub plugin is a shell script")
	}
	out, binDir, err := installLocalStub(t, `echo '{"catalogs":[]}'`+"\n")
	if err != nil {
		t.Fatalf("Local() = %v, want nil", err)
	}
	if strings.Contains(out, "Warning") {
		t.Errorf("output %q has a warning for a plugin that answered", out)
	}
	requireLocalEntry(t, binDir)
}

func TestLocal_RejectsNonRegularFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("/dev/null is Unix-only")
	}
	binDir := setupInstalled(t, nil)
	t.Cleanup(func() { configload.Record(nil) })
	configload.Record(nil)

	var out bytes.Buffer
	err := Local(context.Background(), &out, "/dev/null")
	if err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("Local(/dev/null) = %v, want non-regular file error", err)
	}
	if _, statErr := os.Stat(filepath.Join(binDir, "local", "null")); !os.IsNotExist(statErr) {
		t.Errorf("non-regular file should not be installed (stat: %v)", statErr)
	}
}

func TestLocal_RejectsOversizedBinary(t *testing.T) {
	binDir := setupInstalled(t, nil)
	t.Cleanup(func() { configload.Record(nil) })
	configload.Record(nil)

	orig := maxLocalBinaryBytes
	maxLocalBinaryBytes = 16
	t.Cleanup(func() { maxLocalBinaryBytes = orig })

	srcDir := t.TempDir()
	tooBig := filepath.Join(srcDir, "too-big")
	if err := os.WriteFile(tooBig, bytes.Repeat([]byte("a"), 17), 0o755); err != nil {
		t.Fatal(err)
	}
	err := Local(context.Background(), &bytes.Buffer{}, tooBig)
	if err == nil || !strings.Contains(err.Error(), "exceeds maximum allowed size") {
		t.Fatalf("Local(tooBig) = %v, want size limit error", err)
	}
	if _, statErr := os.Stat(filepath.Join(binDir, "local", "too-big")); !os.IsNotExist(statErr) {
		t.Errorf("oversized binary should not be installed (stat: %v)", statErr)
	}

	exact := filepath.Join(srcDir, "exact-fit")
	if err := os.WriteFile(exact, bytes.Repeat([]byte("a"), 16), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Local(context.Background(), &bytes.Buffer{}, exact); err != nil {
		t.Fatalf("Local(exact) = %v, want nil", err)
	}
}

func TestReadLocalBinary_EnforcesLimitAndRegularFile(t *testing.T) {
	srcDir := t.TempDir()
	tooBig := filepath.Join(srcDir, "too-big")
	if err := os.WriteFile(tooBig, bytes.Repeat([]byte("x"), 17), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readLocalBinary(tooBig, 16); err == nil || !strings.Contains(err.Error(), "exceeds maximum allowed size") {
		t.Fatalf("readLocalBinary(tooBig, 16) = %v, want size limit error", err)
	}

	exact := filepath.Join(srcDir, "exact")
	want := bytes.Repeat([]byte("x"), 16)
	if err := os.WriteFile(exact, want, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readLocalBinary(exact, 16)
	if err != nil {
		t.Fatalf("readLocalBinary(exact, 16) = %v, want nil", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("readLocalBinary(exact, 16) returned %d bytes, want %d", len(got), len(want))
	}

	if runtime.GOOS != "windows" {
		if _, err := readLocalBinary("/dev/null", 16); err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("readLocalBinary(/dev/null, 16) = %v, want non-regular file error", err)
		}
	}
}

func TestReadBounded(t *testing.T) {
	t.Run("rejects reader that grows past limit after stat", func(t *testing.T) {
		r := bytes.NewReader(bytes.Repeat([]byte("a"), 17))
		if _, err := readBounded(r, 8, 16); err == nil || !strings.Contains(err.Error(), "exceeds maximum allowed size") {
			t.Fatalf("readBounded(17 bytes, hint=8, limit=16) = %v, want size limit error", err)
		}
	})

	t.Run("reads exact limit with matching size hint", func(t *testing.T) {
		want := bytes.Repeat([]byte("b"), 16)
		got, err := readBounded(bytes.NewReader(want), 16, 16)
		if err != nil {
			t.Fatalf("readBounded(16 bytes, hint=16, limit=16) = %v, want nil", err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("readBounded returned %d bytes, want %d", len(got), len(want))
		}
	})

	t.Run("handles negative size hint within limit", func(t *testing.T) {
		want := []byte("small")
		got, err := readBounded(bytes.NewReader(want), -1, 16)
		if err != nil {
			t.Fatalf("readBounded(hint=-1) = %v, want nil", err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("readBounded returned %q, want %q", got, want)
		}
	})
}
