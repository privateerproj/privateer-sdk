package oci

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const catalogDetailBody = `{
  "namespace":"openssf","catalog_id":"osps-baseline",
  "latest_version":"v2",
  "signer_identity":"keyless:https://token.actions.githubusercontent.com#https://github.com/ossf/security-baseline/.github/workflows/publish.yaml",
  "releases":[
    {"version":"v1","manifest_digest":"sha256:1"},
    {"version":"v2","manifest_digest":"sha256:2"}
  ]
}`

func TestGetCatalogDetails_Found(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/catalogs/openssf/osps-baseline" {
			t.Errorf("path = %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(catalogDetailBody))
	}))
	defer srv.Close()

	c := &Client{baseURL: srv.URL, httpClient: srv.Client()}
	d, err := c.GetCatalogDetails(context.Background(), "openssf", "osps-baseline")
	if err != nil {
		t.Fatalf("GetCatalogDetails: %v", err)
	}
	if d.Coordinate() != "openssf/osps-baseline" {
		t.Errorf("coordinate = %q", d.Coordinate())
	}
	if d.LatestVersion != "v2" {
		t.Errorf("latest = %q", d.LatestVersion)
	}
	if d.SignerIdentity == "" {
		t.Error("signer_identity should be decoded")
	}
}

func TestGetCatalogDetails_NotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := &Client{baseURL: srv.URL, httpClient: srv.Client()}
	_, err := c.GetCatalogDetails(context.Background(), "nope", "missing")
	if !errors.Is(err, ErrCatalogNotFound) {
		t.Fatalf("expected ErrCatalogNotFound, got %v", err)
	}
}

// A hub that answers with a different coordinate than the one requested is
// rejected, so no caller seeds a TOFU pin or manifest digest from it.
func TestGetCatalogDetails_CoordinateMismatch(t *testing.T) {
	for name, body := range map[string]string{
		"namespace":  `{"namespace":"evil","catalog_id":"osps-baseline","latest_version":"v1"}`,
		"catalog id": `{"namespace":"openssf","catalog_id":"other","latest_version":"v1"}`,
		"case":       `{"namespace":"OPENSSF","catalog_id":"osps-baseline","latest_version":"v1"}`,
		"empty":      `{"latest_version":"v1"}`,
		"escapes":    "{\"namespace\":\"\\u001b[2Jevil\",\"catalog_id\":\"osps-baseline\"}",
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(body))
			}))
			defer srv.Close()
			c := &Client{baseURL: srv.URL, httpClient: srv.Client()}
			d, err := c.GetCatalogDetails(context.Background(), "openssf", "osps-baseline")
			if !errors.Is(err, ErrCatalogCoordinateMismatch) {
				t.Fatalf("expected ErrCatalogCoordinateMismatch, got detail=%v err=%v", d, err)
			}
			if d != nil {
				t.Errorf("expected no detail on a mismatch, got %+v", d)
			}
			if strings.ContainsAny(err.Error(), "\x1b") {
				t.Errorf("control characters from the hub reached the error: %q", err.Error())
			}
		})
	}
}

func TestCatalogDetail_Release(t *testing.T) {
	d := &CatalogDetail{Namespace: "openssf", CatalogID: "osps-baseline", LatestVersion: "v2", Releases: []CatalogRelease{
		{Version: "v1", ManifestDigest: "sha256:1"}, {Version: "v2", ManifestDigest: "sha256:2"},
	}}
	// No "latest" fallback: a blank version is not a release.
	if _, err := d.Release(""); !errors.Is(err, ErrCatalogNotFound) {
		t.Errorf("blank version: %v", err)
	}
	if r, err := d.Release("v1"); err != nil || r.ManifestDigest != "sha256:1" {
		t.Errorf("exact: %v %v", r, err)
	}
	// The tag is matched verbatim: a normalized spelling is not the same release.
	if _, err := d.Release("1"); !errors.Is(err, ErrCatalogNotFound) {
		t.Errorf("missing version: %v", err)
	}
	// Hub-returned values are quoted so control characters do not reach a terminal.
	evil := &CatalogDetail{Namespace: "\x1b[2Jevil", CatalogID: "cat", LatestVersion: "\x1b[31mv2"}
	if _, err := evil.Release("v1"); err == nil || strings.ContainsAny(err.Error(), "\x1b") {
		t.Errorf("control characters from the hub reached the error: %v", err)
	}
}
