package ocitest

import (
	"io"
	"net/http"
	"slices"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

func get(t *testing.T, url string) (int, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading %s: %v", url, err)
	}
	return resp.StatusCode, string(body)
}

// The fake is what other tests trust, so its own behavior is pinned here.
func TestRegistry_ServesWhatWasStored(t *testing.T) {
	r := New(t)
	blob := r.PutBlob("a/b", "text/plain", []byte("data"))
	m := r.PutManifest("a/b", "v1", ocispec.MediaTypeImageManifest, []byte(`{"schemaVersion":2}`))

	for path, want := range map[string]string{
		"/v2/a/b/blobs/" + blob.Digest.String():  "data",
		"/v2/a/b/manifests/v1":                   `{"schemaVersion":2}`,
		"/v2/a/b/manifests/" + m.Digest.String(): `{"schemaVersion":2}`,
	} {
		if status, body := get(t, r.URL()+path); status != http.StatusOK || body != want {
			t.Errorf("GET %s = %d %q, want 200 %q", path, status, body, want)
		}
	}
	for _, path := range []string{"/v2/a/b/manifests/absent", "/v2/a/b/blobs/sha256:00", "/v2/other/manifests/v1", "/nowhere"} {
		if status, _ := get(t, r.URL()+path); status != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, status)
		}
	}
}

func TestRegistry_TokenAndFailures(t *testing.T) {
	r := New(t)
	r.RequireToken("t")
	r.Fail(http.MethodGet, "/referrers/", http.StatusInternalServerError)

	if status, _ := get(t, r.URL()+"/v2/a/b/manifests/v1"); status != http.StatusUnauthorized {
		t.Errorf("status without the token = %d, want 401", status)
	}
	if status, _ := get(t, r.URL()+"/v2/a/b/referrers/x"); status != http.StatusInternalServerError {
		t.Errorf("status of a failed request = %d, want 500", status)
	}
	if want := []string{"GET /v2/a/b/manifests/v1", "GET /v2/a/b/referrers/x"}; !slices.Equal(r.Requests(), want) {
		t.Errorf("requests = %v, want %v", r.Requests(), want)
	}
}
