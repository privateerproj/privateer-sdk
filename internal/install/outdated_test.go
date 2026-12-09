package install

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"text/tabwriter"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/manifest"
	"github.com/privateerproj/privateer-sdk/internal/oci"
)

const hubPin = "keyless:https://token.actions.githubusercontent.com#.github/workflows/release.yml"

// setupOutdatedManifest points binaries-path at a temp dir whose manifest
// holds entries. Outdated only reads the manifest, so no binaries are made.
func setupOutdatedManifest(t *testing.T, entries []manifest.Plugin) string {
	t.Helper()
	t.Cleanup(viper.Reset)
	binDir := t.TempDir()
	viper.Set("binaries-path", binDir)
	m := &manifest.Manifest{Plugins: map[string]manifest.Plugin{}}
	for _, e := range entries {
		m.Add(e)
	}
	if err := m.Save(binDir); err != nil {
		t.Fatalf("saving manifest: %v", err)
	}
	return binDir
}

func writeOutdatedFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
}

// stubHub answers GetPluginDetails from a map keyed "<ns>/<id>"; a missing
// key is not found, and errs forces a lookup error.
type stubHub struct {
	details map[string]*oci.PluginDetail
	errs    map[string]error
	calls   []string
}

func (s *stubHub) GetPluginDetails(_ context.Context, namespace, pluginID string) (*oci.PluginDetail, error) {
	coord := namespace + "/" + pluginID
	s.calls = append(s.calls, coord)
	if err := s.errs[coord]; err != nil {
		return nil, err
	}
	if d, ok := s.details[coord]; ok {
		return d, nil
	}
	return nil, fmt.Errorf("%w: %s", oci.ErrPluginNotFound, coord)
}

// release lists versions on a hub record whose latest is the first one.
func hubRecord(coord, identity string, versions ...string) *oci.PluginDetail {
	ns, id, _ := strings.Cut(coord, "/")
	d := &oci.PluginDetail{Namespace: ns, PluginID: id, SignerIdentity: identity}
	if len(versions) > 0 {
		d.LatestVersion = versions[0]
	}
	for _, v := range versions {
		d.Releases = append(d.Releases, oci.PluginRelease{Version: v, Signed: true})
	}
	return d
}

func pinned(coord, version string) manifest.Plugin {
	return manifest.Plugin{
		Name:           coord,
		Version:        version,
		BinaryPath:     filepath.Join(coord, version, "bin"),
		Coordinate:     coord,
		SignerIdentity: hubPin,
	}
}

// runOutdated runs the check against hub and returns the report decoded from
// --json output, plus the error.
func runOutdated(t *testing.T, hub pluginDetailSource, opts OutdatedOptions) ([]OutdatedPlugin, error) {
	t.Helper()
	opts.JSON = true
	var buf bytes.Buffer
	err := outdated(context.Background(), &buf, hub, opts)
	var report []OutdatedPlugin
	if buf.Len() > 0 {
		if jerr := json.Unmarshal(buf.Bytes(), &report); jerr != nil {
			t.Fatalf("invalid JSON output: %v\n%s", jerr, buf.String())
		}
	}
	return report, err
}

func byName(report []OutdatedPlugin) map[string]OutdatedPlugin {
	out := make(map[string]OutdatedPlugin, len(report))
	for _, p := range report {
		out[p.Name] = p
	}
	return out
}

func TestOutdated_Statuses(t *testing.T) {
	setupOutdatedManifest(t, []manifest.Plugin{
		pinned("acme/old", "1.0.0"),
		pinned("acme/current", "2.0.0"),
		pinned("acme/gone", "1.0.0"),
		{Name: "local/mine", Version: "local", BinaryPath: filepath.Join("local", "mine")},
	})
	hub := &stubHub{details: map[string]*oci.PluginDetail{
		"acme/old":     hubRecord("acme/old", hubPin, "1.2.0", "1.0.0"),
		"acme/current": hubRecord("acme/current", hubPin, "2.0.0", "1.0.0"),
	}}

	report, err := runOutdated(t, hub, OutdatedOptions{})
	if err != nil {
		t.Fatalf("outdated: %v", err)
	}
	got := byName(report)
	want := map[string]string{
		"acme/old":     StatusUpdateAvailable,
		"acme/current": StatusUpToDate,
		"acme/gone":    StatusNotOnHub,
		"local/mine":   StatusLocal,
	}
	for name, status := range want {
		if got[name].Status != status {
			t.Errorf("%s: status %q, want %q", name, got[name].Status, status)
		}
	}
	if p := got["acme/old"]; p.Installed != "1.0.0" || p.Latest != "1.2.0" {
		t.Errorf("acme/old: installed %q latest %q", p.Installed, p.Latest)
	}
	// The local plugin is never looked up on the hub.
	for _, call := range hub.calls {
		if strings.HasPrefix(call, "local/") {
			t.Errorf("local install was looked up on the hub: %v", hub.calls)
		}
	}
	// Sorted by name.
	for i := 1; i < len(report); i++ {
		if report[i-1].Name > report[i].Name {
			t.Errorf("report not sorted: %v", report)
		}
	}
}

