package publish

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencontainers/go-digest"
	"github.com/privateerproj/privateer-sdk/internal/oci"
	"github.com/privateerproj/privateer-sdk/pluginkit"
	"github.com/privateerproj/privateer-sdk/shared"
)

// stubManifest returns a resolveManifest func that yields a fixed manifest,
// standing in for exec'ing a real plugin binary (so tests need no host-platform
// build in their dist).
func stubManifest(m pluginkit.PublishManifest) func(context.Context, []oci.PlatformBinary) (pluginkit.PublishManifest, error) {
	return func(context.Context, []oci.PlatformBinary) (pluginkit.PublishManifest, error) { return m, nil }
}

// acmeHelloManifest is the publish manifest a well-formed acme/hello plugin
// would emit — owner coordinate + one evaluated catalog — used to drive the
// ownership/push tests without a real plugin binary.
func acmeHelloManifest() pluginkit.PublishManifest {
	return pluginkit.PublishManifest{
		Coordinate: "acme/hello",
		License:    "Apache-2.0",
		Evaluates: []pluginkit.EvaluatesDeclaration{{
			Catalog:        "acme/example",
			CatalogVersion: "2026.01",
			RequirementIDs: []string{"R1"},
		}},
	}
}

func TestPublish_BadDistFailsBeforeNetwork(t *testing.T) {
	// A nonexistent dist dir must fail at the load step — before the plugin is
	// run or any hub discovery — so the error names the dist load.
	err := Publish(context.Background(), io.Discard, Params{DistDir: "/nonexistent/dist"})
	if err == nil {
		t.Fatal("expected error for missing dist dir")
	}
	if !strings.Contains(err.Error(), "GoReleaser build") {
		t.Errorf("expected a dist-load error, got %v", err)
	}
}

func TestPublish_NoCoordinateFromManifest(t *testing.T) {
	// A plugin that declares no coordinate cannot be published; the error must
	// name the coordinate, and it must surface before any hub interaction.
	err := Publish(context.Background(), io.Discard, Params{
		DistDir:         writeMinimalDist(t),
		resolveManifest: stubManifest(pluginkit.PublishManifest{}),
	})
	if err == nil {
		t.Fatal("expected an error when the plugin declares no coordinate")
	}
	if !strings.Contains(err.Error(), "coordinate") {
		t.Errorf("error should name the missing coordinate, got %v", err)
	}
}

func TestPublish_MissingEvaluatesFailsBeforePush(t *testing.T) {
	// A manifest with a coordinate but no evaluates must fail at preflight —
	// before discovery/push — with the "must declare what it evaluates" error.
	// No PVTR_HUB_URL is set, so reaching discovery would produce a different
	// (network) error; asserting the evaluates message proves we failed first.
	err := Publish(context.Background(), io.Discard, Params{
		DistDir:         writeMinimalDist(t),
		resolveManifest: stubManifest(pluginkit.PublishManifest{Coordinate: "acme/hello", License: "Apache-2.0"}),
	})
	if err == nil {
		t.Fatal("expected preflight to reject a manifest with no evaluates")
	}
	if !strings.Contains(err.Error(), "evaluates") {
		t.Errorf("error should name evaluates, got %v", err)
	}
}

func TestPublish_NoLicenseFailsBeforePush(t *testing.T) {
	// A manifest with a coordinate + evaluates but no license must fail at
	// preflight — before discovery/push — naming the license. No PVTR_HUB_URL is
	// set, so reaching discovery would be a different (network) error.
	m := acmeHelloManifest()
	m.License = ""
	err := Publish(context.Background(), io.Discard, Params{
		DistDir:         writeMinimalDist(t),
		resolveManifest: stubManifest(m),
	})
	if err == nil {
		t.Fatal("expected preflight to reject a manifest with no license")
	}
	if !strings.Contains(err.Error(), "license") {
		t.Errorf("error should name the missing license, got %v", err)
	}
}

func TestPublish_InvalidLicenseFailsBeforePush(t *testing.T) {
	// A well-formed-but-unknown SPDX id must fail the strict grcli gate before any
	// push, rather than being signed and pushed for the hub to reject.
	m := acmeHelloManifest()
	m.License = "Definitely-Not-A-License-9000"
	err := Publish(context.Background(), io.Discard, Params{
		DistDir:         writeMinimalDist(t),
		resolveManifest: stubManifest(m),
	})
	if err == nil {
		t.Fatal("expected preflight to reject an invalid SPDX license")
	}
	if !strings.Contains(err.Error(), "SPDX") {
		t.Errorf("error should name the SPDX validation failure, got %v", err)
	}
}

