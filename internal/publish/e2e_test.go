//go:build e2e

package publish

// End-to-end plugin publish through staging against a running
// local hub. Not part of `go test ./...`; run with -tags e2e and:
//
//	PVTR_HUB_URL         the hub, e.g. http://localhost:8000
//	PVTR_TOKEN           a hub bearer that owns PVTR_E2E_NAMESPACE
//	PVTR_E2E_NAMESPACE   an existing namespace the bearer owns
//	PVTR_E2E_SIGNER_URL  a test signing endpoint (GET ?digest=) whose CA
//	                     the hub trusts for plugin signatures,
//	                     e.g. http://localhost:8199/sign
//
// Everything but the signing identity and running the plugin binary is the
// real `pvtr publish` path: discovery, the staging token mint, the push to
// staging/<ns>/plugins/<id>, the referrer, and the sync that promotes it.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/privateerproj/privateer-sdk/internal/oci"
	"github.com/privateerproj/privateer-sdk/shared"
)

func TestE2EPublishThroughStaging(t *testing.T) {
	hubURL, ns, signer := os.Getenv("PVTR_HUB_URL"), os.Getenv("PVTR_E2E_NAMESPACE"), os.Getenv("PVTR_E2E_SIGNER_URL")
	if hubURL == "" || ns == "" || signer == "" || os.Getenv("PVTR_TOKEN") == "" {
		t.Skip("set PVTR_HUB_URL, PVTR_TOKEN, PVTR_E2E_NAMESPACE and PVTR_E2E_SIGNER_URL")
	}
	pid := fmt.Sprintf("e2e-%d", time.Now().Unix())
	manifest := acmeHelloManifest()
	manifest.Coordinate = ns + "/" + pid
	params := func(dist string) Params {
		return Params{DistDir: dist, resolveManifest: stubManifest(manifest), signingIdentity: noIdentity, signIndex: harnessSigner(signer)}
	}
	platforms := [][2]string{{"linux", "amd64"}, {"linux", "arm64"}, {"darwin", "arm64"}}
	dist := writeDist(t, "0.1.0", platforms, "first")

	var out bytes.Buffer
	if err := Publish(context.Background(), &out, params(dist)); err != nil {
		t.Fatalf("publish: %v\n%s", err, out.String())
	}
	t.Logf("first publish:\n%s", out.String())
	if !strings.Contains(out.String(), "/staging/"+ns+"/plugins/"+pid) {
		t.Errorf("publish output does not name the staging repository:\n%s", out.String())
	}
	if status := get(t, fmt.Sprintf("%s/v1/plugins/%s/%s/versions/0.1.0", hubURL, ns, pid)); status != http.StatusOK {
		t.Fatalf("promoted version: GET status %d, want 200", status)
	}

	// The same build again: the same index digest, so the sync is an
	// idempotent re-sync and answers 200.
	out.Reset()
	if err := Publish(context.Background(), &out, params(dist)); err != nil {
		t.Fatalf("same-digest re-publish: %v\n%s", err, out.String())
	}

	// A different build under the same version: 409, reported as immutable.
	out.Reset()
	err := Publish(context.Background(), &out, params(writeDist(t, "0.1.0", platforms, "second")))
	if err == nil {
		t.Fatalf("divergent re-publish succeeded:\n%s", out.String())
	}
	if !strings.Contains(err.Error(), "already published with different content") {
		t.Errorf("divergent re-publish error = %v, want the immutable-version message", err)
	}
	t.Logf("divergent re-publish error: %v", err)
}

// noIdentity stands in for the Fulcio identity, which the test signing
// endpoint does not need.
func noIdentity(context.Context, io.Writer) (string, error) { return "", nil }

// harnessSigner signs the index digest with the test signing endpoint
// and attaches the bundle where the real flow does.
func harnessSigner(signURL string) func(context.Context, *oci.AssembledIndex, oci.PushOptions, string) error {
	return func(ctx context.Context, idx *oci.AssembledIndex, push oci.PushOptions, _ string) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, signURL+"?digest="+url.QueryEscape(idx.IndexDigest()), nil)
		if err != nil {
			return err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer func() { _ = resp.Body.Close() }()
		sig, err := io.ReadAll(resp.Body)
		if err != nil {
			return err
		}
		if resp.StatusCode != http.StatusOK || !json.Valid(sig) {
			return errors.New("harness sign: " + resp.Status + ": " + string(sig))
		}
		return oci.AttachSignature(ctx, idx, push, sig)
	}
}

func get(t *testing.T, u string) int {
	t.Helper()
	resp, err := http.Get(u) //nolint:gosec,noctx // test URL from the environment
	if err != nil {
		t.Fatalf("GET %s: %v", u, err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

// writeDist is a GoReleaser dist with one tiny handshake-marked binary per
// platform; salt changes the binaries, and so the index digest.
func writeDist(t *testing.T, version string, platforms [][2]string, salt string) string {
	t.Helper()
	dist := filepath.Join(t.TempDir(), "dist")
	hc := shared.GetHandshakeConfig()
	var arts []map[string]any
	for _, p := range platforms {
		dir := fmt.Sprintf("p_%s_%s", p[0], p[1])
		if err := os.MkdirAll(filepath.Join(dist, dir), 0o755); err != nil {
			t.Fatal(err)
		}
		body := fmt.Sprintf("ELF %s/%s %s %s%s", p[0], p[1], salt, hc.MagicCookieKey, hc.MagicCookieValue)
		if err := os.WriteFile(filepath.Join(dist, dir, "hello"), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		arts = append(arts, map[string]any{
			"name": "hello", "path": "dist/" + dir + "/hello",
			"goos": p[0], "goarch": p[1], "type": "Binary",
			"extra": map[string]any{"Binary": "hello"},
		})
	}
	ab, _ := json.Marshal(arts)
	mb, _ := json.Marshal(map[string]any{"version": version, "project_name": "hello"})
	if err := os.WriteFile(filepath.Join(dist, "artifacts.json"), ab, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dist, "metadata.json"), mb, 0o644); err != nil {
		t.Fatal(err)
	}
	return dist
}
