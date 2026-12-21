// Package ocitest is an in-memory grc.store hub and OCI registry for tests. It
// answers the calls pvtr makes to push, pull and look up plugins and catalogs,
// so that code runs against real HTTP without a network or a signature.
//
// It is deliberately small. It does no token exchange and no chunked upload,
// and it is not a conformance target: it behaves as the registries pvtr talks
// to do for the requests pvtr sends.
package ocitest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/opencontainers/go-digest"
	specs "github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

// Registry is a running fake hub and registry. Both share one address.
type Registry struct {
	server *httptest.Server

	mu sync.Mutex
	// blobs and manifests are keyed by repository, then by digest.
	blobs     map[string]map[string][]byte
	manifests map[string]map[string]manifest
	// tags maps a repository and tag to a manifest digest.
	tags map[string]map[string]string
	// documents are the hub's JSON answers, keyed by request path.
	documents map[string]any
	// token, when set, is the bearer token every registry call must carry.
	token string
	// failures are the requests to refuse.
	failures []failure
	requests []string
}

type manifest struct {
	mediaType string
	data      []byte
}

type failure struct {
	method, path string
	status       int
}

// New starts an empty registry and stops it when the test ends.
func New(t testing.TB) *Registry {
	t.Helper()
	r := &Registry{
		blobs:     map[string]map[string][]byte{},
		manifests: map[string]map[string]manifest{},
		tags:      map[string]map[string]string{},
		documents: map[string]any{},
	}
	r.server = httptest.NewServer(http.HandlerFunc(r.serve))
	t.Cleanup(r.server.Close)
	return r
}

// URL is the hub's base URL.
func (r *Registry) URL() string { return r.server.URL }

// Host is the registry host, without a scheme. It is reached over plain HTTP.
func (r *Registry) Host() string { return strings.TrimPrefix(r.server.URL, "http://") }

// SetDocument makes a GET of path answer with value as JSON.
func (r *Registry) SetDocument(path string, value any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.documents[path] = value
}

// RequireToken makes every registry call need "Authorization: Bearer token".
func (r *Registry) RequireToken(token string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.token = token
}

// Fail answers status to every request with this method whose path contains
// path.
func (r *Registry) Fail(method, path string, status int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failures = append(r.failures, failure{method: method, path: path, status: status})
}

// Requests returns every request so far as "METHOD path".
func (r *Registry) Requests() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.requests)
}

// PutBlob stores data in repository and returns its descriptor.
func (r *Registry) PutBlob(repository, mediaType string, data []byte) ocispec.Descriptor {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := Digest(data)
	r.storeBlob(repository, d, data)
	return ocispec.Descriptor{MediaType: mediaType, Digest: digest.Digest(d), Size: int64(len(data))}
}

// PutManifest stores a manifest or index in repository, tags it when tag is not
// empty, and returns its descriptor.
func (r *Registry) PutManifest(repository, tag, mediaType string, data []byte) ocispec.Descriptor {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := Digest(data)
	r.storeManifest(repository, d, manifest{mediaType: mediaType, data: data})
	if tag != "" {
		r.storeTag(repository, tag, d)
	}
	return ocispec.Descriptor{MediaType: mediaType, Digest: digest.Digest(d), Size: int64(len(data))}
}

// Attach stores bundle as a referrer of subject, as a signing tool does.
func (r *Registry) Attach(t testing.TB, repository string, subject ocispec.Descriptor, artifactType string, bundle []byte) ocispec.Descriptor {
	t.Helper()
	config := r.PutBlob(repository, ocispec.MediaTypeEmptyJSON, []byte("{}"))
	layer := r.PutBlob(repository, artifactType, bundle)
	data, err := json.Marshal(ocispec.Manifest{
		Versioned:    specs.Versioned{SchemaVersion: 2},
		MediaType:    ocispec.MediaTypeImageManifest,
		ArtifactType: artifactType,
		Config:       config,
		Layers:       []ocispec.Descriptor{layer},
		Subject:      &subject,
	})
	if err != nil {
		t.Fatalf("marshalling referrer: %v", err)
	}
	return r.PutManifest(repository, "", ocispec.MediaTypeImageManifest, data)
}

// Blob returns a stored blob.
func (r *Registry) Blob(repository, d string) ([]byte, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	data, ok := r.blobs[repository][d]
	return data, ok
}

// Manifest returns the manifest a tag or digest names.
func (r *Registry) Manifest(repository, reference string) ([]byte, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, m, ok := r.resolve(repository, reference)
	return m.data, ok
}

// Digest is the sha256 digest of data in the registry's form.
func Digest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (r *Registry) storeBlob(repository, d string, data []byte) {
	if r.blobs[repository] == nil {
		r.blobs[repository] = map[string][]byte{}
	}
	r.blobs[repository][d] = slices.Clone(data)
}

func (r *Registry) storeManifest(repository, d string, m manifest) {
	if r.manifests[repository] == nil {
		r.manifests[repository] = map[string]manifest{}
	}
	m.data = slices.Clone(m.data)
	r.manifests[repository][d] = m
}

func (r *Registry) storeTag(repository, tag, d string) {
	if r.tags[repository] == nil {
		r.tags[repository] = map[string]string{}
	}
	r.tags[repository][tag] = d
}

