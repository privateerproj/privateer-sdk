package verify

import (
	"context"
	"errors"
	"testing"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/privateerproj/privateer-sdk/internal/oci"
	"oras.land/oras-go/v2/content/memory"
)

// A fixed index digest the fuzzed bundles claim to sign.
var fuzzIndexDigest = digest.FromString("fuzz index").String()

// FuzzVerifySignature feeds arbitrary bytes to the signature check, using the
// production verifier and its embedded trust root. Without a private key the
// fuzzer cannot produce a valid signature, so every input must be refused, and
// refused with ErrUnsigned or ErrSignatureInvalid rather than a panic or an
// unexpected error type.
func FuzzVerifySignature(f *testing.F) {
	for _, seed := range []string{
		"",
		"{}",
		"null",
		`{"mediaType":"application/vnd.dev.sigstore.bundle.v0.3+json"}`,
		`{"mediaType":"application/vnd.dev.sigstore.bundle.v0.3+json","verificationMaterial":{},"messageSignature":{}}`,
		`{"mediaType":"application/vnd.dev.sigstore.bundle.v0.3+json","verificationMaterial":{"certificate":{"rawBytes":"AAAA"},"tlogEntries":[]},"messageSignature":{"messageDigest":{"algorithm":"SHA2_256","digest":"AAAA"},"signature":"AAAA"}}`,
		`{"mediaType":"application/vnd.dev.sigstore.bundle+json;version=0.1"}`,
		`{"mediaType":"application/vnd.dev.sigstore.bundle.v0.3+json","dsseEnvelope":{"payload":"e30=","payloadType":"application/vnd.in-toto+json","signatures":[{"sig":"AAAA"}]}}`,
	} {
		f.Add([]byte(seed))
	}
	v, err := NewVerifier()
	if err != nil {
		f.Fatalf("NewVerifier: %v", err)
	}

	f.Fuzz(func(t *testing.T, bundleJSON []byte) {
		id, err := v.verifySignature(context.Background(), bundleJSON, fuzzIndexDigest)
		if err == nil {
			t.Fatalf("verifySignature accepted a fuzzed bundle, signer %q", id)
		}
		if id != "" {
			t.Fatalf("verifySignature returned signer %q with error %v", id, err)
		}
		if !errors.Is(err, ErrUnsigned) && !errors.Is(err, ErrSignatureInvalid) {
			t.Fatalf("verifySignature error %v is neither ErrUnsigned nor ErrSignatureInvalid", err)
		}
	})
}

// fetchedFor wraps index bytes whose digest is correct, so the walk gets past
// the digest check and parses them, against an empty store, so no child blob
// the bytes point at can be found.
func fetchedFor(coordinate string, data []byte, mediaType string) *oci.FetchedIndex {
	desc := ocispec.Descriptor{MediaType: mediaType, Digest: digest.FromBytes(data), Size: int64(len(data))}
	return oci.NewFetchedIndex(coordinate, "1.0.0", desc, data, nil, memory.New())
}

// FuzzWalkVerifiedIndex drives the digest walk that runs after a plugin's
// signature is verified, with arbitrary index bytes. The blobs those bytes
// name are never present, so the walk must refuse every input without
// panicking.
func FuzzWalkVerifiedIndex(f *testing.F) {
	child := digest.FromString("child").String()
	for _, seed := range []string{
		`{}`,
		`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[]}`,
		`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"` + child + `","size":10,"platform":{"os":"linux","architecture":"amd64"}}]}`,
		`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"` + child + `","size":-1}]}`,
		`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[{"digest":"not-a-digest","size":1}]}`,
		`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json"}`,
		`[]`, `null`,
	} {
		f.Add([]byte(seed))
	}
	v, err := NewVerifier()
	if err != nil {
		f.Fatalf("NewVerifier: %v", err)
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		fetched := fetchedFor("ossf/x", data, ocispec.MediaTypeImageIndex)
		got, err := v.walkVerifiedIndex(context.Background(), fetched, "fuzz-signer", IdentityPolicy{})
		if err == nil {
			t.Fatalf("walkVerifiedIndex accepted an index whose blobs do not exist: %+v", got)
		}
	})
}

// FuzzWalkVerifiedCatalog is the catalog counterpart of FuzzWalkVerifiedIndex.
func FuzzWalkVerifiedCatalog(f *testing.F) {
	layer := digest.FromString("layer").String()
	for _, seed := range []string{
		`{}`,
		`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","layers":[]}`,
		`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","layers":[{"mediaType":"application/vnd.gemara.artifact.v1+yaml","digest":"` + layer + `","size":10}]}`,
		`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","layers":[{"mediaType":"application/vnd.gemara.artifact.v1+yaml","digest":"` + layer + `","size":-5}]}`,
		`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json"}`,
		`[]`, `null`,
	} {
		f.Add([]byte(seed))
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		fetched := fetchedFor("openssf/osps-baseline", data, ocispec.MediaTypeImageManifest)
		got, err := walkVerifiedCatalog(context.Background(), fetched, "fuzz-signer")
		if err == nil {
			t.Fatalf("walkVerifiedCatalog accepted a manifest whose layer does not exist: %+v", got)
		}
	})
}
