package verify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"testing"

	"github.com/opencontainers/go-digest"
	specs "github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/privateerproj/privateer-sdk/internal/oci"
	"github.com/revanite-io/grc-store-protocol/pluginspec"
	errdef "oras.land/oras-go/v2/errdef"
)

// craft describes an index the walk is asked to verify, every part of which a
// test can get wrong while keeping the digests consistent. A signed index is
// only as trustworthy as what its signer put in it, so each way that content can
// be malformed must fail closed, after the digests check out.
type craft struct {
	coordinate, version string

	indexMediaType string // "" means an image index
	noChildren     bool
	childMissing   bool   // the descriptor is in the index, the blob is not in the store
	childBytes     []byte // replaces the child manifest when set

	configMediaType string // "" means the plugin config type
	configMissing   bool
	configBytes     []byte // replaces the config blob when set
	config          *pluginspec.Config

	layers       []string // media types of the layers; nil means one plugin binary
	layerMissing bool
}

// rawStore serves whatever bytes it is given under a digest. The in-memory
// store of oras-go refuses to hold a manifest that is not valid JSON, and a
// malicious registry is not so careful, so these tests use their own.
type rawStore map[digest.Digest][]byte

func (s rawStore) Fetch(_ context.Context, desc ocispec.Descriptor) (io.ReadCloser, error) {
	data, ok := s[desc.Digest]
	if !ok {
		return nil, fmt.Errorf("%s: %w", desc.Digest, errdef.ErrNotFound)
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (s rawStore) Exists(_ context.Context, desc ocispec.Descriptor) (bool, error) {
	_, ok := s[desc.Digest]
	return ok, nil
}

func (s rawStore) Resolve(context.Context, string) (ocispec.Descriptor, error) {
	return ocispec.Descriptor{}, errdef.ErrNotFound
}

func goodConfig(version, coordinate string) pluginspec.Config {
	return pluginspec.Config{
		Plugin:     coordinate,
		Version:    version,
		License:    "Apache-2.0",
		Platform:   pluginspec.Platform{OS: runtime.GOOS, Arch: runtime.GOARCH},
		Entrypoint: "scanner",
		Protocol:   "netrpc",
	}
}

func put(t *testing.T, store rawStore, mediaType string, data []byte, skip bool) ocispec.Descriptor {
	t.Helper()
	desc := ocispec.Descriptor{MediaType: mediaType, Digest: digest.FromBytes(data), Size: int64(len(data))}
	if skip {
		return desc
	}
	store[desc.Digest] = data
	return desc
}

// build returns what verify.Index is given after a pull: the index bytes and
// descriptor, and a store that serves the rest.
func (c craft) build(t *testing.T) *oci.FetchedIndex {
	t.Helper()
	if c.coordinate == "" {
		c.coordinate = "acme/scanner"
	}
	if c.version == "" {
		c.version = "1.4.0"
	}
	store := rawStore{}

	cfg := goodConfig(c.version, c.coordinate)
	if c.config != nil {
		cfg = *c.config
	}
	configBytes := c.configBytes
	if configBytes == nil {
		configBytes, _ = json.Marshal(cfg)
	}
	configType := c.configMediaType
	if configType == "" {
		configType = oci.MediaTypePluginConfig
	}
	configDesc := put(t, store, configType, configBytes, c.configMissing)

	layerTypes := c.layers
	if layerTypes == nil {
		layerTypes = []string{oci.MediaTypePluginBinary}
	}
	var layers []ocispec.Descriptor
	for i, mediaType := range layerTypes {
		layers = append(layers, put(t, store, mediaType, []byte("binary-"+string(rune('a'+i))), c.layerMissing))
	}

	childBytes := c.childBytes
	if childBytes == nil {
		childBytes, _ = json.Marshal(ocispec.Manifest{
			Versioned: specs.Versioned{SchemaVersion: 2},
			MediaType: ocispec.MediaTypeImageManifest,
			Config:    configDesc,
			Layers:    layers,
		})
	}
	childDesc := put(t, store, ocispec.MediaTypeImageManifest, childBytes, c.childMissing)
	childDesc.Platform = &ocispec.Platform{OS: runtime.GOOS, Architecture: runtime.GOARCH}

	index := ocispec.Index{
		Versioned: specs.Versioned{SchemaVersion: 2},
		MediaType: ocispec.MediaTypeImageIndex,
		Manifests: []ocispec.Descriptor{childDesc},
	}
	if c.indexMediaType != "" {
		index.MediaType = c.indexMediaType
	}
	if c.noChildren {
		index.Manifests = nil
	}
	indexBytes, _ := json.Marshal(index)
	indexDesc := put(t, store, index.MediaType, indexBytes, false)
	return oci.NewFetchedIndex(c.coordinate, c.version, indexDesc, indexBytes, nil, store)
}

// walk runs the digest walk with a signer identity already established, as
// verify.Index does after the signature checks out.
func walk(t *testing.T, fetched *oci.FetchedIndex) (*VerifiedPlugin, error) {
	t.Helper()
	v := &Verifier{}
	return v.walkVerifiedIndex(context.Background(), fetched, "keyless:https://issuer#workflow", IdentityPolicy{})
}

// The reference case: with nothing wrong, the walk succeeds, so every failure
// below is the one thing that was changed.
func TestWalk_CraftedGoodIndexVerifies(t *testing.T) {
	vp, err := walk(t, craft{}.build(t))
	if err != nil {
		t.Fatalf("walk of a well-formed index = %v", err)
	}
	if vp.Entrypoint != "scanner" || vp.Coordinate != "acme/scanner" || vp.Version != "1.4.0" || string(vp.Binary) != "binary-a" {
		t.Errorf("verified plugin = %+v", vp)
	}
}

// Every way the signed content can be wrong is refused, with the sentinel a
// caller can test for and a message that says which part.
func TestWalk_FailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name    string
		craft   craft
		want    error
		message string
	}{
		{"index that is not an image index", craft{indexMediaType: ocispec.MediaTypeImageManifest}, ErrMalformedIndex, "is not an image index"},
		{"index with no platform children", craft{noChildren: true}, ErrMalformedIndex, "lists no platform children"},
		{"child manifest absent from the registry", craft{childMissing: true}, nil, "fetch child manifest"},
		{"child manifest that is not JSON", craft{childBytes: []byte("not json")}, ErrMalformedIndex, "parse child manifest"},
		{"config of the wrong media type", craft{configMediaType: "application/vnd.oci.image.config.v1+json"}, ErrMalformedIndex, "child config media type"},
		{"config blob absent from the registry", craft{configMissing: true}, nil, "fetch config blob"},
		{"config blob that is not JSON", craft{configBytes: []byte("{")}, ErrMalformedIndex, "parse config blob"},
		{"no binary layer", craft{layers: []string{"application/octet-stream"}}, ErrMalformedIndex, "no \"" + oci.MediaTypePluginBinary + "\" layer"},
		{"two binary layers", craft{layers: []string{oci.MediaTypePluginBinary, oci.MediaTypePluginBinary}}, ErrMalformedIndex, "more than one binary layer"},
		{"binary layer absent from the registry", craft{layerMissing: true}, nil, "fetch binary layer"},
		{"config without an entrypoint", craft{config: func() *pluginspec.Config { c := goodConfig("1.4.0", "acme/scanner"); c.Entrypoint = ""; return &c }()}, ErrMalformedIndex, "config has no entrypoint"},
		{"config for another version", craft{config: func() *pluginspec.Config { c := goodConfig("9.9.9", "acme/scanner"); return &c }()}, ErrMalformedIndex, "config version"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vp, err := walk(t, tc.craft.build(t))
			if err == nil {
				t.Fatalf("walk accepted it: %+v", vp)
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Errorf("error %v does not match %v", err, tc.want)
			}
			if !strings.Contains(err.Error(), tc.message) {
				t.Errorf("error %q does not contain %q", err, tc.message)
			}
			if vp != nil {
				t.Errorf("a verified plugin was returned beside the error: %+v", vp)
			}
		})
	}
}

