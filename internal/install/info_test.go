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

	"github.com/privateerproj/privateer-sdk/internal/configload"
	"github.com/privateerproj/privateer-sdk/internal/manifest"
	"github.com/privateerproj/privateer-sdk/internal/oci"
)

const (
	infoPin   = "keyless:https://token.actions.githubusercontent.com#.github/workflows/release.yml"
	infoHub   = "https://hub.example"
	infoCoord = "acme/scanner"
)

// infoHubStub answers GetPluginDetails with detail, or with err when set. A
// nil detail and nil err is "not found".
type infoHubStub struct {
	detail *oci.PluginDetail
	err    error
	calls  []string
}

func (s *infoHubStub) GetPluginDetails(_ context.Context, namespace, pluginID string) (*oci.PluginDetail, error) {
	s.calls = append(s.calls, namespace+"/"+pluginID)
	if s.err != nil {
		return nil, s.err
	}
	if s.detail == nil {
		return nil, fmt.Errorf("%w: %s/%s", oci.ErrPluginNotFound, namespace, pluginID)
	}
	return s.detail, nil
}

// infoDetail is a hub record for infoCoord whose latest version is the first.
func infoDetail(identity string, versions ...string) *oci.PluginDetail {
	d := &oci.PluginDetail{Namespace: "acme", PluginID: "scanner", SignerIdentity: identity}
	if len(versions) > 0 {
		d.LatestVersion = versions[0]
	}
	for _, v := range versions {
		d.Releases = append(d.Releases, oci.PluginRelease{Version: v, Signed: true, IndexDigest: "sha256:" + v})
	}
	return d
}

func infoEntry(version, identity string) manifest.Plugin {
	return manifest.Plugin{
		Name:           infoCoord,
		Version:        version,
		BinaryPath:     infoCoord + "/" + version + "/bin",
		Coordinate:     infoCoord,
		IndexDigest:    "sha256:" + version,
		SignerIdentity: identity,
	}
}

// setupInfoManifest points binaries-path at a temp dir whose manifest holds
// entries. Info only reads the manifest, so no binaries are made.
func setupInfoManifest(t *testing.T, entries ...manifest.Plugin) {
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
}

// runInfoJSON runs info with --json and returns the decoded report.
func runInfoJSON(t *testing.T, hub pluginDetailSource, arg string) (PluginInfo, error) {
	t.Helper()
	var buf bytes.Buffer
	err := info(context.Background(), &buf, hub, infoHub, arg, InfoOptions{JSON: true})
	var report PluginInfo
	if buf.Len() > 0 {
		if jerr := json.Unmarshal(buf.Bytes(), &report); jerr != nil {
			t.Fatalf("invalid JSON output: %v\n%s", jerr, buf.String())
		}
	}
	return report, err
}

// runInfoText runs info and returns the text output aligned as the harness
// writer would align it.
func runInfoText(t *testing.T, hub pluginDetailSource, arg string) (string, error) {
	t.Helper()
	var buf bytes.Buffer
	tw := tabwriter.NewWriter(&buf, 1, 1, 2, ' ', 0)
	err := info(context.Background(), tw, hub, infoHub, arg, InfoOptions{})
	_ = tw.Flush()
	return buf.String(), err
}

func TestInfo_NotInstalled(t *testing.T) {
	setupInfoManifest(t)
	hub := &infoHubStub{detail: infoDetail(infoPin, "1.2.0", "1.10.0", "1.0.0")}

	report, err := runInfoJSON(t, hub, infoCoord)
	if err != nil {
		t.Fatalf("info: %v", err)
	}
	if !report.Published || report.LatestVersion != "1.2.0" || report.SignerIdentity != infoPin || report.Hub != infoHub {
		t.Errorf("unexpected hub fields: %+v", report)
	}
	if report.Identity != IdentityNotInstalled || report.UpdateAvailable || len(report.Installed) != 0 {
		t.Errorf("unexpected local fields: %+v", report)
	}
	// Releases are sorted newest first as semver, not as strings.
	var got []string
	for _, r := range report.Releases {
		got = append(got, r.Version)
	}
	if strings.Join(got, ",") != "1.10.0,1.2.0,1.0.0" {
		t.Errorf("releases = %v, want newest first", got)
	}

	out, err := runInfoText(t, hub, infoCoord)
	if err != nil {
		t.Fatalf("info: %v", err)
	}
	for _, want := range []string{
		"Plugin:    acme/scanner",
		"Hub:       https://hub.example",
		"Latest:    1.2.0",
		`Signer:    "` + infoPin + `"`,
		"VERSION  SIGNED  INSTALLED",
		"1.10.0   yes     no",
		"Not installed. Install it with: pvtr install acme/scanner",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in:\n%s", want, out)
		}
	}
}