func TestOutdated_ComparesLatestInstalledVersion(t *testing.T) {
	setupOutdatedManifest(t, []manifest.Plugin{pinned("acme/x", "1.0.0"), pinned("acme/x", "1.10.0")})
	hub := &stubHub{details: map[string]*oci.PluginDetail{"acme/x": hubRecord("acme/x", hubPin, "1.10.0", "1.9.0", "1.0.0")}}

	report, err := runOutdated(t, hub, OutdatedOptions{})
	if err != nil {
		t.Fatalf("outdated: %v", err)
	}
	// 1.10.0 is newer than 1.9.0 as semver, though not as a string.
	if len(report) != 1 || report[0].Installed != "1.10.0" || report[0].Status != StatusUpToDate {
		t.Errorf("unexpected report: %+v", report)
	}
}

func TestOutdated_IdentityChanged(t *testing.T) {
	setupOutdatedManifest(t, []manifest.Plugin{pinned("acme/x", "1.0.0"), pinned("acme/y", "1.0.0")})
	const other = "keyless:https://token.actions.githubusercontent.com#.github/workflows/other.yml"
	hub := &stubHub{details: map[string]*oci.PluginDetail{
		"acme/x": hubRecord("acme/x", other, "2.0.0", "1.0.0"),
		"acme/y": hubRecord("acme/y", "", "1.0.0"), // hub declares no identity
	}}

	report, err := runOutdated(t, hub, OutdatedOptions{})
	if err != nil {
		t.Fatalf("outdated: %v", err)
	}
	got := byName(report)
	if p := got["acme/x"]; !p.IdentityChanged || p.PinnedIdentity != hubPin || p.HubIdentity != other {
		t.Errorf("acme/x: expected a changed identity, got %+v", p)
	}
	if got["acme/y"].IdentityChanged {
		t.Error("acme/y: a hub with no declared identity is not a change")
	}
}

func TestOutdated_InstalledVersionUnpublished(t *testing.T) {
	setupOutdatedManifest(t, []manifest.Plugin{pinned("acme/x", "v1.0.0"), pinned("acme/y", "1.0.0")})
	hub := &stubHub{details: map[string]*oci.PluginDetail{
		"acme/x": hubRecord("acme/x", hubPin, "2.0.0", "1.0.0"), // "v1.0.0" matches "1.0.0"
		"acme/y": hubRecord("acme/y", hubPin, "2.0.0"),
	}}

	report, err := runOutdated(t, hub, OutdatedOptions{})
	if err != nil {
		t.Fatalf("outdated: %v", err)
	}
	got := byName(report)
	if got["acme/x"].InstalledUnpublished {
		t.Error("acme/x: a published version with a v prefix was reported as unpublished")
	}
	if !got["acme/y"].InstalledUnpublished {
		t.Error("acme/y: expected the installed version to be reported as unpublished")
	}
}

func TestOutdated_LookupErrorIsReportedAndReturned(t *testing.T) {
	setupOutdatedManifest(t, []manifest.Plugin{pinned("acme/down", "1.0.0"), pinned("acme/up", "1.0.0")})
	hub := &stubHub{
		details: map[string]*oci.PluginDetail{"acme/up": hubRecord("acme/up", hubPin, "1.0.0")},
		errs:    map[string]error{"acme/down": errors.New("connection refused")},
	}

	report, err := runOutdated(t, hub, OutdatedOptions{})
	if err == nil || !strings.Contains(err.Error(), "could not check acme/down") {
		t.Fatalf("expected an error naming acme/down, got %v", err)
	}
	got := byName(report)
	if p := got["acme/down"]; p.Status != StatusError || p.Error != "connection refused" {
		t.Errorf("acme/down: %+v", p)
	}
	if got["acme/up"].Status != StatusUpToDate {
		t.Error("one failed lookup must not hide the others")
	}
}