func TestPublish_RegistryPathRejectsInvalidLicense(t *testing.T) {
	// The --registry smoke path is exempt from the hub contract, but
	// canonicalization still applies (signed ⇒ canonical), so an invalid SPDX id
	// fails before any push — the registry host below is never reached.
	m := acmeHelloManifest()
	m.License = "Definitely-Not-A-License-9000"
	err := Publish(context.Background(), io.Discard, Params{
		DistDir:         writeMinimalDist(t),
		Registry:        "http://127.0.0.1:1",
		resolveManifest: stubManifest(m),
	})
	if err == nil {
		t.Fatal("expected the --registry path to reject an invalid SPDX license")
	}
	if !strings.Contains(err.Error(), "SPDX") {
		t.Errorf("error should be the SPDX failure (not a network error), got %v", err)
	}
}

func TestPublish_RegistryPathAllowsEmptyLicense(t *testing.T) {
	// --registry is exempt from the license REQUIREMENT (it never /syncs). An empty
	// license must get PAST the gate and fail later at the push, NOT at the license.
	// 400 (not 5xx) so oras fails fast without retry backoff — the push just needs
	// to fail for a reason that is NOT the license.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()

	m := acmeHelloManifest()
	m.License = ""
	err := Publish(context.Background(), io.Discard, Params{
		DistDir:         writeMinimalDist(t),
		Registry:        srv.URL,
		resolveManifest: stubManifest(m),
	})
	if err == nil {
		t.Fatal("expected a push failure against the stub registry")
	}
	if strings.Contains(err.Error(), "license") || strings.Contains(err.Error(), "SPDX") {
		t.Errorf("empty license must be allowed on the --registry path; the failure should be the push, got %v", err)
	}
}

// A non-plugin binary in the dist aborts publish in preflight — before any
// discovery, token mint, push, or sign.
func TestPublish_NonPluginRejectedBeforePush(t *testing.T) {
	pushHit := false
	hub := mockHub(t, []string{"pull", "push"}, &pushHit, nil, nil) // owner token, so only the marker check can stop it
	defer hub.Close()
	t.Setenv("PVTR_HUB_URL", hub.URL)
	t.Setenv("PVTR_TOKEN", "stub-upstream-bearer")

	err := Publish(context.Background(), io.Discard, Params{
		DistDir:         writeNonPluginDist(t),
		resolveManifest: stubManifest(acmeHelloManifest()),
	})
	if err == nil {
		t.Fatal("expected a non-plugin binary to be rejected")
	}
	if !strings.Contains(err.Error(), "not a Privateer plugin") {
		t.Errorf("error should name the missing handshake marker, got: %v", err)
	}
	if pushHit {
		t.Error("a non-plugin must be rejected BEFORE any push")
	}
}

// The core requirement: a pull-only token (unowned namespace) aborts publish
// with the ownership error BEFORE any push or sign. No bytes land; no signing
// prompt.
func TestPublish_PullOnlyTokenAbortsBeforePush(t *testing.T) {
	pushHit := false
	hub := mockHub(t, []string{"pull"}, &pushHit, nil, nil)
	defer hub.Close()

	t.Setenv("PVTR_HUB_URL", hub.URL)
	t.Setenv("PVTR_TOKEN", "stub-upstream-bearer") // bypass the device-grant store

	err := Publish(context.Background(), io.Discard, Params{
		DistDir:         writeMinimalDist(t),
		resolveManifest: stubManifest(acmeHelloManifest()),
	})
	if err == nil {
		t.Fatal("expected an ownership error for a pull-only token")
	}
	// The message names the staging repository and both causes: an unowned
	// namespace, or a hub from before the plugin staging cutover.
	for _, want := range []string{"staging/acme/plugins/hello", "do not own namespace", "predates the plugin staging cutover"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error should contain %q, got: %v", want, err)
		}
	}
	if !strings.Contains(err.Error(), `"acme"`) {
		t.Errorf("error should name the namespace acme, got: %v", err)
	}
	if pushHit {
		t.Error("push must NOT be attempted when the token lacks push (fail fast before push)")
	}
}

