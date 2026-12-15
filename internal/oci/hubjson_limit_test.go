package oci

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func browseServing(t *testing.T, body func(w http.ResponseWriter)) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		body(w)
	}))
	t.Cleanup(srv.Close)
	return &Client{baseURL: srv.URL, httpClient: srv.Client()}
}

// paddedListing is a valid plugin listing of exactly size bytes.
func paddedListing(size int) string {
	const head = `{"items":[],"pad":"`
	const tail = `"}`
	return head + strings.Repeat("a", size-len(head)-len(tail)) + tail
}

// A listing of exactly the limit is read whole.
func TestGetJSON_ReadsABodyOfExactlyTheLimit(t *testing.T) {
	listing := paddedListing(int(maxHubJSONBytes))
	c := browseServing(t, func(w http.ResponseWriter) { _, _ = w.Write([]byte(listing)) })

	if _, err := c.Browse(context.Background()); err != nil {
		t.Fatalf("Browse of a body of exactly the limit = %v, want it read", err)
	}
}

// One byte more is refused as too large. It must not be cut at the limit,
// which would be reported as a JSON error and hide the cause.
func TestGetJSON_RefusesABodyOverTheLimit(t *testing.T) {
	listing := paddedListing(int(maxHubJSONBytes) + 1)
	c := browseServing(t, func(w http.ResponseWriter) { _, _ = w.Write([]byte(listing)) })

	_, err := c.Browse(context.Background())
	if err == nil || !strings.Contains(err.Error(), "larger than the 8388608 byte limit") {
		t.Fatalf("Browse = %v, want the size limit named", err)
	}
	if strings.Contains(err.Error(), "decoding") {
		t.Errorf("error %q reports a decode failure for a size problem", err)
	}
}

// A hub that never stops is stopped at the limit, for every hub call.
func TestGetJSON_StopsAnEndlessBody(t *testing.T) {
	c := browseServing(t, func(w http.ResponseWriter) {
		chunk := []byte(strings.Repeat(" ", 1<<20))
		for i := 0; i < 64; i++ { // 64 MiB against an 8 MiB limit
			if _, err := w.Write(chunk); err != nil {
				return // the client stopped reading
			}
		}
	})

	for name, call := range map[string]func() error{
		"Browse":            func() error { _, err := c.Browse(context.Background()); return err },
		"GetPluginDetails":  func() error { _, err := c.GetPluginDetails(context.Background(), "ns", "id"); return err },
		"GetCatalogDetails": func() error { _, err := c.GetCatalogDetails(context.Background(), "ns", "id"); return err },
	} {
		if err := call(); err == nil || !strings.Contains(err.Error(), "byte limit") {
			t.Errorf("%s = %v, want the size limit named", name, err)
		}
	}
}

// What the limit replaced still reports a malformed body the same way.
func TestGetJSON_MalformedBodyIsStillADecodeError(t *testing.T) {
	c := browseServing(t, func(w http.ResponseWriter) { _, _ = w.Write([]byte(`{"items":`)) })
	if _, err := c.Browse(context.Background()); err == nil || !strings.Contains(err.Error(), "decoding response from") {
		t.Fatalf("Browse = %v, want a decode error", err)
	}
}