func TestOutdated_ExitCode(t *testing.T) {
	setupOutdatedManifest(t, []manifest.Plugin{pinned("acme/x", "1.0.0")})
	outdatedHub := &stubHub{details: map[string]*oci.PluginDetail{"acme/x": hubRecord("acme/x", hubPin, "1.1.0", "1.0.0")}}
	currentHub := &stubHub{details: map[string]*oci.PluginDetail{"acme/x": hubRecord("acme/x", hubPin, "1.0.0")}}

	if _, err := runOutdated(t, outdatedHub, OutdatedOptions{}); err != nil {
		t.Errorf("without --exit-code an update is not an error, got %v", err)
	}
	if _, err := runOutdated(t, outdatedHub, OutdatedOptions{ExitCode: true}); !errors.Is(err, ErrUpdatesAvailable) {
		t.Errorf("expected ErrUpdatesAvailable, got %v", err)
	}
	if _, err := runOutdated(t, currentHub, OutdatedOptions{ExitCode: true}); err != nil {
		t.Errorf("expected success when up to date, got %v", err)
	}
}

func TestOutdated_NamedPlugins(t *testing.T) {
	setupOutdatedManifest(t, []manifest.Plugin{pinned("acme/x", "1.0.0"), pinned("acme/y", "1.0.0")})
	hub := &stubHub{details: map[string]*oci.PluginDetail{"acme/y": hubRecord("acme/y", hubPin, "1.0.0")}}

	report, err := runOutdated(t, hub, OutdatedOptions{Plugins: []string{"acme/y", " acme/y "}})
	if err != nil {
		t.Fatalf("outdated: %v", err)
	}
	if len(report) != 1 || report[0].Name != "acme/y" || len(hub.calls) != 1 {
		t.Errorf("expected only acme/y to be checked once, got %+v (calls %v)", report, hub.calls)
	}

	if _, err := runOutdated(t, hub, OutdatedOptions{Plugins: []string{"acme/missing"}}); err == nil ||
		!strings.Contains(err.Error(), "acme/missing is not installed") {
		t.Errorf("expected a not-installed error, got %v", err)
	}
}

func TestOutdated_LegacyEntryWithoutCoordinate(t *testing.T) {
	entry := pinned("acme/x", "1.0.0")
	entry.Coordinate = ""
	setupOutdatedManifest(t, []manifest.Plugin{entry})
	hub := &stubHub{details: map[string]*oci.PluginDetail{"acme/x": hubRecord("acme/x", hubPin, "1.1.0", "1.0.0")}}

	report, err := runOutdated(t, hub, OutdatedOptions{})
	if err != nil {
		t.Fatalf("outdated: %v", err)
	}
	if report[0].Status != StatusUpdateAvailable {
		t.Errorf("expected the name to be used as the coordinate, got %+v", report[0])
	}
}

func TestOutdated_Table(t *testing.T) {
	setupOutdatedManifest(t, []manifest.Plugin{pinned("acme/old", "1.0.0"), pinned("acme/moved", "1.0.0"), pinned("acme/down", "1.0.0")})
	const other = "keyless:other"
	hub := &stubHub{
		details: map[string]*oci.PluginDetail{
			"acme/old":   hubRecord("acme/old", hubPin, "1.2.0"),
			"acme/moved": hubRecord("acme/moved", other, "1.0.0"),
		},
		errs: map[string]error{"acme/down": errors.New("timeout")},
	}

	var buf bytes.Buffer
	tw := tabwriter.NewWriter(&buf, 1, 1, 2, ' ', 0)
	_ = outdated(context.Background(), tw, hub, OutdatedOptions{})
	_ = tw.Flush()
	out := buf.String()

	for _, want := range []string{
		"PLUGIN      INSTALLED  LATEST  STATUS",
		"acme/down   1.0.0      -       check failed",
		"acme/moved  1.0.0      1.0.0   up to date",
		"acme/old    1.0.0      1.2.0   update available",
		"Update acme/old with: pvtr install acme/old@1.2.0",
		"acme/moved: the hub's signer identity keyless:other differs from the one pinned at install",
		"acme/old: installed version 1.0.0 is no longer published on grc.store",
		"acme/down: timeout",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in:\n%s", want, out)
		}
	}
}

