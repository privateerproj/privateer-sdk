package install

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/configload"
	"github.com/privateerproj/privateer-sdk/internal/manifest"
	"github.com/privateerproj/privateer-sdk/internal/oci"
	"github.com/privateerproj/privateer-sdk/internal/verify"
)

// --- pinnedIdentityFor tests -----------------------------------------------

func TestPinnedIdentityFor_NoLocalPinNoHub(t *testing.T) {
	// No local pin, no hub identity → open TOFU (empty pin, no warning).
	pin, warn := pinnedIdentityFor(nil, "")
	if pin != "" {
		t.Errorf("want empty pin, got %q", pin)
	}
	if warn != "" {
		t.Errorf("want no warning, got %q", warn)
	}
}

func TestPinnedIdentityFor_NoLocalPinHubProvided(t *testing.T) {
	// No local pin but hub has a declared identity → seed from hub (first install).
	pin, warn := pinnedIdentityFor(nil, "keyless:https://issuer#workflow")
	if pin != "keyless:https://issuer#workflow" {
		t.Errorf("want hub identity as pin, got %q", pin)
	}
	if warn != "" {
		t.Errorf("want no warning, got %q", warn)
	}
}

func TestPinnedIdentityFor_LocalPinNopHubEmpty(t *testing.T) {
	// Local pin exists, hub has no declared identity → enforce local pin, no warning.
	existing := &manifest.Plugin{SignerIdentity: "keyless:https://issuer#workflow"}
	pin, warn := pinnedIdentityFor(existing, "")
	if pin != "keyless:https://issuer#workflow" {
		t.Errorf("want local pin, got %q", pin)
	}
	if warn != "" {
		t.Errorf("want no warning, got %q", warn)
	}
}

func TestPinnedIdentityFor_LocalPinMatchesHub(t *testing.T) {
	// Local pin matches hub identity → enforce local pin, no warning.
	id := "keyless:https://issuer#workflow"
	existing := &manifest.Plugin{SignerIdentity: id}
	pin, warn := pinnedIdentityFor(existing, id)
	if pin != id {
		t.Errorf("want matching pin, got %q", pin)
	}
	if warn != "" {
		t.Errorf("want no warning when pin matches hub, got %q", warn)
	}
}

func TestPinnedIdentityFor_LocalPinDiffersFromHub(t *testing.T) {
	// Local pin differs from hub identity → enforce local pin and emit a warning.
	localID := "keyless:https://issuer#old-workflow"
	hubID := "keyless:https://issuer#new-workflow"
	existing := &manifest.Plugin{SignerIdentity: localID}
	pin, warn := pinnedIdentityFor(existing, hubID)
	if pin != localID {
		t.Errorf("local pin must win, got %q", pin)
	}
	if warn == "" {
		t.Fatal("expected a warning when local pin differs from hub identity")
	}
	if !strings.Contains(warn, localID) || !strings.Contains(warn, hubID) {
		t.Errorf("warning should mention both identities, got: %q", warn)
	}
}

func TestPinnedIdentityFor_EmptySignerIdentityInExistingEntry(t *testing.T) {
	// A manifest entry with empty SignerIdentity (GitHub-Releases era) is
	// treated as "no local pin" — fall back to hub.
	existing := &manifest.Plugin{Name: "old/plugin", SignerIdentity: ""}
	pin, warn := pinnedIdentityFor(existing, "keyless:https://issuer#workflow")
	if pin != "keyless:https://issuer#workflow" {
		t.Errorf("want hub identity, got %q", pin)
	}
	if warn != "" {
		t.Errorf("want no warning, got %q", warn)
	}
}

// --- writePluginBinary layout tests ---------------------------------------

// Two versions of the same plugin write to distinct per-version paths and so
// coexist instead of overwriting one another. This per-(name,version) layout is
// what replaced the old binary-collision guard: distinct plugins and versions
// can never resolve to the same file.
func TestWriteVerifiedBinary_VersionsCoexist(t *testing.T) {
	dir := t.TempDir()
	v1 := filepath.Join("acme/myplugin", "1.0.0", "myplugin")
	v2 := filepath.Join("acme/myplugin", "2.0.0", "myplugin")

	if err := writePluginBinary(dir, v1, []byte("one")); err != nil {
		t.Fatalf("writing v1: %v", err)
	}
	if err := writePluginBinary(dir, v2, []byte("two")); err != nil {
		t.Fatalf("writing v2: %v", err)
	}

	for path, want := range map[string]string{v1: "one", v2: "two"} {
		got, err := os.ReadFile(filepath.Join(dir, path))
		if err != nil {
			t.Fatalf("reading %s: %v", path, err)
		}
		if string(got) != want {
			t.Errorf("%s: got %q, want %q (versions must not overwrite)", path, got, want)
		}
	}
}