// An owner (pull,push) token gets past the ownership gate and proceeds to push
// (which then hits the mock zot — proving the gate let it through).
func TestPublish_OwnerTokenProceedsToPush(t *testing.T) {
	pushHit := false
	var pushPaths []string
	hub := mockHub(t, []string{"pull", "push"}, &pushHit, &pushPaths, nil)
	defer hub.Close()

	t.Setenv("PVTR_HUB_URL", hub.URL)
	t.Setenv("PVTR_TOKEN", "stub-upstream-bearer")

	// We only need to prove the ownership gate PASSED — i.e. push was REACHED.
	// The naive mock zot can't satisfy oras's full blob-upload protocol, so the
	// push itself errors AFTER the gate; that's fine. The assertions are: the
	// error is NOT the ownership error, and push was attempted.
	err := Publish(context.Background(), io.Discard, Params{
		DistDir:         writeMinimalDist(t),
		resolveManifest: stubManifest(acmeHelloManifest()),
		NoSync:          true,
	})
	if err != nil && strings.Contains(err.Error(), "do not own namespace") {
		t.Fatalf("owner token must pass the ownership gate, but it was rejected: %v", err)
	}
	if !pushHit {
		t.Error("owner token should have proceeded to push (the gate should have let it through)")
	}
	// Every write goes to the staging repository, never the served one: only
	// the hub writes acme/plugins/hello.
	for _, p := range pushPaths {
		if !strings.HasPrefix(p, "/v2/staging/acme/plugins/hello/") {
			t.Errorf("push went to %s, want the staging repository /v2/staging/acme/plugins/hello/", p)
		}
	}
}

// The full hub path: push to staging, sign there, then sync naming the served
// repository. The mock hub answers the sync 409 plugin_version_immutable,
// which publish reports as an immutable version.
func TestPublish_SignsInStagingThenSyncsServed(t *testing.T) {
	var pushPaths, syncBodies []string
	hub := mockHub(t, []string{"pull", "push"}, nil, &pushPaths, &syncBodies)
	defer hub.Close()
	t.Setenv("PVTR_HUB_URL", hub.URL)
	t.Setenv("PVTR_TOKEN", "stub-upstream-bearer")

	var signedInStaging bool
	err := Publish(context.Background(), io.Discard, Params{
		DistDir:         writeMinimalDist(t),
		resolveManifest: stubManifest(acmeHelloManifest()),
		signingIdentity: func(context.Context, io.Writer) (string, error) { return "sig-tok", nil },
		signIndex: func(_ context.Context, _ *oci.AssembledIndex, push oci.PushOptions, _ string) error {
			signedInStaging = push.Staging
			return nil
		},
	})
	if err == nil || !strings.Contains(err.Error(), "already published with different content") {
		t.Fatalf("want the immutable-version error from the 409 sync, got %v", err)
	}
	if !signedInStaging {
		t.Error("the signature must be attached in the staging repository")
	}
	if len(pushPaths) == 0 {
		t.Fatal("nothing was pushed")
	}
	for _, p := range pushPaths {
		if !strings.HasPrefix(p, "/v2/staging/acme/plugins/hello/") {
			t.Errorf("push went to %s, want the staging repository", p)
		}
	}
	if len(syncBodies) != 1 || !strings.Contains(syncBodies[0], `"repository":"acme/plugins/hello"`) {
		t.Errorf("sync must name the served repository once, got %q", syncBodies)
	}
}

func TestParseRegistryOverride(t *testing.T) {
	cases := []struct {
		raw       string
		host      string
		plainHTTP bool
		wantErr   bool
	}{
		{"http://localhost:5000", "localhost:5000", true, false},
		{"https://ghcr.io/acme", "ghcr.io/acme", false, false},
		{"https://oci.grc.store/", "oci.grc.store", false, false},
		{"localhost:5000", "", false, true},  // no scheme
		{"ftp://localhost", "", false, true}, // bad scheme
		{"https://", "", false, true},        // no host
	}
	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			host, plain, err := parseRegistryOverride(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q", tc.raw)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if host != tc.host || plain != tc.plainHTTP {
				t.Errorf("got (%q, %v), want (%q, %v)", host, plain, tc.host, tc.plainHTTP)
			}
		})
	}
}

// writeMinimalDist creates a real GoReleaser-shaped dist (artifacts.json +
// metadata.json + one binary file) so LoadGoReleaserBuild + AssembleIndex
// succeed, letting the test reach the ownership check.
func writeMinimalDist(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	dist := filepath.Join(root, "dist")
	binDir := filepath.Join(dist, "p_linux_amd64_v1")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// The binary must carry the go-plugin handshake marker, since publish now
	// rejects non-plugins in preflight (before the ownership/resolution logic
	// these tests exercise).
	hc := shared.GetHandshakeConfig()
	if err := os.WriteFile(filepath.Join(binDir, "hello"), []byte("ELF"+hc.MagicCookieKey+hc.MagicCookieValue), 0o755); err != nil {
		t.Fatal(err)
	}
	arts := []map[string]any{
		{
			"name": "hello", "path": "dist/p_linux_amd64_v1/hello",
			"goos": "linux", "goarch": "amd64", "type": "Binary",
			"extra": map[string]any{"Binary": "hello"},
		},
	}
	ab, _ := json.Marshal(arts)
	if err := os.WriteFile(filepath.Join(dist, "artifacts.json"), ab, 0o644); err != nil {
		t.Fatal(err)
	}
	mb, _ := json.Marshal(map[string]any{"version": "0.1.0", "project_name": "hello"})
	if err := os.WriteFile(filepath.Join(dist, "metadata.json"), mb, 0o644); err != nil {
		t.Fatal(err)
	}
	return dist
}

