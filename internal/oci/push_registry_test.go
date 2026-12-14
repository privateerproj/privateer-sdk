package oci

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/privateerproj/privateer-sdk/internal/ocitest"
)

const pushRepository = "acme/plugins/scanner"

// assembledScanner builds a two-platform index from real files.
func assembledScanner(t *testing.T) *AssembledIndex {
	t.Helper()
	dir := t.TempDir()
	var binaries []PlatformBinary
	for _, platform := range []struct{ os, arch string }{{"linux", "amd64"}, {"linux", "arm64"}} {
		path := filepath.Join(dir, platform.arch)
		if err := os.WriteFile(path, []byte("binary for "+platform.arch), 0o755); err != nil {
			t.Fatal(err)
		}
		binaries = append(binaries, PlatformBinary{OS: platform.os, Arch: platform.arch, Path: path, Entrypoint: "scanner"})
	}
	index, err := AssembleIndex(AssembleParams{Coordinate: "acme/scanner", Plugin: "acme/scanner", Version: "1.2.0", License: "Apache-2.0", Binaries: binaries})
	if err != nil {
		t.Fatalf("AssembleIndex: %v", err)
	}
	return index
}

func pushTo(r *ocitest.Registry) PushOptions {
	return PushOptions{RegistryHost: r.Host(), PlainHTTP: true}
}

// Everything the index names must be in the registry after a push, byte for
// byte, or an install cannot reproduce the signed digest.
func TestPush_StoresEveryArtifact(t *testing.T) {
	r := ocitest.New(t)
	index := assembledScanner(t)

	digest, err := Push(context.Background(), index, pushTo(r))
	if err != nil {
		t.Fatalf("Push: %v", err)
	}

	if digest != index.IndexDigest() {
		t.Errorf("digest = %s, want %s", digest, index.IndexDigest())
	}
	tagged, ok := r.Manifest(pushRepository, "1.2.0")
	if !ok || ocitest.Digest(tagged) != digest {
		t.Fatalf("the version tag does not name the index")
	}
	var parsed ocispec.Index
	if err := json.Unmarshal(tagged, &parsed); err != nil {
		t.Fatalf("parsing the pushed index: %v", err)
	}
	if len(parsed.Manifests) != 2 {
		t.Fatalf("index lists %d manifests, want 2", len(parsed.Manifests))
	}
	for _, child := range parsed.Manifests {
		data, ok := r.Manifest(pushRepository, child.Digest.String())
		if !ok {
			t.Fatalf("child manifest %s was not pushed", child.Digest)
		}
		var m ocispec.Manifest
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatalf("parsing child manifest: %v", err)
		}
		for _, descriptor := range append(m.Layers, m.Config) {
			blob, ok := r.Blob(pushRepository, descriptor.Digest.String())
			if !ok || int64(len(blob)) != descriptor.Size {
				t.Errorf("blob %s was not pushed whole", descriptor.Digest)
			}
		}
	}
}

// A retried publish must not upload what the registry already holds.
func TestPush_AgainUploadsNoBlobs(t *testing.T) {
	r := ocitest.New(t)
	index := assembledScanner(t)
	if _, err := Push(context.Background(), index, pushTo(r)); err != nil {
		t.Fatalf("first push: %v", err)
	}
	before := len(r.Requests())

	digest, err := Push(context.Background(), index, pushTo(r))

	if err != nil || digest != index.IndexDigest() {
		t.Fatalf("second push = %s, %v", digest, err)
	}
	for _, request := range r.Requests()[before:] {
		if strings.Contains(request, "/blobs/uploads/") {
			t.Errorf("uploaded again: %s", request)
		}
	}
}

func TestPush_RegistryToken(t *testing.T) {
	index := assembledScanner(t)

	t.Run("sends the token", func(t *testing.T) {
		r := ocitest.New(t)
		r.RequireToken("minted")
		options := pushTo(r)
		options.RegistryToken = "minted"

		if _, err := Push(context.Background(), index, options); err != nil {
			t.Fatalf("Push: %v", err)
		}
		// The token was already exchanged for by the caller.
		if slices.ContainsFunc(r.Requests(), func(request string) bool { return strings.Contains(request, "/v2/token") }) {
			t.Errorf("a token exchange was attempted: %v", r.Requests())
		}
	})

	for name, token := range map[string]string{"without a token": "", "with the wrong token": "other"} {
		t.Run(name, func(t *testing.T) {
			r := ocitest.New(t)
			r.RequireToken("minted")
			options := pushTo(r)
			options.RegistryToken = token

			if _, err := Push(context.Background(), index, options); err == nil {
				t.Fatal("expected the registry to refuse the push")
			}
			if _, ok := r.Manifest(pushRepository, "1.2.0"); ok {
				t.Error("a refused push left a tagged index")
			}
		})
	}
}

// The tag is written last, so a push that fails part way never publishes a
// version whose content is incomplete.
func TestPush_AFailedStepLeavesNoTag(t *testing.T) {
	for name, tc := range map[string]struct {
		method, path, want string
	}{
		"a blob upload":      {http.MethodPut, "/blobs/uploads/", "pushing blob"},
		"a child manifest":   {http.MethodPut, "/manifests/sha256:", "pushing child manifest"},
		"the upload session": {http.MethodPost, "/blobs/uploads/", "pushing blob"},
	} {
		t.Run(name, func(t *testing.T) {
			r := ocitest.New(t)
			r.Fail(tc.method, tc.path, http.StatusForbidden)

			_, err := Push(context.Background(), assembledScanner(t), pushTo(r))

			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
			if _, ok := r.Manifest(pushRepository, "1.2.0"); ok {
				t.Error("a failed push left a tagged index")
			}
		})
	}
}

func TestPush_BadTarget(t *testing.T) {
	index := assembledScanner(t)
	r := ocitest.New(t)

	if _, err := Push(context.Background(), index, PushOptions{}); err == nil || !strings.Contains(err.Error(), "registry host is required") {
		t.Errorf("err = %v, want a missing host", err)
	}
	index.Coordinate = "no-namespace"
	if _, err := Push(context.Background(), index, pushTo(r)); err == nil || !strings.Contains(err.Error(), "invalid coordinate") {
		t.Errorf("err = %v, want an invalid coordinate", err)
	}
	if len(r.Requests()) != 0 {
		t.Errorf("an invalid push reached the registry: %v", r.Requests())
	}
}