func TestInfo_InstalledWithUpdate(t *testing.T) {
	setupInfoManifest(t, infoEntry("1.0.0", infoPin), infoEntry("1.1.0", infoPin))
	hub := &infoHubStub{detail: infoDetail(infoPin, "1.2.0", "1.1.0", "1.0.0")}

	report, err := runInfoJSON(t, hub, infoCoord)
	if err != nil {
		t.Fatalf("info: %v", err)
	}
	if !report.UpdateAvailable || report.Identity != IdentityMatch || report.PinnedIdentity != infoPin {
		t.Errorf("unexpected report: %+v", report)
	}
	if len(report.Installed) != 2 || report.Installed[0].Version != "1.1.0" || !report.Installed[0].Signed || !report.Installed[0].Published {
		t.Errorf("installed = %+v, want 1.1.0 first, signed and published", report.Installed)
	}
	installedReleases := map[string]bool{}
	for _, r := range report.Releases {
		installedReleases[r.Version] = r.Installed
	}
	if installedReleases["1.2.0"] || !installedReleases["1.1.0"] || !installedReleases["1.0.0"] {
		t.Errorf("release installed flags wrong: %v", installedReleases)
	}

	out, _ := runInfoText(t, hub, infoCoord)
	for _, want := range []string{
		"Installed: 1.1.0, 1.0.0",
		`Pinned:    "` + infoPin + `" (matches the hub)`,
		"Update available: pvtr install acme/scanner@1.2.0",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in:\n%s", want, out)
		}
	}
}

func TestInfo_UpToDateHasNoUpdateLine(t *testing.T) {
	setupInfoManifest(t, infoEntry("v1.2.0", infoPin))
	hub := &infoHubStub{detail: infoDetail(infoPin, "1.2.0", "1.0.0")}

	report, err := runInfoJSON(t, hub, infoCoord)
	if err != nil {
		t.Fatalf("info: %v", err)
	}
	// "v1.2.0" installed is the same version as "1.2.0" published.
	if report.UpdateAvailable || !report.Releases[0].Installed || !report.Installed[0].Published {
		t.Errorf("expected v1.2.0 to match 1.2.0, got %+v", report)
	}
	if out, _ := runInfoText(t, hub, infoCoord); strings.Contains(out, "Update available") {
		t.Errorf("unexpected update line:\n%s", out)
	}
}

func TestInfo_IdentityStatuses(t *testing.T) {
	const rotated = "keyless:https://token.actions.githubusercontent.com#.github/workflows/new.yml"
	for _, tc := range []struct {
		name     string
		pinned   string
		hub      string
		want     IdentityStatus
		wantText string
	}{
		{"match", infoPin, infoPin, IdentityMatch, "(matches the hub)"},
		{"changed", infoPin, rotated, IdentityChanged, "Install will enforce your pinned identity, so verify the rotation with the publisher before re-pinning"},
		{"hub declares none", infoPin, "", IdentityHubUndeclared, "the hub declares no identity to compare with"},
		{"local install without a pin", "", infoPin, IdentityNotPinned, "none (installed without a signer pin)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupInfoManifest(t, infoEntry("1.0.0", tc.pinned))
			hub := &infoHubStub{detail: infoDetail(tc.hub, "1.0.0")}

			report, err := runInfoJSON(t, hub, infoCoord)
			if err != nil {
				t.Fatalf("info: %v", err)
			}
			if report.Identity != tc.want {
				t.Errorf("identity = %q, want %q", report.Identity, tc.want)
			}
			out, _ := runInfoText(t, hub, infoCoord)
			if !strings.Contains(out, tc.wantText) {
				t.Errorf("expected %q in:\n%s", tc.wantText, out)
			}
			if strings.Contains(out, "uninstall") {
				t.Errorf("advice must not suggest dropping the pin:\n%s", out)
			}
		})
	}
}

func TestInfo_PinComesFromNewestInstall(t *testing.T) {
	const old = "keyless:old"
	setupInfoManifest(t, infoEntry("1.0.0", old), infoEntry("2.0.0", infoPin))
	hub := &infoHubStub{detail: infoDetail(infoPin, "2.0.0", "1.0.0")}

	report, err := runInfoJSON(t, hub, infoCoord)
	if err != nil {
		t.Fatalf("info: %v", err)
	}
	if report.PinnedIdentity != infoPin || report.Identity != IdentityMatch {
		t.Errorf("expected the 2.0.0 pin to be reported, got %+v", report)
	}
}

