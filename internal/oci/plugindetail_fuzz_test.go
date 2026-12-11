package oci

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"
)

// FuzzResolveRelease decodes arbitrary hub responses for
// GET /v1/plugins/<ns>/<id> (FuzzGetPluginDetails covers the request itself)
// and checks that ResolveRelease only ever returns
// the version that was asked for, or latest_version when none was. Installing
// any other release would bypass the user's pin.
func FuzzResolveRelease(f *testing.F) {
	for _, seed := range []struct{ body, version string }{
		{`{"namespace":"ossf","plugin_id":"x","latest_version":"1.1.0","releases":[{"version":"1.0.0","index_digest":"sha256:aa","signed":true},{"version":"1.1.0","signed":true}]}`, ""},
		{`{"namespace":"ossf","plugin_id":"x","latest_version":"1.1.0","releases":[{"version":"1.0.0"},{"version":"1.1.0"}]}`, "1.0.0"},
		{`{"latest_version":"2.0.0","releases":[]}`, ""},
		{`{"latest_version":"","releases":[{"version":""}]}`, ""},
		{`{"releases":[{"version":"1.0.0"},{"version":"1.0.0","index_digest":"sha256:bb"}]}`, "1.0.0"},
		{`{"releases":null}`, "9.9.9"},
		{`null`, ""},
		{`[]`, "1"},
	} {
		f.Add([]byte(seed.body), seed.version)
	}

	f.Fuzz(func(t *testing.T, body []byte, requested string) {
		var d PluginDetail
		if err := json.Unmarshal(body, &d); err != nil {
			return
		}
		r, err := d.ResolveRelease(requested)
		if err != nil {
			if r != nil {
				t.Fatalf("ResolveRelease returned a release with error %v", err)
			}
			return
		}
		if r == nil {
			t.Fatal("ResolveRelease returned neither a release nor an error")
		}
		want := requested
		if want == "" {
			want = d.LatestVersion
		}
		if want == "" {
			t.Fatalf("ResolveRelease resolved %+v with no requested and no latest version", r)
		}
		if r.Version != want {
			t.Fatalf("ResolveRelease(%q) = version %q, want %q", requested, r.Version, want)
		}
	})
}

// FuzzCatalogRelease is the catalog counterpart: Release matches the tag
// verbatim and never falls back to another version.
func FuzzCatalogRelease(f *testing.F) {
	f.Add([]byte(`{"namespace":"openssf","catalog_id":"osps-baseline","latest_version":"v2","releases":[{"version":"v1"},{"version":"v2","manifest_digest":"sha256:aa"}]}`), "v1")
	f.Add([]byte(`{"latest_version":"v2","releases":[]}`), "")
	f.Fuzz(func(t *testing.T, body []byte, version string) {
		var d CatalogDetail
		if err := json.Unmarshal(body, &d); err != nil {
			return
		}
		r, err := d.Release(version)
		if err != nil {
			return
		}
		if r.Version != version {
			t.Fatalf("Release(%q) = version %q", version, r.Version)
		}
	})
}

// roundTripFunc serves a fuzzed hub response without a network listener.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// FuzzGetPluginDetails serves arbitrary bodies as the hub's answer to
// GET /v1/plugins/<ns>/<id> and checks that any detail GetPluginDetails
// returns is for the coordinate that was requested. Install builds paths and
// signer pin keys from that coordinate, so a hub answering for another plugin
// must be refused.
func FuzzGetPluginDetails(f *testing.F) {
	f.Add([]byte(`{"namespace":"ossf","plugin_id":"x","latest_version":"1.0.0","releases":[{"version":"1.0.0"}]}`), "ossf", "x")
	f.Add([]byte(`{"namespace":"local","plugin_id":"x"}`), "ossf", "x")
	f.Add([]byte(`{"namespace":"ossf","plugin_id":"../x"}`), "ossf", "x")
	f.Add([]byte(`{"namespace":"OSSF","plugin_id":"x"}`), "ossf", "x")
	f.Add([]byte(`{}`), "", "")
	f.Add([]byte(`null`), "ossf", "x")
	f.Fuzz(func(t *testing.T, body []byte, namespace, pluginID string) {
		c := &Client{baseURL: "http://hub.invalid", httpClient: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewReader(body)),
					Request:    r,
				}, nil
			}),
		}}
		d, err := c.GetPluginDetails(context.Background(), namespace, pluginID)
		if err != nil {
			if d != nil {
				t.Fatalf("GetPluginDetails returned a detail with error %v", err)
			}
			return
		}
		if d == nil {
			t.Fatal("GetPluginDetails returned neither a detail nor an error")
		}
		if d.Namespace != namespace || d.PluginID != pluginID {
			t.Fatalf("requested %s/%s, accepted a detail for %q", namespace, pluginID, d.Coordinate())
		}
	})
}