func (r *Registry) resolve(repository, reference string) (string, manifest, bool) {
	if d, ok := r.tags[repository][reference]; ok {
		reference = d
	}
	m, ok := r.manifests[repository][reference]
	return reference, m, ok
}

func (r *Registry) serve(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, req.Method+" "+req.URL.Path)

	for _, f := range r.failures {
		if f.method == req.Method && strings.Contains(req.URL.Path, f.path) {
			http.Error(w, http.StatusText(f.status), f.status)
			return
		}
	}

	if req.URL.Path == "/.well-known/grc-store-configuration" {
		writeJSON(w, map[string]string{"hub_url": r.server.URL, "registry_url": r.server.URL, "api_version": "v1"})
		return
	}
	if document, ok := r.documents[req.URL.Path]; ok {
		writeJSON(w, document)
		return
	}

	rest, isRegistry := strings.CutPrefix(req.URL.Path, "/v2/")
	if !isRegistry {
		http.NotFound(w, req)
		return
	}
	if r.token != "" && req.Header.Get("Authorization") != "Bearer "+r.token {
		w.Header().Set("Www-Authenticate", `Bearer realm="`+r.server.URL+`/v2/token"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	switch {
	case strings.Contains(rest, "/blobs/uploads/"):
		r.serveUpload(w, req, rest)
	case strings.Contains(rest, "/blobs/"):
		repository, d, _ := strings.Cut(rest, "/blobs/")
		data, ok := r.blobs[repository][d]
		if !ok {
			http.NotFound(w, req)
			return
		}
		serveContent(w, req, "application/octet-stream", d, data)
	case strings.Contains(rest, "/manifests/"):
		r.serveManifest(w, req, rest)
	case strings.Contains(rest, "/referrers/"):
		r.serveReferrers(w, req, rest)
	default:
		http.NotFound(w, req)
	}
}

// serveUpload takes a blob in the two requests of a monolithic upload.
func (r *Registry) serveUpload(w http.ResponseWriter, req *http.Request, rest string) {
	repository, _, _ := strings.Cut(rest, "/blobs/uploads/")
	switch req.Method {
	case http.MethodPost:
		w.Header().Set("Location", "/v2/"+repository+"/blobs/uploads/upload")
		w.WriteHeader(http.StatusAccepted)
	case http.MethodPut:
		data, err := io.ReadAll(req.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		d := req.URL.Query().Get("digest")
		if d != Digest(data) {
			http.Error(w, "digest mismatch", http.StatusBadRequest)
			return
		}
		r.storeBlob(repository, d, data)
		w.Header().Set("Docker-Content-Digest", d)
		w.WriteHeader(http.StatusCreated)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (r *Registry) serveManifest(w http.ResponseWriter, req *http.Request, rest string) {
	repository, reference, _ := strings.Cut(rest, "/manifests/")
	if req.Method == http.MethodPut {
		data, err := io.ReadAll(req.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		d := Digest(data)
		r.storeManifest(repository, d, manifest{mediaType: req.Header.Get("Content-Type"), data: data})
		if reference != d {
			r.storeTag(repository, reference, d)
		}
		var pushed struct {
			Subject *ocispec.Descriptor `json:"subject"`
		}
		if json.Unmarshal(data, &pushed) == nil && pushed.Subject != nil {
			w.Header().Set("OCI-Subject", pushed.Subject.Digest.String())
		}
		w.Header().Set("Docker-Content-Digest", d)
		w.WriteHeader(http.StatusCreated)
		return
	}
	d, m, ok := r.resolve(repository, reference)
	if !ok {
		http.NotFound(w, req)
		return
	}
	serveContent(w, req, m.mediaType, d, m.data)
}

// serveReferrers lists the stored manifests whose subject is the one asked for.
func (r *Registry) serveReferrers(w http.ResponseWriter, req *http.Request, rest string) {
	repository, subject, _ := strings.Cut(rest, "/referrers/")
	referrers := []ocispec.Descriptor{}
	for d, m := range r.manifests[repository] {
		var parsed ocispec.Manifest
		if json.Unmarshal(m.data, &parsed) != nil || parsed.Subject == nil || parsed.Subject.Digest.String() != subject {
			continue
		}
		referrers = append(referrers, ocispec.Descriptor{
			MediaType:    m.mediaType,
			ArtifactType: parsed.ArtifactType,
			Digest:       digest.Digest(d),
			Size:         int64(len(m.data)),
		})
	}
	slices.SortFunc(referrers, func(a, b ocispec.Descriptor) int { return strings.Compare(a.Digest.String(), b.Digest.String()) })
	w.Header().Set("Content-Type", ocispec.MediaTypeImageIndex)
	_ = json.NewEncoder(w).Encode(ocispec.Index{
		Versioned: specs.Versioned{SchemaVersion: 2},
		MediaType: ocispec.MediaTypeImageIndex,
		Manifests: referrers,
	})
}

func serveContent(w http.ResponseWriter, req *http.Request, mediaType, d string, data []byte) {
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("Content-Length", fmt.Sprint(len(data)))
	w.Header().Set("Docker-Content-Digest", d)
	if req.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}