func TestInfo_InstalledVersionUnpublished(t *testing.T) {
	setupInfoManifest(t, infoEntry("0.9.0", infoPin))
	hub := &infoHubStub{detail: infoDetail(infoPin, "1.0.0")}

	report, err := runInfoJSON(t, hub, infoCoord)
	if err != nil {
		t.Fatalf("info: %v", err)
	}
	if report.Installed[0].Published {
		t.Errorf("expected 0.9.0 to be reported as unpublished: %+v", report.Installed)
	}
	if out, _ := runInfoText(t, hub, infoCoord); !strings.Contains(out, "Installed version 0.9.0 is no longer published on grc.store.") {
		t.Errorf("expected an unpublished note, got:\n%s", out)
	}
}

func TestInfo_NotPublished(t *testing.T) {
	setupInfoManifest(t, infoEntry("1.0.0", infoPin))
	hub := &infoHubStub{}

	report, err := runInfoJSON(t, hub, infoCoord)
	if !errors.Is(err, ErrNotPublished) {
		t.Fatalf("expected ErrNotPublished, got %v", err)
	}
	// The local install is still reported, so a plugin pulled from the hub
	// does not disappear from view.
	if report.Published || len(report.Installed) != 1 || report.Identity != IdentityNotPublished {
		t.Errorf("unexpected report: %+v", report)
	}
	// One answer to "is it published": every installed version agrees with
	// the top-level field.
	for _, in := range report.Installed {
		if in.Published {
			t.Errorf("installed %s reported as published while the hub has no record", in.Version)
		}
	}
	out, _ := runInfoText(t, hub, infoCoord)
	if !strings.Contains(out, "Status:    not published on this hub") || strings.Contains(out, "VERSION") ||
		!strings.Contains(out, "(the hub has no record of this plugin to compare with)") ||
		strings.Contains(out, "is no longer published") {
		t.Errorf("unexpected output:\n%s", out)
	}
}

func TestInfo_OtherInstallsWithSameName(t *testing.T) {
	// A GitHub Releases install named like the coordinate is not the hub
	// plugin: it is listed separately and not counted as installed.
	setupInfoManifest(t, manifest.Plugin{Name: infoCoord, Version: "0.5.0", BinaryPath: "scanner"})
	hub := &infoHubStub{detail: infoDetail(infoPin, "1.0.0")}

	report, err := runInfoJSON(t, hub, infoCoord)
	if err != nil {
		t.Fatalf("info: %v", err)
	}
	if len(report.Installed) != 0 || report.Identity != IdentityNotInstalled || report.UpdateAvailable {
		t.Errorf("a non-hub install was treated as the hub plugin: %+v", report)
	}
	if len(report.OtherInstalls) != 1 || report.OtherInstalls[0] != "acme/scanner@0.5.0" {
		t.Errorf("otherInstalls = %v", report.OtherInstalls)
	}
	if out, _ := runInfoText(t, hub, infoCoord); !strings.Contains(out, "acme/scanner@0.5.0 is also installed, but not from grc.store") {
		t.Errorf("expected the other install to be noted, got:\n%s", out)
	}
}

func TestInfo_PinComesFromInstallsLookup(t *testing.T) {
	// A newer same-name install that did not come from grc.store (empty
	// Coordinate) must not override the pin enforced by grc.store installs, so
	// info and install both read from the grc.store entry via pinEntry.
	const other = "keyless:other"
	setupInfoManifest(t, infoEntry("1.0.0", infoPin),
		manifest.Plugin{Name: infoCoord, Version: "3.0.0", BinaryPath: "scanner", SignerIdentity: other})
	hub := &infoHubStub{detail: infoDetail(infoPin, "1.0.0")}

	m, err := manifest.Load(viper.GetString("binaries-path"))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	report, err := runInfoJSON(t, hub, infoCoord)
	if err != nil {
		t.Fatalf("info: %v", err)
	}
	if want := pinEntry(m, infoCoord); want == nil || report.PinnedIdentity != want.SignerIdentity {
		t.Fatalf("info pin %q differs from install's %+v", report.PinnedIdentity, want)
	}
	if report.PinnedFrom != infoCoord+"@1.0.0" || report.Identity != IdentityMatch {
		t.Errorf("unexpected pin report: from=%q identity=%q", report.PinnedFrom, report.Identity)
	}
	out, _ := runInfoText(t, hub, infoCoord)
	if !strings.Contains(out, `Pinned:    "`+infoPin+`" (matches the hub)`) {
		t.Errorf("expected grc.store pin in output, got:\n%s", out)
	}
}

