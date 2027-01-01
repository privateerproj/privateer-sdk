package oci

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeDist(t *testing.T, metadata, artifacts string) string {
	t.Helper()
	dist := filepath.Join(t.TempDir(), "dist")
	if err := os.MkdirAll(dist, 0o755); err != nil {
		t.Fatal(err)
	}
	if metadata != "" {
		if err := os.WriteFile(filepath.Join(dist, "metadata.json"), []byte(metadata), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if artifacts != "" {
		if err := os.WriteFile(filepath.Join(dist, "artifacts.json"), []byte(artifacts), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dist
}

// A dist that GoReleaser did not finish, or that was edited, is refused with a
// message that names the file and what is wrong with it, before anything is
// assembled or pushed.
func TestLoadGoReleaserBuild_Errors(t *testing.T) {
	const metadata = `{"version":"1.4.0","project_name":"scanner"}`
	for _, tc := range []struct {
		name                string
		metadata, artifacts string
		want                string
	}{
		{"no metadata.json", "", `[]`, "metadata.json"},
		{"metadata that is not JSON", `{`, `[]`, "parsing"},
		{"metadata with no version", `{"project_name":"scanner"}`, `[]`, "metadata.json has no version"},
		{"no artifacts.json", metadata, "", "artifacts.json"},
		{"artifacts that are not JSON", metadata, `not json`, "parsing"},
		{"artifacts with no binary", metadata, `[{"name":"checksums.txt","type":"Checksum"}]`, "no binary artifacts found"},
		{"a binary with no entrypoint name", metadata, `[{"name":"scanner","path":"dist/scanner","goos":"linux","goarch":"amd64","type":"Binary","extra":{}}]`, "no extra.Binary"},
		{"a binary that is not on disk", metadata, `[{"name":"scanner","path":"dist/missing/scanner","goos":"linux","goarch":"amd64","type":"Binary","extra":{"Binary":"scanner"}}]`, "binary for linux/amd64 not found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			version, bins, err := LoadGoReleaserBuild(writeDist(t, tc.metadata, tc.artifacts))
			if err == nil {
				t.Fatalf("got version %q and %d binaries, want an error", version, len(bins))
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not contain %q", err, tc.want)
			}
		})
	}
}

// An absolute path in artifacts.json is used as it is, without checking that it
// exists: the assembler reads it next and names it if it is not there.
func TestResolveBinaryPath_AbsolutePathIsReturnedUnchecked(t *testing.T) {
	abs := filepath.Join(t.TempDir(), "does-not-exist")
	got, err := resolveBinaryPath("dist", abs, "linux/amd64")
	if err != nil || got != abs {
		t.Fatalf("resolveBinaryPath = %q, %v; want the path unchanged", got, err)
	}
}

func TestHttpStatusError_Message(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  httpStatusError
		want string
	}{
		{"a GET with no body", httpStatusError{endpoint: "https://hub/v1/plugins", status: 502}, "GET https://hub/v1/plugins returned status 502"},
		{"a method that is not GET", httpStatusError{method: "POST", endpoint: "https://hub/v1/sync", status: 422}, "POST https://hub/v1/sync returned status 422"},
		{"a body is quoted", httpStatusError{endpoint: "https://hub/x", status: 500, body: "line\x1b[2J"}, `GET https://hub/x returned status 500: "line\x1b[2J"`},
	} {
		if got := tc.err.Error(); got != tc.want {
			t.Errorf("%s: Error() = %q, want %q", tc.name, got, tc.want)
		}
	}
}