// The index bytes must hash to the digest that was signed. A registry that
// serves other bytes under it is caught before anything is parsed.
func TestWalk_IndexBytesThatDoNotMatchTheirDigest(t *testing.T) {
	good := craft{}.build(t)
	tampered := oci.NewFetchedIndex(good.Coordinate, good.Version, good.IndexDescriptor, append([]byte(" "), good.IndexBytes...), nil, good.Target())

	_, err := walk(t, tampered)
	if !errors.Is(err, ErrDigestMismatch) || !strings.Contains(err.Error(), "index digest") {
		t.Fatalf("walk = %v, want ErrDigestMismatch naming the index", err)
	}
}

// Valid JSON with the right digest but not an index is malformed, not a crash.
func TestWalk_IndexThatIsNotJSON(t *testing.T) {
	store := rawStore{}
	bytesNotJSON := []byte("this is not an index")
	desc := put(t, store, ocispec.MediaTypeImageIndex, bytesNotJSON, false)
	fetched := oci.NewFetchedIndex("acme/scanner", "1.4.0", desc, bytesNotJSON, nil, store)

	_, err := walk(t, fetched)
	if !errors.Is(err, ErrMalformedIndex) || !strings.Contains(err.Error(), "parse index") {
		t.Fatalf("walk = %v, want a malformed index error naming the parse", err)
	}
}

// Index and Catalog refuse nothing at all before they look at it.
func TestIndexAndCatalog_RefuseANilFetch(t *testing.T) {
	v := &Verifier{}
	if _, err := v.Index(context.Background(), nil, IdentityPolicy{}); !errors.Is(err, ErrMalformedIndex) {
		t.Errorf("Index(nil) = %v, want ErrMalformedIndex", err)
	}
	if _, err := v.Catalog(context.Background(), nil, IdentityPolicy{}); !errors.Is(err, ErrMalformedCatalog) {
		t.Errorf("Catalog(nil) = %v, want ErrMalformedCatalog", err)
	}
}

// An index with no signature referrer is unsigned, whatever else is in it, and
// is reported before the walk starts.
func TestIndexAndCatalog_UnsignedIsRefusedBeforeTheWalk(t *testing.T) {
	v := &Verifier{}
	fetched := craft{}.build(t)
	if _, err := v.Index(context.Background(), fetched, IdentityPolicy{}); !errors.Is(err, ErrUnsigned) {
		t.Errorf("Index = %v, want ErrUnsigned", err)
	}
	if _, err := v.Catalog(context.Background(), fetched, IdentityPolicy{}); !errors.Is(err, ErrUnsigned) {
		t.Errorf("Catalog = %v, want ErrUnsigned", err)
	}
}