func TestPathContainmentCheck(t *testing.T) {
	destDir := "/safe/dir"
	cases := []struct {
		name    string
		relPath string
		escapes bool
	}{
		{"normal path", filepath.Join("ns/id", "1.0.0", "binary"), false},
		{"traversal attempt", filepath.Join("../escape", "1.0.0", "binary"), true},
		{"deep traversal", filepath.Join("ns/../../etc", "1.0.0", "binary"), true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := pathInBinariesDir(destDir, c.relPath)
			escaped := err != nil
			if escaped != c.escapes {
				t.Errorf("path %q: expected escapes=%v, got %v", c.relPath, c.escapes, escaped)
			}
		})
	}
}

// A nested relative path (coordinate/version/entrypoint) has its full parent
// chain created on write.
func TestWriteVerifiedBinary_CreatesNestedDirs(t *testing.T) {
	dir := t.TempDir()
	rel := filepath.Join("ns/id", "3.2.1", "entry")
	if err := writePluginBinary(dir, rel, []byte("x")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, rel)); err != nil {
		t.Errorf("expected binary at nested path: %v", err)
	}
}

// The grc.store install records the digest of the bytes it writes, so run can
// detect a later change, and the entry counts as signed.
func TestVerifiedEntry_RecordsBinaryDigest(t *testing.T) {
	bin := []byte("verified-binary")
	got := verifiedEntry("ossf/scanner", "ossf/scanner/1.0.0/scanner", &verify.VerifiedPlugin{
		Version:        "1.0.0",
		IndexDigest:    "sha256:abc",
		SignerIdentity: "keyless:https://issuer#wf",
		Binary:         bin,
	})
	if got.BinaryDigest != manifest.DigestBytes(bin) {
		t.Errorf("BinaryDigest = %q, want %q", got.BinaryDigest, manifest.DigestBytes(bin))
	}
	if !got.Signed() {
		t.Error("entry from a verified install is not Signed()")
	}
	if got.Coordinate != "ossf/scanner" || got.Version != "1.0.0" {
		t.Errorf("got %+v", got)
	}
}

// --- commitVerifiedInstall tests -------------------------------------------

func testVerifiedPlugin() *verify.VerifiedPlugin {
	return &verify.VerifiedPlugin{
		Version:        "1.0.0",
		IndexDigest:    "sha256:abc",
		SignerIdentity: "keyless:https://issuer#wf",
		Binary:         []byte("verified-binary"),
	}
}

