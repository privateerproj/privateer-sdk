package oci

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/privateerproj/privateer-sdk/internal/ocitest"
)

func pullFrom(r *ocitest.Registry) PullOptions {
	return PullOptions{RegistryHost: r.Host(), PlainHTTP: true}
}

// pushedScanner is a registry holding one pushed, unsigned plugin.
func pushedScanner(t *testing.T) (*ocitest.Registry, *AssembledIndex) {
	t.Helper()
	r := ocitest.New(t)
	index := assembledScanner(t)
	if _, err := Push(context.Background(), index, pushTo(r)); err != nil {
		t.Fatalf("Push: %v", err)
	}
	return r, index
}

// What is pulled must be exactly what was pushed: the signature covers the
// index digest.
func TestPullIndex_ReturnsWhatWasPushed(t *testing.T) {
	r, index := pushedScanner(t)

	got, err := PullIndex(context.Background(), "acme/scanner", "1.2.0", pullFrom(r))
	if err != nil {
		t.Fatalf("PullIndex: %v", err)
	}

	if got.Coordinate != "acme/scanner" || got.Version != "1.2.0" {
		t.Errorf("pulled %s:%s", got.Coordinate, got.Version)
	}
	if got.IndexDescriptor.Digest.String() != index.IndexDigest() {
		t.Errorf("digest = %s, want %s", got.IndexDescriptor.Digest, index.IndexDigest())
	}
	if ocitest.Digest(got.IndexBytes) != index.IndexDigest() {
		t.Error("the index bytes do not hash to the index digest")
	}
	if got.SignatureBundles != nil || got.SignaturesTruncated {
		t.Errorf("an unsigned index reports signatures: %d", len(got.SignatureBundles))
	}
	// The verify walk reads the children through the same target.
	for _, child := range index.Manifests {
		if _, err := FetchBytes(context.Background(), got.Target(), child.Descriptor(), maxBlobBytes); err != nil {
			t.Errorf("fetching a child through the target: %v", err)
		}
	}
}

func TestPullIndex_Refusals(t *testing.T) {
	r, _ := pushedScanner(t)
	r.PutManifest(pushRepository, "single", ocispec.MediaTypeImageManifest, []byte(`{"schemaVersion":2}`))

	for name, tc := range map[string]struct {
		coordinate, version, want string
		is                        error
	}{
		"a tag that is not there":  {coordinate: "acme/scanner", version: "9.9.9", want: "resolving acme/scanner:9.9.9"},
		"a plugin that is not":     {coordinate: "acme/absent", version: "1.2.0", want: "resolving acme/absent:1.2.0"},
		"a manifest, not an index": {coordinate: "acme/scanner", version: "single", want: "resolved to media type", is: ErrNotIndex},
		"an invalid coordinate":    {coordinate: "scanner", version: "1.2.0", want: "invalid coordinate"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := PullIndex(context.Background(), tc.coordinate, tc.version, pullFrom(r))

			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if tc.is != nil && !errors.Is(err, tc.is) {
				t.Errorf("errors.Is(%v, %v) is false", err, tc.is)
			}
		})
	}
}

// Every bundle is returned, since re-signing adds one without removing any, and
// referrers of other kinds are not signatures.
func TestPullIndex_Signatures(t *testing.T) {
	r, index := pushedScanner(t)
	subject := index.Index.Descriptor()
	r.Attach(t, pushRepository, subject, BundleMediaType, []byte("first"))
	r.Attach(t, pushRepository, subject, BundleMediaType, []byte("second"))
	r.Attach(t, pushRepository, subject, "application/vnd.example.sbom", []byte("sbom"))

	got, err := PullIndex(context.Background(), "acme/scanner", "1.2.0", pullFrom(r))
	if err != nil {
		t.Fatalf("PullIndex: %v", err)
	}

	var bundles []string
	for _, bundle := range got.SignatureBundles {
		bundles = append(bundles, string(bundle))
	}
	slices.Sort(bundles)
	if !slices.Equal(bundles, []string{"first", "second"}) || got.SignaturesTruncated {
		t.Errorf("bundles = %q, truncated = %t", bundles, got.SignaturesTruncated)
	}

	again, err := FetchSignature(context.Background(), got.Target(), subject)
	if err != nil || len(again) != 2 {
		t.Errorf("FetchSignature = %d bundles, %v", len(again), err)
	}
}