// writeNonPluginDist is writeMinimalDist but with a binary that LACKS the
// handshake marker (a plain non-plugin) — to prove the preflight rejects it.
func writeNonPluginDist(t *testing.T) string {
	t.Helper()
	dist := writeMinimalDist(t)
	// Overwrite the binary with non-plugin bytes.
	if err := os.WriteFile(filepath.Join(dist, "p_linux_amd64_v1", "hello"), []byte("just a hello-world, no handshake"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dist
}

// jwtWithAccess builds a JWT whose payload carries the granted access actions.
func jwtWithAccess(repo string, actions []string) string {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`))
	payload, _ := json.Marshal(map[string]any{
		"access": []map[string]any{{"type": "repository", "name": repo, "actions": actions}},
	})
	return fmt.Sprintf("%s.%s.sig", hdr, base64.RawURLEncoding.EncodeToString(payload))
}

// mockHub serves discovery + /v2/token. tokenActions are what /v2/token grants.
// pushHit is flipped true if zot's blob-upload (push) is ever called — the test
// asserts it stays false on the ownership-denied path. pushPaths, when non-nil,
// collects the path of every write, and syncBodies, when non-nil, every plugin
// sync request body.
func mockHub(t *testing.T, tokenActions []string, pushHit *bool, pushPaths, syncBodies *[]string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc("/.well-known/grc-store-configuration", func(w http.ResponseWriter, _ *http.Request) {
		// registry_url points back at this same server (it also fields /v2/* so a
		// stray push would be observable), api_version + oidc fields present.
		_, _ = fmt.Fprintf(w, `{"registry_url":%q,"hub_url":%q,"api_version":"v1","oidc_issuer":"https://issuer","oidc_cli_client_id":"grcli"}`, srv.URL, srv.URL)
	})
	mux.HandleFunc("/v2/token", func(w http.ResponseWriter, r *http.Request) {
		// The mint request itself is the contract with the hub, and it is now
		// assembled in clientkit rather than here. Assert it: the scope must carry
		// the reserved "plugins" segment pvtr composes into the repository path,
		// and the upstream bearer must be forwarded. A clientkit bump that changed
		// either would otherwise pass every test here and fail at the real hub.
		// The scope names the staging repository: owners push there, and only
		// the hub writes the served acme/plugins/hello.
		if got, want := r.URL.Query().Get("scope"), "repository:staging/acme/plugins/hello:pull,push"; got != want {
			t.Errorf("mint scope = %q, want %q", got, want)
		}
		if got, want := r.Header.Get("Authorization"), "Bearer stub-upstream-bearer"; got != want {
			t.Errorf("mint Authorization = %q, want %q", got, want)
		}
		_, _ = fmt.Fprintf(w, `{"token":%q}`, jwtWithAccess("staging/acme/plugins/hello", tokenActions))
	})
	// Any /v2/<repo>/blobs/uploads/ means a push was attempted — must NOT happen
	// on the ownership-denied path. The handler answers enough of the
	// distribution push protocol (upload session, blob PUT, manifest PUT) for
	// oras to finish a push, so every write lands in pushPaths.
	type manifest struct {
		mediaType string
		body      []byte
	}
	manifests := map[string]manifest{}
	mux.HandleFunc("/v2/", func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/blobs/uploads/") || r.Method == http.MethodPut {
			if pushHit != nil {
				*pushHit = true
			}
			if pushPaths != nil {
				*pushPaths = append(*pushPaths, r.URL.Path)
			}
		}
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/blobs/uploads/"):
			w.Header().Set("Location", r.URL.Path+"session")
			w.WriteHeader(http.StatusAccepted)
		case r.Method == http.MethodPut && strings.Contains(r.URL.Path, "/manifests/"):
			body, _ := io.ReadAll(r.Body)
			d := digest.FromBytes(body).String()
			manifests[d] = manifest{r.Header.Get("Content-Type"), body}
			w.Header().Set("Docker-Content-Digest", d)
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/manifests/"):
			m, ok := manifests[r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", m.mediaType)
			_, _ = w.Write(m.body)
		case r.Method == http.MethodPut:
			w.WriteHeader(http.StatusCreated)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	// Plugin sync answers 409 plugin_version_immutable, and records the body.
	mux.HandleFunc("/v1/plugins/", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if syncBodies != nil {
			*syncBodies = append(*syncBodies, string(body))
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"plugin_version_immutable","detail":"taken"}`))
	})
	srv = httptest.NewServer(mux)
	return srv
}