// A failed catalog install must leave neither the binary nor a manifest entry,
// so `install --from-config` and autoinstall still see the plugin as missing
// and retry it.
func TestCommitVerifiedInstall_CatalogFailureLeavesNothingInstalled(t *testing.T) {
	dir := t.TempDir()
	rel := filepath.Join("ossf/scanner", "1.0.0", "scanner")
	var w bytes.Buffer

	err := commitVerifiedInstall(t.Context(), &w, dir, "ossf/scanner", rel, testVerifiedPlugin(), func() ([]error, error) {
		return nil, errors.New("registry unreachable")
	})
	if err == nil || !strings.Contains(err.Error(), "installing catalogs for ossf/scanner:1.0.0") {
		t.Fatalf("expected catalog install error, got: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, rel)); !os.IsNotExist(statErr) {
		t.Errorf("binary was written despite the catalog failure (stat err: %v)", statErr)
	}
	m, err := manifest.Load(dir)
	if err != nil {
		t.Fatalf("loading manifest: %v", err)
	}
	if m.Find("ossf/scanner") != nil {
		t.Error("manifest entry was written despite the catalog failure")
	}
	if strings.Contains(w.String(), "Successfully installed") {
		t.Errorf("reported success despite the catalog failure:\n%s", w.String())
	}
}

// Catalogs are installed before the binary exists; once they succeed, the
// binary and its signed entry are written and unpublished catalogs only warn.
func TestCommitVerifiedInstall_CatalogsFirstThenBinaryAndEntry(t *testing.T) {
	dir := t.TempDir()
	rel := filepath.Join("ossf/scanner", "1.0.0", "scanner")
	var w bytes.Buffer

	err := commitVerifiedInstall(t.Context(), &w, dir, "ossf/scanner", rel, testVerifiedPlugin(), func() ([]error, error) {
		if _, err := os.Stat(filepath.Join(dir, rel)); !os.IsNotExist(err) {
			t.Error("binary already written when catalogs were installed")
		}
		return []error{errors.New("catalog openssf/old@1 is not published")}, nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, rel)); err != nil || string(got) != "verified-binary" {
		t.Errorf("binary = %q, %v; want the verified bytes", got, err)
	}
	m, err := manifest.Load(dir)
	if err != nil {
		t.Fatalf("loading manifest: %v", err)
	}
	if entry := m.Find("ossf/scanner"); entry == nil || !entry.Signed() {
		t.Errorf("expected a signed manifest entry, got %+v", entry)
	}
	out := w.String()
	if !strings.Contains(out, "Successfully installed ossf/scanner:1.0.0") || !strings.Contains(out, "Note: catalog openssf/old@1 is not published; not cached. This is fine if the plugin bundles its own copy; otherwise pvtr run will fail") {
		t.Errorf("unexpected output:\n%s", out)
	}
}

// An existing install must survive a failed catalog install on upgrade or
// reinstall: its binary, manifest entry, signer pin and digest stay as they
// were, and no entry is added for the new version.
func TestCommitVerifiedInstall_CatalogFailureKeepsExistingInstall(t *testing.T) {
	for _, tc := range []struct {
		name       string
		newVersion string
	}{
		{"upgrade to a new version", "2.0.0"},
		{"reinstall of the same version", "1.0.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			oldRel := filepath.Join("ossf/scanner", "1.0.0", "scanner")
			oldBinary := []byte("old-binary")
			if err := writePluginBinary(dir, oldRel, oldBinary); err != nil {
				t.Fatal(err)
			}
			seeded := manifest.Plugin{
				Name:           "ossf/scanner",
				Version:        "1.0.0",
				BinaryPath:     oldRel,
				Coordinate:     "ossf/scanner",
				IndexDigest:    "sha256:old",
				SignerIdentity: "keyless:https://issuer#pinned",
				BinaryDigest:   manifest.DigestBytes(oldBinary),
			}
			if err := manifest.Update(dir, func(m *manifest.Manifest) error {
				m.Add(seeded)
				return nil
			}); err != nil {
				t.Fatal(err)
			}

			newPlugin := testVerifiedPlugin()
			newPlugin.Version = tc.newVersion
			newRel := filepath.Join("ossf/scanner", tc.newVersion, "scanner")
			err := commitVerifiedInstall(t.Context(), &bytes.Buffer{}, dir, "ossf/scanner", newRel, newPlugin, func() ([]error, error) {
				return nil, errors.New("registry unreachable")
			})
			if err == nil {
				t.Fatal("expected catalog install error")
			}

			if got, err := os.ReadFile(filepath.Join(dir, oldRel)); err != nil || !bytes.Equal(got, oldBinary) {
				t.Errorf("existing binary = %q, %v; want it unchanged", got, err)
			}
			m, err := manifest.Load(dir)
			if err != nil {
				t.Fatalf("loading manifest: %v", err)
			}
			if got := m.FindVersion("ossf/scanner", "1.0.0"); got == nil || *got != seeded {
				t.Errorf("existing entry = %+v, want it unchanged: %+v", got, seeded)
			}
			if len(m.Plugins) != 1 {
				t.Errorf("manifest has %d entries, want only the existing one", len(m.Plugins))
			}
		})
	}
}

func TestFromStore_RefusesWhenConfigDidNotLoad(t *testing.T) {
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

			var hubHits atomic.Int64
			hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				hubHits.Add(1)
				w.WriteHeader(http.StatusNotFound)
			}))
			t.Cleanup(hub.Close)
			t.Setenv("PVTR_HUB_URL", hub.URL)
			viper.Set("binaries-path", t.TempDir())
			if tc.configPath != "" {
				viper.SetConfigFile(tc.configPath)
			}
			configload.Record(loadErr)

			var out bytes.Buffer
			err := FromStore(context.Background(), &out, "acme/hello")
			if err == nil {
				t.Fatal("expected FromStore to refuse when config failed to load, got nil")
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
			if hubHits.Load() != 0 {
				t.Errorf("hub received %d requests, want 0 when config failed to load", hubHits.Load())
			}
			if out.Len() != 0 {
				t.Errorf("unexpected output before refusing: %q", out.String())
			}
		})
	}
}

