package verify

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/gemaraproj/go-gemara/bundle"
	specs "github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/privateerproj/privateer-sdk/internal/oci"
)

const validCatalogYAML = `metadata:
  id: example-catalog
  version: "1"
  author: {id: acme, name: acme, type: Software}
title: Example
controls:
  - id: C1
    title: A control
    objective: o
    assessment-requirements:
      - {id: C1.1, text: t, applicability: [all]}
`

// catalogLayerType is the media type of a catalog's one artifact layer.
func catalogLayerType(t *testing.T) string {
	t.Helper()
	return bundle.MediaTypeArtifact
}

type catalogCraft struct {
	coordinate    string
	manifestType  string
	manifestBytes []byte
	layers        []string // media types; nil means one catalog layer
	layerYAML     string
	layerMissing  bool
}

func (c catalogCraft) build(t *testing.T) *oci.FetchedIndex {
	t.Helper()
	if c.coordinate == "" {
		c.coordinate = "acme/example-catalog"
	}
	if c.layerYAML == "" {
		c.layerYAML = validCatalogYAML
	}
	store := rawStore{}
	types := c.layers
	if types == nil {
		types = []string{catalogLayerType(t)}
	}
	var layers []ocispec.Descriptor
	for _, mediaType := range types {
		layers = append(layers, put(t, store, mediaType, []byte(c.layerYAML), c.layerMissing))
	}
	manifestBytes := c.manifestBytes
	if manifestBytes == nil {
		mediaType := c.manifestType
		if mediaType == "" {
			mediaType = ocispec.MediaTypeImageManifest
		}
		manifestBytes, _ = json.Marshal(ocispec.Manifest{Versioned: specs.Versioned{SchemaVersion: 2}, MediaType: mediaType, Layers: layers})
	}
	desc := put(t, store, ocispec.MediaTypeImageManifest, manifestBytes, false)
	return oci.NewFetchedIndex(c.coordinate, "1", desc, manifestBytes, nil, store)
}

func TestWalkCatalog_CraftedGoodCatalogVerifies(t *testing.T) {
	vc, err := walkVerifiedCatalog(context.Background(), catalogCraft{}.build(t), "keyless:https://issuer#wf")
	if err != nil {
		t.Fatalf("walk of a well-formed catalog = %v", err)
	}
	if vc.Catalog.Metadata.Id != "example-catalog" || vc.SignerIdentity != "keyless:https://issuer#wf" || !strings.Contains(string(vc.YAML), "example-catalog") {
		t.Errorf("verified catalog = %+v", vc)
	}
}

// A catalog is a manifest with one artifact layer that parses as a catalog and
// is the one that was asked for. Each part that is wrong is refused, after the
// signature, so a validly signed catalog cannot be installed under another id.
func TestWalkCatalog_FailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name    string
		craft   catalogCraft
		want    error
		message string
	}{
		{"a manifest that is not JSON", catalogCraft{manifestBytes: []byte("not json")}, ErrMalformedCatalog, "parse catalog manifest"},
		{"a media type that is not an image manifest", catalogCraft{manifestType: ocispec.MediaTypeImageIndex}, ErrMalformedCatalog, "is not an image manifest"},
		{"no artifact layer", catalogCraft{layers: []string{"application/octet-stream"}}, ErrMalformedCatalog, ""},
		{"a layer absent from the registry", catalogCraft{layerMissing: true}, nil, "fetch catalog layer"},
		{"a layer that is not a catalog", catalogCraft{layerYAML: "just: [a, list"}, ErrMalformedCatalog, "parse catalog layer"},
		{"a catalog for another id", catalogCraft{coordinate: "acme/other-catalog"}, ErrMalformedCatalog, "!= requested coordinate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vc, err := walkVerifiedCatalog(context.Background(), tc.craft.build(t), "keyless:https://issuer#wf")
			if err == nil {
				t.Fatalf("walk accepted it: %+v", vc)
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Errorf("error %v does not match %v", err, tc.want)
			}
			if !strings.Contains(err.Error(), tc.message) {
				t.Errorf("error %q does not contain %q", err, tc.message)
			}
		})
	}
}

// The manifest bytes must hash to the signed digest.
func TestWalkCatalog_ManifestBytesThatDoNotMatchTheirDigest(t *testing.T) {
	good := catalogCraft{}.build(t)
	tampered := oci.NewFetchedIndex(good.Coordinate, good.Version, good.IndexDescriptor, append([]byte(" "), good.IndexBytes...), nil, good.Target())

	_, err := walkVerifiedCatalog(context.Background(), tampered, "keyless:https://issuer#wf")
	if !errors.Is(err, ErrDigestMismatch) || !strings.Contains(err.Error(), "catalog manifest") {
		t.Fatalf("walk = %v, want ErrDigestMismatch naming the catalog manifest", err)
	}
}
