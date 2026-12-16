package publish

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/privateerproj/privateer-sdk/internal/oci"
)

// uiBase is where a user is pointed to claim a namespace: the web UI the hub
// advertises, else the hub's own URL without a leading "hub." label.
func TestUIBase(t *testing.T) {
	for _, tc := range []struct {
		name, advertised, hubURL, want string
	}{
		{"an advertised UI wins", "https://app.grc.store", "https://hub.grc.store", "https://app.grc.store"},
		{"an advertised UI loses its trailing slash and spaces", "  https://app.grc.store/ ", "https://hub.grc.store", "https://app.grc.store"},
		{"derived by dropping the hub label", "", "https://hub.grc.store", "https://grc.store"},
		{"derived for another environment", "", "https://hub.preview.grc.store", "https://preview.grc.store"},
		{"a host without a hub label is kept", "", "http://localhost:8088", "http://localhost:8088"},
		{"a hub URL with no scheme is returned as it is", "", "hub.grc.store", "hub.grc.store"},
		{"nothing to go on", "", "", ""},
	} {
		if got := uiBase(tc.advertised, tc.hubURL); got != tc.want {
			t.Errorf("%s: uiBase(%q, %q) = %q, want %q", tc.name, tc.advertised, tc.hubURL, got, tc.want)
		}
	}
}

// execPublishManifest runs the host platform's binary from the build, and only
// that one: a build with no binary for the machine publishing it cannot say what
// it publishes.
func TestExecPublishManifest_NoHostBinary(t *testing.T) {
	_, err := execPublishManifest(context.Background(), []oci.PlatformBinary{{OS: "plan9", Arch: "mips", Path: "/x", Entrypoint: "p"}})
	if err == nil || !strings.Contains(err.Error(), "selecting a host binary to run") || !strings.Contains(err.Error(), "plan9/mips") {
		t.Fatalf("execPublishManifest = %v, want the host binary refused with what was available", err)
	}
}

func TestExecPublishManifest_RunsTheHostBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stub plugin is a shell script")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "plugin")
	body := "#!/bin/sh\n[ \"$1\" = publish-manifest ] || exit 9\necho '{\"coordinate\":\"acme/hello\",\"license\":\"MIT\",\"catalogs\":[\"acme/cat@v1\"]}'\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	other := oci.PlatformBinary{OS: "plan9", Arch: "mips", Path: "/does/not/run", Entrypoint: "p"}
	host := oci.PlatformBinary{OS: runtime.GOOS, Arch: runtime.GOARCH, Path: script, Entrypoint: "p"}

	m, err := execPublishManifest(context.Background(), []oci.PlatformBinary{other, host})
	if err != nil {
		t.Fatalf("execPublishManifest = %v", err)
	}
	if m.Coordinate != "acme/hello" || m.License != "MIT" || len(m.Catalogs) != 1 || m.Catalogs[0] != "acme/cat@v1" {
		t.Errorf("manifest = %+v, want what the host binary printed", m)
	}
}

// A host binary that fails is reported with what it said, so the publisher sees
// the plugin's own message.
func TestExecPublishManifest_PluginFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stub plugin is a shell script")
	}
	script := filepath.Join(t.TempDir(), "plugin")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho 'orchestrator.Publisher is not set' >&2\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := execPublishManifest(context.Background(), []oci.PlatformBinary{{OS: runtime.GOOS, Arch: runtime.GOARCH, Path: script, Entrypoint: "p"}})
	if err == nil || !strings.Contains(err.Error(), "orchestrator.Publisher is not set") {
		t.Fatalf("execPublishManifest = %v, want the plugin's message", err)
	}
}
