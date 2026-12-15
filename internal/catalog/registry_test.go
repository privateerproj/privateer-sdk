package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/oci"
	"github.com/privateerproj/privateer-sdk/internal/ocitest"
	"github.com/privateerproj/privateer-sdk/internal/verify"
	"github.com/privateerproj/privateer-sdk/pluginkit"
)

// These tests run Fetch against a real hub lookup and registry pull. Where a
// test needs verification to succeed, the whole verify step is replaced: not
// only the signature check but the digest walk, media type check and YAML
// parse, which internal/verify covers.

var servedCatalog = pluginkit.CatalogCoordinate{Namespace: "acme", ID: "baseline", Version: "v1"}

const catalogYAML = "title: baseline\n"

const hubSigner = "https://github.com/acme/catalogs/.github/workflows/release.yml"

// catalogServer publishes one catalog. recorded is the digest the hub claims for
// it; "" means the hub recorded none, and "match" means the true one.
func catalogServer(t *testing.T, recorded, signer string) *ocitest.Registry {
	t.Helper()
	viper.Reset()
	t.Cleanup(viper.Reset)
	r := ocitest.New(t)
	layer := r.PutBlob("acme/baseline", "application/vnd.gemara.artifact.v1+yaml", []byte(catalogYAML))
	data, err := json.Marshal(ocispec.Manifest{MediaType: ocispec.MediaTypeImageManifest, Layers: []ocispec.Descriptor{layer}})
	if err != nil {
		t.Fatal(err)
	}
	manifest := r.PutManifest("acme/baseline", "v1", ocispec.MediaTypeImageManifest, data)
	if recorded == "match" {
		recorded = manifest.Digest.String()
	}
	r.SetDocument("/v1/catalogs/acme/baseline", oci.CatalogDetail{
		Namespace: "acme", CatalogID: "baseline", LatestVersion: "v1", SignerIdentity: signer,
		Releases: []oci.CatalogRelease{{Version: "v1", ManifestDigest: recorded}},
	})
	viper.Set("hub-url", r.URL())
	return r
}

// acceptingFetcher replaces the verify step with one that accepts what was
// pulled, returning the manifest's first layer unchecked, and records the policy
// Fetch asked it to enforce.
func acceptingFetcher(w io.Writer, dir string, policy *verify.IdentityPolicy) *Fetcher {
	f := NewFetcher(w, oci.NewClient(), nil).WithBinariesDir(dir)
	f.verifyCatalog = func(ctx context.Context, fetched *oci.FetchedIndex, p verify.IdentityPolicy) (*verify.VerifiedCatalog, error) {
		*policy = p
		var manifest ocispec.Manifest
		if err := json.Unmarshal(fetched.IndexBytes, &manifest); err != nil {
			return nil, err
		}
		layer, err := oci.FetchBytes(ctx, fetched.Target(), manifest.Layers[0], 1<<20)
		if err != nil {
			return nil, err
		}
		return &verify.VerifiedCatalog{YAML: layer, SignerIdentity: hubSigner}, nil
	}
	return f
}

func TestFetch_PullsFromTheAdvertisedRegistry(t *testing.T) {
	catalogServer(t, "match", hubSigner)
	var policy verify.IdentityPolicy
	var out strings.Builder

	got, err := acceptingFetcher(&out, t.TempDir(), &policy).Fetch(context.Background(), servedCatalog)

	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if string(got.YAML) != catalogYAML {
		t.Errorf("catalog = %q, want the registry's layer", got.YAML)
	}
	if policy.PinnedIdentity != hubSigner {
		t.Errorf("pinned = %q, want the hub's identity on a first fetch", policy.PinnedIdentity)
	}
	if out.Len() != 0 {
		t.Errorf("unexpected warnings: %s", out.String())
	}
}

// The registry is not trusted to serve what the hub ingested.
func TestFetch_RegistryDivergedFromHub(t *testing.T) {
	catalogServer(t, "sha256:"+strings.Repeat("0", 64), hubSigner)
	var policy verify.IdentityPolicy

	_, err := acceptingFetcher(io.Discard, t.TempDir(), &policy).Fetch(context.Background(), servedCatalog)

	if err == nil || !strings.Contains(err.Error(), "registry diverged from hub") {
		t.Fatalf("err = %v, want a divergence refusal", err)
	}
	if policy.PinnedIdentity != "" {
		t.Error("a diverged catalog reached verification")
	}
}

