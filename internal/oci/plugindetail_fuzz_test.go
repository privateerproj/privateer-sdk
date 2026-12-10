package oci

import (
	"encoding/json"
	"testing"
)

// FuzzResolveRelease decodes arbitrary hub responses for
// GET /v1/plugins/<ns>/<id> and checks that ResolveRelease only ever returns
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