// addBinary adds one more built binary to a dist written by writeMinimalDist.
func addBinary(t *testing.T, dist, dir, name, goos, goarch, entrypoint string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dist, dir), 0o755); err != nil {
		t.Fatal(err)
	}
	hc := shared.GetHandshakeConfig()
	if err := os.WriteFile(filepath.Join(dist, dir, name), []byte("ELF"+hc.MagicCookieKey+hc.MagicCookieValue+name), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dist, "artifacts.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var arts []map[string]any
	if err := json.Unmarshal(data, &arts); err != nil {
		t.Fatal(err)
	}
	arts = append(arts, map[string]any{
		"name": name, "path": "dist/" + dir + "/" + name,
		"goos": goos, "goarch": goarch, "type": "Binary",
		"extra": map[string]any{"Binary": entrypoint},
	})
	out, _ := json.Marshal(arts)
	if err := os.WriteFile(path, out, 0o644); err != nil {
		t.Fatal(err)
	}
}

// Two builds for one platform leave an index with two children for it. The
// publisher hears about it before anything is pushed.
func TestPublish_TwoBinariesForOnePlatformFailsBeforePush(t *testing.T) {
	dist := writeMinimalDist(t)
	addBinary(t, dist, "helper_linux_amd64_v1", "helper", "linux", "amd64", "hello")

	err := Publish(context.Background(), io.Discard, Params{DistDir: dist, resolveManifest: stubManifest(acmeHelloManifest())})
	if err == nil || !strings.Contains(err.Error(), "two binaries for linux/amd64") {
		t.Fatalf("got %v, want the duplicate platform reported", err)
	}
	if !strings.Contains(err.Error(), "assembling index") {
		t.Errorf("error %q does not say it came from assembling the index", err)
	}
}

// The hub rejects children that disagree on the entrypoint, after the push.
func TestPublish_DisagreeingEntrypointsFailBeforePush(t *testing.T) {
	dist := writeMinimalDist(t)
	addBinary(t, dist, "p_windows_amd64_v1", "hello.exe", "windows", "amd64", "hello-win")

	err := Publish(context.Background(), io.Discard, Params{DistDir: dist, resolveManifest: stubManifest(acmeHelloManifest())})
	if err == nil || !strings.Contains(err.Error(), "different entrypoints") {
		t.Fatalf("got %v, want the entrypoint disagreement reported", err)
	}
}

// oversizedEvaluates is a manifest whose config blob is over the hub's 4 MiB
// cap: an evaluates list far larger than any catalog.
func oversizedEvaluates() pluginkit.PublishManifest {
	ids := make([]string, 450_000)
	for i := range ids {
		ids[i] = fmt.Sprintf("R%07d", i)
	}
	m := acmeHelloManifest()
	m.Evaluates[0].RequirementIDs = ids
	return m
}

// No PVTR_HUB_URL is set, so reaching discovery would be a network error;
// asserting the limit message proves the check ran first.
func TestPublish_PluginOverTheHubsLimitsFailsBeforeDiscovery(t *testing.T) {
	err := Publish(context.Background(), io.Discard, Params{DistDir: writeMinimalDist(t), resolveManifest: stubManifest(oversizedEvaluates())})
	if err == nil {
		t.Fatal("expected a config blob over the hub's cap to be refused")
	}
	for _, want := range []string{"plugin is not publishable", "plugin config blob", "at most 4194304 bytes"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
}

// --registry is the anonymous smoke path: it never syncs, so the hub's limits
// do not apply, and the push is what fails here, not the limit check.
func TestPublish_RegistryOverrideSkipsTheHubLimits(t *testing.T) {
	err := Publish(context.Background(), io.Discard, Params{
		DistDir:         writeMinimalDist(t),
		Registry:        "http://127.0.0.1:1",
		resolveManifest: stubManifest(oversizedEvaluates()),
	})
	if err == nil {
		t.Fatal("expected the push to a closed port to fail")
	}
	if strings.Contains(err.Error(), "not publishable") {
		t.Errorf("error %q applied the hub's limits to a --registry push", err)
	}
	if !strings.Contains(err.Error(), "pushing index") {
		t.Errorf("error %q is not the push failure", err)
	}
}