// The referrer list is under the registry's control, so what is read from it is
// capped, and the cap is reported rather than passing for "unsigned".
func TestPullIndex_CapsSignatureReferrers(t *testing.T) {
	for _, count := range []int{maxSignatureReferrers, maxSignatureReferrers + 1} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			r, index := pushedScanner(t)
			for i := range count {
				r.Attach(t, pushRepository, index.Index.Descriptor(), BundleMediaType, []byte(fmt.Sprintf("bundle %d", i)))
			}

			got, err := PullIndex(context.Background(), "acme/scanner", "1.2.0", pullFrom(r))
			if err != nil {
				t.Fatalf("PullIndex: %v", err)
			}

			if len(got.SignatureBundles) != maxSignatureReferrers {
				t.Errorf("read %d bundles, want %d", len(got.SignatureBundles), maxSignatureReferrers)
			}
			if got.SignaturesTruncated != (count > maxSignatureReferrers) {
				t.Errorf("truncated = %t with %d referrers", got.SignaturesTruncated, count)
			}
		})
	}
}

// One referrer that cannot be read must not hide a good signature, and when
// none can be read the answer is an error, never "unsigned".
func TestPullIndex_UnreadableReferrers(t *testing.T) {
	t.Run("one of two", func(t *testing.T) {
		r, index := pushedScanner(t)
		r.Attach(t, pushRepository, index.Index.Descriptor(), BundleMediaType, []byte("good"))
		broken := r.Attach(t, pushRepository, index.Index.Descriptor(), BundleMediaType, []byte("broken"))
		r.Fail(http.MethodGet, "/manifests/"+broken.Digest.String(), http.StatusForbidden)

		got, err := PullIndex(context.Background(), "acme/scanner", "1.2.0", pullFrom(r))

		if err != nil || len(got.SignatureBundles) != 1 || string(got.SignatureBundles[0]) != "good" {
			t.Fatalf("got %v, %v; want the good bundle", got, err)
		}
	})

	for name, path := range map[string]string{
		"the only signature manifest": "/manifests/sha256:",
		"the only bundle":             "/blobs/" + ocitest.Digest([]byte("only")),
		"the referrer list":           "/referrers/",
	} {
		t.Run(name, func(t *testing.T) {
			r, index := pushedScanner(t)
			referrer := r.Attach(t, pushRepository, index.Index.Descriptor(), BundleMediaType, []byte("only"))
			if path == "/manifests/sha256:" {
				path = "/manifests/" + referrer.Digest.String()
			}
			r.Fail(http.MethodGet, path, http.StatusForbidden)

			_, err := PullIndex(context.Background(), "acme/scanner", "1.2.0", pullFrom(r))

			if err == nil || !strings.Contains(err.Error(), "discovering signature") {
				t.Errorf("err = %v, want a discovery error", err)
			}
		})
	}
}

// A catalog is a single image manifest under <namespace>/<id>.
func TestPullManifest(t *testing.T) {
	r := ocitest.New(t)
	manifest := r.PutManifest("acme/baseline", "v1", ocispec.MediaTypeImageManifest, []byte(`{"schemaVersion":2}`))
	r.PutManifest("acme/baseline", "index", ocispec.MediaTypeImageIndex, []byte(`{"schemaVersion":2,"manifests":[]}`))
	r.Attach(t, "acme/baseline", manifest, BundleMediaType, []byte("signed"))

	got, err := PullManifest(context.Background(), "acme/baseline", "v1", pullFrom(r))
	if err != nil {
		t.Fatalf("PullManifest: %v", err)
	}
	if got.IndexDescriptor.Digest != manifest.Digest || len(got.SignatureBundles) != 1 {
		t.Errorf("digest = %s, bundles = %d", got.IndexDescriptor.Digest, len(got.SignatureBundles))
	}

	if _, err := PullManifest(context.Background(), "acme/baseline", "index", pullFrom(r)); !errors.Is(err, ErrNotIndex) {
		t.Errorf("an index is not a catalog: err = %v", err)
	}
	if _, err := PullManifest(context.Background(), "acme/baseline", "v1", PullOptions{}); err == nil {
		t.Error("expected an error without a registry host")
	}
}

// The registry host is learned from the hub, never configured.
func TestClientRegistry(t *testing.T) {
	r := ocitest.New(t)
	client := &Client{baseURL: r.URL(), httpClient: http.DefaultClient}

	host, plainHTTP, err := client.Registry(context.Background())

	if err != nil || host != r.Host() || !plainHTTP {
		t.Errorf("Registry = %q, %t, %v; want %q over plain HTTP", host, plainHTTP, err, r.Host())
	}
	if client.BaseURL() != r.URL() {
		t.Errorf("BaseURL = %q", client.BaseURL())
	}

	down := ocitest.New(t)
	down.Fail(http.MethodGet, "/.well-known/", http.StatusInternalServerError)
	_, _, err = (&Client{baseURL: down.URL(), httpClient: http.DefaultClient}).Registry(context.Background())
	if err == nil || !strings.Contains(err.Error(), "hub discovery") {
		t.Errorf("err = %v, want a discovery error", err)
	}
}
