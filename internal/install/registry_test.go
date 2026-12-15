package install

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/oci"
	"github.com/privateerproj/privateer-sdk/internal/ocitest"
	"github.com/privateerproj/privateer-sdk/internal/verify"
)

// These tests install from a fake hub and registry. Nothing it serves is
// signed, so each ends in a refusal; what they check is which one, and that the
// binaries directory is left empty.

const emptyIndex = `{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[]}`

// scannerServer publishes acme/scanner 1.2.0 and returns the registry and the
// binaries directory. recorded is the index digest the hub claims; "match"
// means the true one.
func scannerServer(t *testing.T, recorded string) (*ocitest.Registry, string) {
	t.Helper()
	viper.Reset()
	t.Cleanup(viper.Reset)
	r := ocitest.New(t)
	index := r.PutManifest("acme/plugins/scanner", "1.2.0", ocispec.MediaTypeImageIndex, []byte(emptyIndex))
	if recorded == "match" {
		recorded = index.Digest.String()
	}
	r.SetDocument("/v1/plugins/acme/scanner", oci.PluginDetail{
		Namespace: "acme", PluginID: "scanner", LatestVersion: "1.2.0",
		Releases: []oci.PluginRelease{{Version: "1.2.0", IndexDigest: recorded, Signed: true}},
	})
	dir := t.TempDir()
	viper.Set("hub-url", r.URL())
	viper.Set("binaries-path", dir)
	return r, dir
}

func assertNothingInstalled(t *testing.T, dir string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			t.Errorf("a refused install wrote %s", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestFromStore_UnsignedIndexIsRefused(t *testing.T) {
	r, dir := scannerServer(t, "match")
	var out strings.Builder

	err := FromStore(context.Background(), &out, "acme/scanner")

	if !errors.Is(err, verify.ErrUnsigned) {
		t.Fatalf("err = %v, want ErrUnsigned", err)
	}
	if !strings.Contains(out.String(), "Pulling acme/scanner:1.2.0 from "+r.Host()) {
		t.Errorf("the pull was not reported:\n%s", out.String())
	}
	assertNothingInstalled(t, dir)
}

func TestFromStore_Refusals(t *testing.T) {
	for name, tc := range map[string]struct {
		arg, recorded, method, path, want string
	}{
		"the registry diverged": {arg: "acme/scanner", recorded: "sha256:" + strings.Repeat("0", 64), want: "registry diverged from hub"},
		"the pull fails":        {arg: "acme/scanner", recorded: "match", method: http.MethodHead, path: "/manifests/", want: "pulling index"},
		"discovery fails":       {arg: "acme/scanner", recorded: "match", method: http.MethodGet, path: "/.well-known/", want: "hub discovery"},
		"no such version":       {arg: "acme/scanner@9.9.9", recorded: "match", want: `has no version "9.9.9"`},
		"no such plugin":        {arg: "acme/absent", recorded: "match", want: "plugin not found"},
	} {
		t.Run(name, func(t *testing.T) {
			r, dir := scannerServer(t, tc.recorded)
			if tc.path != "" {
				r.Fail(tc.method, tc.path, http.StatusForbidden)
			}

			err := FromStore(context.Background(), io.Discard, tc.arg)

			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
			assertNothingInstalled(t, dir)
		})
	}
}
