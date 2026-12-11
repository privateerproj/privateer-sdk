package verify

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/gemaraproj/go-gemara"
	"github.com/gemaraproj/go-gemara/bundle"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/privateerproj/privateer-sdk/internal/oci"
	"github.com/privateerproj/privateer-sdk/pluginkit"
	"github.com/revanite-io/grc-store-protocol/slug"
)

// artifactRoleAnnotation marks the layer that carries the catalog itself in a
// Gemara bundle manifest (the other layers are resolved imports). go-gemara
// keeps the key unexported, so it is redeclared here, matching the hub.
const artifactRoleAnnotation = "org.gemara.artifact.role"

// VerifiedCatalog is the trusted result of verifying a catalog pulled from
// grc.store: the YAML bytes to cache, the catalog parsed from them, and the
// signer to report. The bytes come from the digest-checked layer of the signed
// manifest.
type VerifiedCatalog struct {
	SignerIdentity string // canonical keyless identity of the signer
	YAML           []byte
	Catalog        *gemara.ControlCatalog
}

// Catalog verifies a fetched Gemara catalog manifest: the signature and signer
// identity first (nothing in the manifest is trusted before that), then the
// manifest bytes against their digest, then the artifact layer against the
// digest the manifest commits to. A catalog is a single image manifest with
// one YAML layer, so there is no platform walk. Any failure aborts.
func (v *Verifier) Catalog(ctx context.Context, fetched *oci.FetchedIndex, policy IdentityPolicy) (*VerifiedCatalog, error) {
	if fetched == nil {
		return nil, fmt.Errorf("%w: nil fetched manifest", ErrMalformedCatalog)
	}
	signerIdentity, err := v.signer(ctx, fetched, policy)
	if err != nil {
		return nil, err
	}
	return walkVerifiedCatalog(ctx, fetched, signerIdentity)
}

// walkVerifiedCatalog runs the digest walk after the signature has been
// verified: manifest bytes, then the artifact layer. Split from Catalog so
// tests can drive the walk without a signature bundle.
func walkVerifiedCatalog(ctx context.Context, fetched *oci.FetchedIndex, signerIdentity string) (*VerifiedCatalog, error) {
	if err := checkDigest(fetched.IndexDescriptor.Digest, fetched.IndexBytes, "catalog manifest"); err != nil {
		return nil, err
	}
	var m ocispec.Manifest
	if err := json.Unmarshal(fetched.IndexBytes, &m); err != nil {
		return nil, fmt.Errorf("%w: parse catalog manifest: %v", ErrMalformedCatalog, err)
	}
	if m.MediaType != ocispec.MediaTypeImageManifest {
		return nil, fmt.Errorf("%w: catalog media type %q is not an image manifest", ErrMalformedCatalog, m.MediaType)
	}
	layer, err := artifactLayer(m.Layers)
	if err != nil {
		return nil, err
	}
	data, err := oci.FetchBytes(ctx, fetched.Target(), layer, maxBlobBytes)
	if err != nil {
		return nil, fmt.Errorf("fetch catalog layer: %w", err)
	}
	if err := checkDigest(layer.Digest, data, "catalog layer"); err != nil {
		return nil, err
	}
	// Bind the verified bytes to the requested catalog id and version, as the
	// plugin walk does with its config blob. The namespace is not checked
	// against metadata.author.id because a catalog can be published under an
	// org namespace that differs from author.id; the per-catalog
	// (<namespace>/<id>) signer pin anchors it after first install (on first
	// install the hub's declared signer is trusted, or any valid keyless signer
	// if the hub declares none). A grc.store catalog id is slug(metadata.id)
	// (e.g. metadata.id CCC.ObjStor.CN publishes as finos-ccc/ccc.objstor.cn),
	// so a validly signed catalog for some other id or version must not
	// install under this one, whether or not the hub recorded a manifest
	// digest to cross-check.
	parsed, err := pluginkit.ParseCatalog(data)
	if err != nil {
		return nil, fmt.Errorf("%w: parse catalog layer: %v", ErrMalformedCatalog, err)
	}
	if _, wantId, _ := strings.Cut(fetched.Coordinate, "/"); slug.Slugify(parsed.Metadata.Id) != wantId {
		return nil, fmt.Errorf("%w: catalog metadata id %q != requested coordinate %q", ErrMalformedCatalog, parsed.Metadata.Id, fetched.Coordinate)
	}
	if parsed.Metadata.Version != fetched.Version {
		return nil, fmt.Errorf("%w: catalog metadata version %q != requested tag %q", ErrMalformedCatalog, parsed.Metadata.Version, fetched.Version)
	}
	return &VerifiedCatalog{SignerIdentity: signerIdentity, YAML: data, Catalog: parsed}, nil
}

// artifactLayer picks the layer carrying the catalog, with the same rules as
// go-gemara's bundle.Unpack: only Gemara artifact layers count, and among
// those the one annotated with the artifact role, else the only one. More than
// one annotated layer, or several unannotated ones, is an error; a layer of
// any other media type is ignored whatever its annotations say.
func artifactLayer(layers []ocispec.Descriptor) (ocispec.Descriptor, error) {
	var marked, artifacts []ocispec.Descriptor
	for _, l := range layers {
		if l.MediaType != bundle.MediaTypeArtifact {
			continue
		}
		artifacts = append(artifacts, l)
		if l.Annotations[artifactRoleAnnotation] == "artifact" {
			marked = append(marked, l)
		}
	}
	switch {
	case len(marked) == 1:
		return marked[0], nil
	case len(marked) > 1:
		return ocispec.Descriptor{}, fmt.Errorf("%w: %d layers marked as the catalog", ErrMalformedCatalog, len(marked))
	case len(artifacts) == 1:
		return artifacts[0], nil
	case len(artifacts) == 0:
		return ocispec.Descriptor{}, fmt.Errorf("%w: no %q layer", ErrMalformedCatalog, bundle.MediaTypeArtifact)
	default:
		return ocispec.Descriptor{}, fmt.Errorf("%w: %d artifact layers and none marked as the catalog", ErrMalformedCatalog, len(artifacts))
	}
}