func TestFromStore_ProceedsWhenConfigLoadedOrAbsent(t *testing.T) {
	for _, tc := range []struct {
		name          string
		setSigning    bool
		requireSigned bool
	}{
		{name: "no config"},
		{name: "valid config signing required", setSigning: true, requireSigned: true},
		{name: "valid config signing disabled", setSigning: true, requireSigned: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			t.Cleanup(func() { configload.Record(nil) })
			configload.Record(nil)

			pullHit := false
			hub := mockInstallHub(t, true, &pullHit)
			t.Cleanup(hub.Close)
			t.Setenv("PVTR_HUB_URL", hub.URL)
			viper.Set("binaries-path", t.TempDir())
			if tc.setSigning {
				viper.Set("require-signed-plugins", tc.requireSigned)
			}

			var out bytes.Buffer
			err := FromStore(context.Background(), &out, "acme/hello")
			if err == nil {
				t.Fatal("expected FromStore to reach pull/verify and fail against mock registry")
			}
			if strings.Contains(err.Error(), "could not be read") {
				t.Fatalf("unexpected config-load refusal: %v", err)
			}
			if !pullHit {
				t.Errorf("expected FromStore to proceed to hub resolution and registry pull, got err=%v", err)
			}
		})
	}
}

type stubIndexVerifier struct {
	signer     string
	seenPolicy verify.IdentityPolicy
}

func (v *stubIndexVerifier) Index(_ context.Context, fetched *oci.FetchedIndex, policy verify.IdentityPolicy) (*verify.VerifiedPlugin, error) {
	v.seenPolicy = policy
	if policy.PinnedIdentity != "" && v.signer != policy.PinnedIdentity {
		return nil, fmt.Errorf("%w: got %q, pinned %q", verify.ErrIdentityMismatch, v.signer, policy.PinnedIdentity)
	}
	return &verify.VerifiedPlugin{
		Coordinate:     fetched.Coordinate,
		Version:        fetched.Version,
		IndexDigest:    fetched.IndexDescriptor.Digest.String(),
		SignerIdentity: v.signer,
		Entrypoint:     "scanner",
		Binary:         []byte("verified-binary"),
	}, nil
}