func TestOutdated_TableWarnsUpdateWillFail(t *testing.T) {
	setupOutdatedManifest(t, []manifest.Plugin{pinned("acme/x", "1.0.0")})
	hub := &stubHub{details: map[string]*oci.PluginDetail{"acme/x": hubRecord("acme/x", "keyless:new", "2.0.0", "1.0.0")}}

	var buf bytes.Buffer
	_ = outdated(context.Background(), &buf, hub, OutdatedOptions{})
	if !strings.Contains(buf.String(), "this will fail") || !strings.Contains(buf.String(), "run pvtr uninstall acme/x first") {
		t.Errorf("expected a warning that the update will fail, got:\n%s", buf.String())
	}
}

func TestOutdated_NothingInstalled(t *testing.T) {
	binDir := setupOutdatedManifest(t, nil)

	var buf bytes.Buffer
	if err := outdated(context.Background(), &buf, &stubHub{}, OutdatedOptions{}); err != nil {
		t.Fatalf("outdated: %v", err)
	}
	if !strings.Contains(buf.String(), "No plugins are installed in "+binDir) {
		t.Errorf("unexpected output: %q", buf.String())
	}

	report, err := runOutdated(t, &stubHub{}, OutdatedOptions{})
	if err != nil || report == nil || len(report) != 0 {
		t.Errorf("expected an empty JSON array, got %v, %v", report, err)
	}
}

func TestOutdated_MalformedManifest(t *testing.T) {
	binDir := setupOutdatedManifest(t, nil)
	writeOutdatedFile(t, filepath.Join(binDir, "plugins.json"), "not json")

	if err := outdated(context.Background(), &bytes.Buffer{}, &stubHub{}, OutdatedOptions{}); err == nil ||
		!strings.Contains(err.Error(), "loading plugin manifest") {
		t.Errorf("expected a manifest error, got %v", err)
	}
}

// TestOutdated_AgainstHubAPI runs the exported Outdated through the real oci
// client against a fake hub, covering the JSON the hub actually serves.
func TestOutdated_AgainstHubAPI(t *testing.T) {
	setupOutdatedManifest(t, []manifest.Plugin{pinned("ossf/scanner", "1.3.0"), pinned("ossf/missing", "1.0.0")})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/plugins/ossf/scanner" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = fmt.Fprintf(w, `{"namespace":"ossf","plugin_id":"scanner","latest_version":"1.4.0",
			"signer_identity":%q,"releases":[{"version":"1.4.0","signed":true},{"version":"1.3.0","signed":true}]}`, hubPin)
	}))
	defer srv.Close()
	viper.Set("hub-url", srv.URL)

	var buf bytes.Buffer
	err := Outdated(context.Background(), &buf, OutdatedOptions{JSON: true, ExitCode: true})
	if !errors.Is(err, ErrUpdatesAvailable) {
		t.Fatalf("expected ErrUpdatesAvailable, got %v", err)
	}
	var report []OutdatedPlugin
	if err := json.Unmarshal(buf.Bytes(), &report); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	got := byName(report)
	if p := got["ossf/scanner"]; p.Status != StatusUpdateAvailable || p.Latest != "1.4.0" || p.IdentityChanged || p.InstalledUnpublished {
		t.Errorf("ossf/scanner: %+v", p)
	}
	if got["ossf/missing"].Status != StatusNotOnHub {
		t.Errorf("ossf/missing: %+v", got["ossf/missing"])
	}
}

func TestCompareSemver(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"1.10.0", "1.9.0", 1},
		{"v1.2.0", "1.2.0", 0},
		{"1.0.0", "1.0.1", -1},
		{"1.0.0-rc.1", "1.0.0", -1},
		{"nightly", "local", 1}, // not semver: string order
	}
	for _, tt := range tests {
		if got := compareSemver(tt.a, tt.b); got != tt.want {
			t.Errorf("compareSemver(%q, %q) = %d, want %d", tt.a, tt.b, got, tt.want)
		}
	}
}
