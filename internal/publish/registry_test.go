package publish

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/oci"
	"github.com/privateerproj/privateer-sdk/internal/ocitest"
)

// The --registry path assembles and pushes for real, without signing or sync,
// so it can be run whole against a fake registry.

const helloRepository = "acme/plugins/hello"

func publishTo(t *testing.T, r *ocitest.Registry, w io.Writer) error {
	t.Helper()
	// Without this the hub URL falls back to the real grc.store, and a call to
	// it would leave the machine unnoticed.
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.Set("hub-url", r.URL())
	return Publish(context.Background(), w, Params{
		DistDir:         writeMinimalDist(t),
		Registry:        r.URL(),
		resolveManifest: stubManifest(acmeHelloManifest()),
	})
}

// pushedConfig reads the config blob of the single platform that was pushed.
func pushedConfig(t *testing.T, r *ocitest.Registry, pulled *oci.FetchedIndex) map[string]any {
	t.Helper()
	var index ocispec.Index
	if err := json.Unmarshal(pulled.IndexBytes, &index); err != nil {
		t.Fatalf("parsing the index: %v", err)
	}
	if len(index.Manifests) != 1 {
		t.Fatalf("index lists %d manifests, want 1", len(index.Manifests))
	}
	data, ok := r.Manifest(helloRepository, index.Manifests[0].Digest.String())
	if !ok {
		t.Fatal("the child manifest was not pushed")
	}
	var manifest ocispec.Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatalf("parsing the child manifest: %v", err)
	}
	blob, ok := r.Blob(helloRepository, manifest.Config.Digest.String())
	if !ok {
		t.Fatal("the config blob was not pushed")
	}
	config := map[string]any{}
	if err := json.Unmarshal(blob, &config); err != nil {
		t.Fatalf("parsing the config blob: %v", err)
	}
	return config
}

// What publish pushes is what an install would pull.
func TestPublish_RegistryOverrideRoundTrip(t *testing.T) {
	r := ocitest.New(t)
	var out strings.Builder

	if err := publishTo(t, r, &out); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	tagged := tagOf(t, out.String())
	pulled, err := oci.PullIndex(context.Background(), "acme/hello", tagged, oci.PullOptions{RegistryHost: r.Host(), PlainHTTP: true})
	if err != nil {
		t.Fatalf("pulling what was published: %v", err)
	}
	digest := pulled.IndexDescriptor.Digest.String()
	if !strings.Contains(out.String(), "Index digest: "+digest) {
		t.Errorf("the pushed digest %s was not reported:\n%s", digest, out.String())
	}
	if len(pulled.SignatureBundles) != 0 {
		t.Error("the anonymous path must not sign")
	}
	config := pushedConfig(t, r, pulled)
	for key, want := range map[string]string{"plugin": "acme/hello", "version": tagged, "license": "Apache-2.0"} {
		if config[key] != want {
			t.Errorf("config[%q] = %v, want %q", key, config[key], want)
		}
	}
	for _, request := range r.Requests() {
		if strings.Contains(request, "/v1/") || strings.Contains(request, "/.well-known/") {
			t.Errorf("the --registry path called the hub: %s", request)
		}
	}
}

// tagOf reads the version publish reported pushing.
func tagOf(t *testing.T, output string) string {
	t.Helper()
	_, rest, ok := strings.Cut(output, "Pushed acme/hello:")
	if !ok {
		t.Fatalf("publish did not report a push:\n%s", output)
	}
	tag, _, _ := strings.Cut(rest, "\n")
	return tag
}

func TestPublish_RegistryOverrideReportsAFailedPush(t *testing.T) {
	r := ocitest.New(t)
	r.Fail(http.MethodPost, "/blobs/uploads/", http.StatusForbidden)
	var out strings.Builder

	err := publishTo(t, r, &out)

	if err == nil || !strings.Contains(err.Error(), "pushing index") {
		t.Fatalf("err = %v, want a push failure", err)
	}
	if strings.Contains(out.String(), "Pushed acme/hello") {
		t.Errorf("reported a push that failed:\n%s", out.String())
	}
}

type failNthWriter struct {
	failAt int
	writes int
	err    error
}

func (w *failNthWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writes == w.failAt {
		return 0, w.err
	}
	return len(p), nil
}

func TestPublish_WriteErrorsPropagated(t *testing.T) {
	writeErr := errors.New("broken pipe")
	for _, tc := range []struct {
		name         string
		failAtWrite  int
		expectNoPush bool
	}{
		{"loaded banner fails before push", 1, true},
		{"assembled banner fails before push", 2, true},
		{"pushing banner fails", 3, true},
		{"pushed summary fails after push", 4, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := ocitest.New(t)
			w := &failNthWriter{failAt: tc.failAtWrite, err: writeErr}

			err := publishTo(t, r, w)
			if !errors.Is(err, writeErr) {
				t.Fatalf("error = %v, want %v", err, writeErr)
			}
			if tc.expectNoPush && len(r.Requests()) != 0 {
				t.Errorf("expected no registry requests after earlier write failed, got %v", r.Requests())
			}
		})
	}
}