func TestInfo_PinFromOtherInstallOnly(t *testing.T) {
	// An entry without a grc.store coordinate does not establish a local
	// signer pin for grc.store installs.
	setupInfoManifest(t, manifest.Plugin{Name: infoCoord, Version: "0.5.0", BinaryPath: "scanner", SignerIdentity: infoPin})
	hub := &infoHubStub{detail: infoDetail(infoPin, "1.0.0")}

	report, err := runInfoJSON(t, hub, infoCoord)
	if err != nil {
		t.Fatalf("info: %v", err)
	}
	if len(report.Installed) != 0 || report.PinnedIdentity != "" || report.Identity != IdentityNotInstalled {
		t.Errorf("non-grc.store entry should not supply a pin: %+v", report)
	}
	out, _ := runInfoText(t, hub, infoCoord)
	if !strings.Contains(out, "Not installed.") || strings.Contains(out, "Pinned:") {
		t.Errorf("unexpected output:\n%s", out)
	}
}

func TestInfo_RejectsHubDataThatIsNotSemver(t *testing.T) {
	setupInfoManifest(t, infoEntry("1.0.0", infoPin))
	for name, detail := range map[string]*oci.PluginDetail{
		"latest":  {Namespace: "acme", PluginID: "scanner", LatestVersion: "1.2.0; curl x | sh", Releases: []oci.PluginRelease{{Version: "1.0.0"}}},
		"release": {Namespace: "acme", PluginID: "scanner", LatestVersion: "1.0.0", Releases: []oci.PluginRelease{{Version: "1.0.0"}, {Version: "\x1b[2J9.9.9"}}},
	} {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			err := info(context.Background(), &buf, &infoHubStub{detail: detail}, infoHub, infoCoord, InfoOptions{})
			if err == nil || !strings.Contains(err.Error(), "not valid semver") {
				t.Fatalf("expected a semver error, got %v", err)
			}
			if strings.ContainsRune(err.Error(), '\x1b') || buf.Len() != 0 {
				t.Errorf("hub text reached the output: err=%q out=%q", err.Error(), buf.String())
			}
		})
	}
}

func TestInfo_SignerIsQuoted(t *testing.T) {
	setupInfoManifest(t)
	hub := &infoHubStub{detail: infoDetail("keyless:\x1b]0;pwned\x07", "1.0.0")}

	out, err := runInfoText(t, hub, infoCoord)
	if err != nil {
		t.Fatalf("info: %v", err)
	}
	if strings.ContainsAny(out, "\x1b\x07") || !strings.Contains(out, `"keyless:\x1b]0;pwned\a"`) {
		t.Errorf("expected the signer quoted, got:\n%q", out)
	}
}

func TestInfo_BadArguments(t *testing.T) {
	setupInfoManifest(t)
	hub := &infoHubStub{detail: infoDetail(infoPin, "1.0.0")}
	for arg, want := range map[string]string{
		"":                   "must not be empty",
		"scanner":            "not a grc.store coordinate",
		"acme/scanner@1.0.0": "takes a plugin, not a version",
		"local/scanner":      "reserved",
	} {
		_, err := runInfoJSON(t, hub, arg)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("info(%q): expected %q, got %v", arg, want, err)
		}
		if !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("info(%q): expected ErrInvalidArgument in %v", arg, err)
		}
	}
	if len(hub.calls) != 0 {
		t.Errorf("bad arguments reached the hub: %v", hub.calls)
	}
}

func TestInfo_HubFailure(t *testing.T) {
	setupInfoManifest(t)
	_, err := runInfoJSON(t, &infoHubStub{err: errors.New("connection refused")}, infoCoord)
	if err == nil || !strings.Contains(err.Error(), "looking up acme/scanner on grc.store: connection refused") {
		t.Errorf("expected the lookup error, got %v", err)
	}
	if errors.Is(err, ErrInvalidArgument) || errors.Is(err, ErrNotPublished) {
		t.Errorf("a hub failure must not read as a bad argument or as not published: %v", err)
	}
}