// Reproduces the mixed-source signer-pin regression: a newer GitHub Releases
// entry (empty Coordinate, empty SignerIdentity) must not clear the local pin
// recorded by an older grc.store install, even when the hub declares no
// signer identity.
func TestVerifyAndInstall_MixedSourcePreservesGRCStorePin(t *testing.T) {
	const (
		coord   = "acme/scanner"
		trusted = "keyless:https://token.actions.githubusercontent.com#trusted-workflow"
		evil    = "keyless:https://token.actions.githubusercontent.com#evil-workflow"
		rotated = "keyless:https://token.actions.githubusercontent.com#rotated-workflow"
	)

	seedMixedManifest := func(t *testing.T, entries ...manifest.Plugin) string {
		t.Helper()
		t.Cleanup(viper.Reset)
		binDir := t.TempDir()
		viper.Set("binaries-path", binDir)
		m := &manifest.Manifest{Plugins: map[string]manifest.Plugin{}}
		for _, e := range entries {
			m.Add(e)
		}
		if err := m.Save(binDir); err != nil {
			t.Fatalf("save manifest: %v", err)
		}
		return binDir
	}

	grcPlugin := func(ver, id string) manifest.Plugin {
		return manifest.Plugin{
			Name:           coord,
			Version:        ver,
			BinaryPath:     filepath.Join(coord, ver, "scanner"),
			Coordinate:     coord,
			IndexDigest:    "sha256:" + ver,
			SignerIdentity: id,
		}
	}

	ghRelease := func(ver, id string) manifest.Plugin {
		return manifest.Plugin{
			Name:           coord,
			Version:        ver,
			BinaryPath:     filepath.Join("released", "scanner-"+ver),
			SignerIdentity: id,
		}
	}

	callVerify := func(signer, hubSigner, ver string) (*stubIndexVerifier, string, error) {
		detail := &oci.PluginDetail{Namespace: "acme", PluginID: "scanner", SignerIdentity: hubSigner}
		release := &oci.PluginRelease{Version: ver, IndexDigest: "sha256:" + ver}
		fetched := oci.NewFetchedIndex(coord, ver, ocispec.Descriptor{Digest: digest.Digest("sha256:" + ver)}, nil, nil, nil)
		v := &stubIndexVerifier{signer: signer}
		var out bytes.Buffer
		err := verifyAndInstall(context.Background(), &out, nil, detail, release, fetched, v)
		return v, out.String(), err
	}

	t.Run("rejects mismatched signer when hub identity is empty and newer GitHub Releases exists", func(t *testing.T) {
		binDir := seedMixedManifest(t, grcPlugin("1.1.0", trusted), ghRelease("1.5.0", ""))

		v, out, err := callVerify(evil, "", "1.2.0")
		if !errors.Is(err, verify.ErrIdentityMismatch) {
			t.Fatalf("expected ErrIdentityMismatch, got %v", err)
		}
		if v.seenPolicy.PinnedIdentity != trusted {
			t.Errorf("policy PinnedIdentity = %q, want %q", v.seenPolicy.PinnedIdentity, trusted)
		}
		if strings.Contains(out, "Successfully installed") {
			t.Errorf("reported success on mismatched signer:\n%s", out)
		}
		if _, statErr := os.Stat(filepath.Join(binDir, coord, "1.2.0", "scanner")); !os.IsNotExist(statErr) {
			t.Errorf("untrusted 1.2.0 binary was written: %v", statErr)
		}
		m, err := manifest.Load(binDir)
		if err != nil {
			t.Fatalf("load manifest: %v", err)
		}
		if m.FindVersion(coord, "1.2.0") != nil {
			t.Error("rejected 1.2.0 entry was added to manifest")
		}
		if m.FindVersion(coord, "1.1.0") == nil || m.FindVersion(coord, "1.5.0") == nil {
			t.Errorf("existing entries lost on rejected update: %+v", m.Plugins)
		}
	})

	t.Run("accepts matching trusted signer when hub identity is empty and newer GitHub Releases exists", func(t *testing.T) {
		binDir := seedMixedManifest(t, grcPlugin("1.1.0", trusted), ghRelease("1.5.0", ""))

		v, _, err := callVerify(trusted, "", "1.2.0")
		if err != nil {
			t.Fatalf("expected matching signer to succeed, got %v", err)
		}
		if v.seenPolicy.PinnedIdentity != trusted {
			t.Errorf("policy PinnedIdentity = %q, want %q", v.seenPolicy.PinnedIdentity, trusted)
		}
		m, err := manifest.Load(binDir)
		if err != nil {
			t.Fatalf("load manifest: %v", err)
		}
		if got := m.FindVersion(coord, "1.2.0"); got == nil || got.SignerIdentity != trusted {
			t.Errorf("installed 1.2.0 entry = %+v, want SignerIdentity %q", got, trusted)
		}
	})

	t.Run("first-time grc.store install ignores non-grc.store entry with empty Coordinate", func(t *testing.T) {
		_ = seedMixedManifest(t, ghRelease("1.5.0", evil))

		v, _, err := callVerify(trusted, "", "1.2.0")
		if err != nil {
			t.Fatalf("expected first-time grc.store TOFU install to succeed, got %v", err)
		}
		if v.seenPolicy.PinnedIdentity != "" {
			t.Errorf("policy PinnedIdentity = %q, want empty for first grc.store install", v.seenPolicy.PinnedIdentity)
		}
	})

	t.Run("warns and enforces grc.store pin when hub rotates identity alongside newer GitHub Releases", func(t *testing.T) {
		_ = seedMixedManifest(t, grcPlugin("1.0.0", "keyless:older"), grcPlugin("1.1.0", trusted), ghRelease("1.5.0", ""))

		v, out, err := callVerify(rotated, rotated, "1.2.0")
		if !errors.Is(err, verify.ErrIdentityMismatch) {
			t.Fatalf("expected ErrIdentityMismatch against local pin, got %v", err)
		}
		if v.seenPolicy.PinnedIdentity != trusted {
			t.Errorf("policy PinnedIdentity = %q, want newest grc.store pin %q", v.seenPolicy.PinnedIdentity, trusted)
		}
		if !strings.Contains(out, "Warning:") || !strings.Contains(out, trusted) {
			t.Errorf("expected identity mismatch warning naming local pin, got:\n%s", out)
		}
	})
}
