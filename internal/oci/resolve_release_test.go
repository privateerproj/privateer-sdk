package oci

import (
	"strings"
	"testing"

	"oras.land/oras-go/v2/content/memory"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

func detailOf(latest string, versions ...string) *PluginDetail {
	d := &PluginDetail{Namespace: "ossf", PluginID: "scanner", LatestVersion: latest}
	for _, v := range versions {
		d.Releases = append(d.Releases, PluginRelease{Version: v, IndexDigest: "sha256:" + v, Signed: true})
	}
	return d
}

// With no version asked for, the release the hub calls latest is installed, with
// the digest the hub recorded for it, which the installer then compares with
// what the registry serves.
func TestResolveRelease_LatestAndPinned(t *testing.T) {
	d := detailOf("1.4.0", "1.3.0", "1.4.0")

	latest, err := d.ResolveRelease("")
	if err != nil || latest.Version != "1.4.0" || latest.IndexDigest != "sha256:1.4.0" {
		t.Fatalf("ResolveRelease(\"\") = %+v, %v; want 1.4.0 with its digest", latest, err)
	}
	pinned, err := d.ResolveRelease("1.3.0")
	if err != nil || pinned.Version != "1.3.0" || pinned.IndexDigest != "sha256:1.3.0" {
		t.Fatalf("ResolveRelease(1.3.0) = %+v, %v; want 1.3.0 with its digest", pinned, err)
	}
}

// If the hub names a latest version that its release list does not hold, there
// is a version to install but no digest to compare, and the empty digest is what
// tells the installer to warn that it cannot cross-check.
func TestResolveRelease_LatestMissingFromTheList(t *testing.T) {
	r, err := detailOf("2.0.0", "1.0.0").ResolveRelease("")
	if err != nil {
		t.Fatalf("ResolveRelease = %v", err)
	}
	if r.Version != "2.0.0" || r.IndexDigest != "" {
		t.Errorf("release = %+v, want 2.0.0 with no digest", r)
	}
}

func TestResolveRelease_Errors(t *testing.T) {
	if _, err := detailOf("").ResolveRelease(""); err == nil || !strings.Contains(err.Error(), "has no published versions") {
		t.Errorf("a plugin with nothing published = %v, want it said so", err)
	}
	_, err := detailOf("1.4.0", "1.4.0").ResolveRelease("9.9.9")
	if err == nil || !strings.Contains(err.Error(), `no version "9.9.9"`) || !strings.Contains(err.Error(), `latest is "1.4.0"`) {
		t.Errorf("an unknown version = %v, want the version and the latest named", err)
	}
}

// NewFetchedIndex wraps an index that is already in hand, as tests and
// re-verification do, with no registry behind it. Nothing in it is trusted yet:
// it carries what was given, and the target to fetch the children from.
func TestNewFetchedIndex_CarriesWhatItWasGiven(t *testing.T) {
	store := memory.New()
	desc := ocispec.Descriptor{MediaType: ocispec.MediaTypeImageIndex, Digest: digest.FromString("index"), Size: 5}
	fetched := NewFetchedIndex("ossf/scanner", "1.4.0", desc, []byte("index"), [][]byte{[]byte("bundle")}, store)

	if fetched.Coordinate != "ossf/scanner" || fetched.Version != "1.4.0" || fetched.IndexDescriptor.Digest != desc.Digest {
		t.Errorf("fetched = %+v", fetched)
	}
	if string(fetched.IndexBytes) != "index" || len(fetched.SignatureBundles) != 1 || string(fetched.SignatureBundles[0]) != "bundle" {
		t.Errorf("index bytes or bundles lost: %+v", fetched)
	}
	if fetched.SignaturesTruncated {
		t.Error("an index in hand was marked as having more signatures than were inspected")
	}
	if fetched.Target() != store {
		t.Error("Target is not the store the index was wrapped with")
	}
}