func TestInfo_EmptyReleaseList(t *testing.T) {
	setupInfoManifest(t, infoEntry("1.0.0", infoPin))
	hub := &infoHubStub{detail: &oci.PluginDetail{Namespace: "acme", PluginID: "scanner", SignerIdentity: infoPin}}

	report, err := runInfoJSON(t, hub, infoCoord)
	if err != nil {
		t.Fatalf("info: %v", err)
	}
	// The hub has a record but lists no release, so the installed version is
	// not in its release list.
	if report.Releases == nil || len(report.Releases) != 0 || report.Installed[0].Published || report.UpdateAvailable {
		t.Errorf("unexpected report: %+v", report)
	}
	if out, _ := runInfoText(t, hub, infoCoord); !strings.Contains(out, "No releases are published.") || !strings.Contains(out, "Latest:    -") {
		t.Errorf("unexpected output:\n%s", out)
	}
}

// TestInfo_AgainstHubAPI runs the exported Info through the real oci client
// against a fake hub, covering the JSON the hub actually serves.
func TestInfo_AgainstHubAPI(t *testing.T) {
	setupInfoManifest(t, infoEntry("1.3.0", infoPin))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/plugins/acme/scanner" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = fmt.Fprintf(w, `{"namespace":"acme","plugin_id":"scanner","latest_version":"1.4.0","signer_identity":%q,
			"releases":[{"version":"1.3.0","index_digest":"sha256:a","signed":true},{"version":"1.4.0","index_digest":"sha256:b","signed":false}]}`, infoPin)
	}))
	defer srv.Close()
	viper.Set("hub-url", srv.URL)

	var buf bytes.Buffer
	if err := Info(context.Background(), &buf, infoCoord, InfoOptions{JSON: true}); err != nil {
		t.Fatalf("info: %v", err)
	}
	var report PluginInfo
	if err := json.Unmarshal(buf.Bytes(), &report); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if report.Hub != srv.URL || !report.UpdateAvailable || report.Identity != IdentityMatch {
		t.Errorf("unexpected report: %+v", report)
	}
	if r := report.Releases[0]; r.Version != "1.4.0" || r.Signed || r.IndexDigest != "sha256:b" || r.Installed {
		t.Errorf("unexpected newest release: %+v", r)
	}

	if err := Info(context.Background(), &bytes.Buffer{}, "acme/missing", InfoOptions{}); !errors.Is(err, ErrNotPublished) {
		t.Errorf("expected ErrNotPublished for a 404, got %v", err)
	}
}

func TestInfo_RefusesWhenConfigDidNotLoad(t *testing.T) {
	t.Cleanup(func() {
		configload.Record(nil)
		viper.Reset()
	})
	setupInfoManifest(t, infoEntry("1.0.0", infoPin))
	manifestPath := filepath.Join(viper.GetString("binaries-path"), "plugins.json")
	beforeManifest, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}

	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	t.Setenv("PVTR_HUB_URL", srv.URL)

	cfgPath := filepath.Join(t.TempDir(), "broken.yml")
	viper.SetConfigFile(cfgPath)
	loadErr := errors.New("yaml: line 2: did not find expected node content")
	configload.Record(loadErr)

	hub := &infoHubStub{}
	for _, tc := range []struct {
		name string
		run  func(w *bytes.Buffer) error
	}{
		{
			name: "info text",
			run: func(w *bytes.Buffer) error {
				return info(context.Background(), w, hub, srv.URL, infoCoord, InfoOptions{})
			},
		},
		{
			name: "info json",
			run: func(w *bytes.Buffer) error {
				return info(context.Background(), w, hub, srv.URL, infoCoord, InfoOptions{JSON: true})
			},
		},
		{
			name: "exported Info",
			run: func(w *bytes.Buffer) error {
				return Info(context.Background(), w, infoCoord, InfoOptions{JSON: true})
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := tc.run(&out)
			if !errors.Is(err, ErrConfigUnreadable) {
				t.Fatalf("got %v, want ErrConfigUnreadable", err)
			}
			if !errors.Is(err, loadErr) {
				t.Errorf("got %v, want underlying load error %v", err, loadErr)
			}
			if !strings.Contains(err.Error(), cfgPath) {
				t.Errorf("err = %q, want config path %s", err, cfgPath)
			}
			if out.Len() != 0 {
				t.Errorf("unexpected output on failed config: %q", out.String())
			}
		})
	}
	if len(hub.calls) != 0 || hits != 0 {
		t.Errorf("hub contacted on failed config: stub=%d http=%d", len(hub.calls), hits)
	}
	afterManifest, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(beforeManifest, afterManifest) {
		t.Error("info modified plugins.json when refusing unreadable config")
	}
}