func TestFetch_HubRecordedNoDigest(t *testing.T) {
	catalogServer(t, "", hubSigner)
	var policy verify.IdentityPolicy
	var out strings.Builder

	_, err := acceptingFetcher(&out, t.TempDir(), &policy).Fetch(context.Background(), servedCatalog)

	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if !strings.Contains(out.String(), "skipping registry-divergence cross-check") {
		t.Errorf("the skipped check was not reported: %q", out.String())
	}
}

// A saved pin outranks whatever the hub now says.
func TestFetch_LocalPinOutranksTheHub(t *testing.T) {
	catalogServer(t, "match", "https://example.com/new-signer")
	dir := t.TempDir()
	if err := writeCatalogPin(pluginkit.CatalogPinPath(dir, servedCatalog), hubSigner); err != nil {
		t.Fatal(err)
	}
	var policy verify.IdentityPolicy
	var out strings.Builder

	_, err := acceptingFetcher(&out, dir, &policy).Fetch(context.Background(), servedCatalog)

	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if policy.PinnedIdentity != hubSigner {
		t.Errorf("pinned = %q, want the local pin", policy.PinnedIdentity)
	}
	if !strings.Contains(out.String(), "differs from hub-declared identity") {
		t.Errorf("the difference was not reported: %q", out.String())
	}
}

// With real verification, an unsigned catalog is refused.
func TestFetch_UnsignedCatalogIsRefused(t *testing.T) {
	catalogServer(t, "match", hubSigner)

	_, err := NewFetcher(io.Discard, oci.NewClient(), nil).WithBinariesDir(t.TempDir()).Fetch(context.Background(), servedCatalog)

	if !errors.Is(err, verify.ErrUnsigned) {
		t.Errorf("err = %v, want ErrUnsigned", err)
	}
}

func TestFetch_Failures(t *testing.T) {
	for name, tc := range map[string]struct {
		coordinate   pluginkit.CatalogCoordinate
		method, path string
		want         string
	}{
		"a catalog the hub does not have": {coordinate: pluginkit.CatalogCoordinate{Namespace: "acme", ID: "absent", Version: "v1"}, want: "catalog not found"},
		"a version the hub does not have": {coordinate: pluginkit.CatalogCoordinate{Namespace: "acme", ID: "baseline", Version: "v9"}, want: `has no version "v9"`},
		"discovery fails":                 {coordinate: servedCatalog, method: http.MethodGet, path: "/.well-known/", want: "hub discovery"},
		"the pull fails":                  {coordinate: servedCatalog, method: http.MethodHead, path: "/manifests/", want: "pulling catalog"},
	} {
		t.Run(name, func(t *testing.T) {
			r := catalogServer(t, "match", hubSigner)
			if tc.path != "" {
				r.Fail(tc.method, tc.path, http.StatusForbidden)
			}
			var policy verify.IdentityPolicy

			_, err := acceptingFetcher(io.Discard, t.TempDir(), &policy).Fetch(context.Background(), tc.coordinate)

			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

// Install through a real fetch writes the served bytes and the signer pin, and
// a second run asks the network for nothing.
func TestInstall_FromTheRegistry(t *testing.T) {
	r := catalogServer(t, "match", hubSigner)
	dir := t.TempDir()
	var policy verify.IdentityPolicy
	fetcher := acceptingFetcher(io.Discard, dir, &policy)
	coordinates := []pluginkit.CatalogCoordinate{servedCatalog}

	unpublished, err := Install(context.Background(), io.Discard, fetcher, dir, coordinates)
	if err != nil || len(unpublished) != 0 {
		t.Fatalf("Install = %v, %v", unpublished, err)
	}

	cached, err := os.ReadFile(pluginkit.CatalogCachePath(dir, servedCatalog))
	if err != nil || string(cached) != catalogYAML {
		t.Errorf("cached = %q, %v", cached, err)
	}
	pin, err := readCatalogPin(pluginkit.CatalogPinPath(dir, servedCatalog))
	if err != nil || pin != hubSigner {
		t.Errorf("pin = %q, %v", pin, err)
	}

	before := len(r.Requests())
	if _, err := Install(context.Background(), io.Discard, fetcher, dir, coordinates); err != nil {
		t.Fatalf("second Install: %v", err)
	}
	if made := r.Requests()[before:]; len(made) != 0 {
		t.Errorf("a cached catalog was fetched again: %v", made)
	}
}
