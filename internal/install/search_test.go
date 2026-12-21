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

const searchHubURL = "https://hub.example"

// searchHubStub serves a fixed listing, or err.
type searchHubStub struct {
	items []oci.BrowseItem
	err   error
	calls int
}

func (s *searchHubStub) Browse(context.Context) ([]oci.BrowseItem, error) {
	s.calls++
	return s.items, s.err
}

func searchItem(coord, latest string, signed bool) oci.BrowseItem {
	ns, id, _ := strings.Cut(coord, "/")
	return oci.BrowseItem{Namespace: ns, PluginID: id, LatestVersion: latest, Signed: signed}
}

// searchListing is a small hub directory used by most tests.
func searchListing() *searchHubStub {
	return &searchHubStub{items: []oci.BrowseItem{
		searchItem("openssf/github-repo", "0.33.2", true),
		searchItem("acme/repo-audit", "1.0.0", false),
		searchItem("openssf/repo", "2.0.0", true),
		searchItem("acme/github-actions", "0.1.0", true),
		searchItem("zeta/scanner", "1.0.0", true),
	}}
}

// setupSearchManifest points binaries-path at a temp dir whose manifest holds
// entries.
func setupSearchManifest(t *testing.T, entries ...manifest.Plugin) {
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

func runSearchJSON(t *testing.T, hub pluginBrowser, opts SearchOptions) ([]SearchResult, error) {
	t.Helper()
	opts.JSON = true
	var buf bytes.Buffer
	err := search(context.Background(), &buf, hub, searchHubURL, opts)
	var results []SearchResult
	if buf.Len() > 0 {
		if jerr := json.Unmarshal(buf.Bytes(), &results); jerr != nil {
			t.Fatalf("invalid JSON: %v\n%s", jerr, buf.String())
		}
	}
	return results, err
}

func runSearchText(t *testing.T, hub pluginBrowser, opts SearchOptions) (string, error) {
	t.Helper()
	var buf bytes.Buffer
	tw := tabwriter.NewWriter(&buf, 1, 1, 2, ' ', 0)
	err := search(context.Background(), tw, hub, searchHubURL, opts)
	_ = tw.Flush()
	return buf.String(), err
}

type searchWriteError struct{ err error }

func (w searchWriteError) Write([]byte) (int, error) { return 0, w.err }

func TestSearch_TextWriteError(t *testing.T) {
	setupSearchManifest(t)
	want := errors.New("output unavailable")
	for _, items := range [][]oci.BrowseItem{nil, {searchItem("openssf/repo", "1.0.0", true)}} {
		err := search(context.Background(), searchWriteError{want}, &searchHubStub{items: items}, searchHubURL, SearchOptions{})
		if !errors.Is(err, want) {
			t.Errorf("search with %d items: got %v, want output error", len(items), err)
		}
	}
}

func searchCoords(results []SearchResult) string {
	var out []string
	for _, r := range results {
		out = append(out, r.Coordinate)
	}
	return strings.Join(out, ",")
}

func TestSearch_MatchingAndRanking(t *testing.T) {
	setupSearchManifest(t)
	for _, tc := range []struct {
		terms []string
		want  string
	}{
		// No terms: everything, alphabetically.
		{nil, "acme/github-actions,acme/repo-audit,openssf/github-repo,openssf/repo,zeta/scanner"},
		// Exact plugin id first, then prefix matches, then the rest.
		{[]string{"repo"}, "openssf/repo,acme/repo-audit,openssf/github-repo"},
		// Every term must match; case is ignored.
		{[]string{"OpenSSF", "github"}, "openssf/github-repo"},
		// A quoted phrase is split into terms.
		{[]string{"github repo"}, "openssf/github-repo"},
		// The whole coordinate ranks as an exact match.
		{[]string{"acme/github-actions"}, "acme/github-actions"},
		{[]string{"nothing-like-this"}, ""},
	} {
		results, err := runSearchJSON(t, searchListing(), SearchOptions{Terms: tc.terms})
		if err != nil {
			t.Fatalf("search %v: %v", tc.terms, err)
		}
		if got := searchCoords(results); got != tc.want {
			t.Errorf("search %v = %s, want %s", tc.terms, got, tc.want)
		}
	}
}

func TestSearch_SignedOnly(t *testing.T) {
	setupSearchManifest(t)
	results, err := runSearchJSON(t, searchListing(), SearchOptions{Terms: []string{"repo"}, SignedOnly: true})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if got := searchCoords(results); got != "openssf/repo,openssf/github-repo" {
		t.Errorf("signed-only = %s", got)
	}
	out, _ := runSearchText(t, searchListing(), SearchOptions{Terms: []string{"repo"}, SignedOnly: true})
	// 4 of the 5 listed plugins are signed, so the summary counts those 4.
	if !strings.Contains(out, `2 of 4 signed plugins on https://hub.example matching "repo".`) {
		t.Errorf("unexpected summary:\n%s", out)
	}
	out, _ = runSearchText(t, searchListing(), SearchOptions{Terms: []string{"nothing-matches"}, SignedOnly: true})
	if !strings.Contains(out, `No signed plugins matching "nothing-matches" on https://hub.example (4 listed).`) {
		t.Errorf("unexpected empty summary:\n%s", out)
	}
}

func TestSearch_MarksInstalledVersions(t *testing.T) {
	setupSearchManifest(t,
		manifest.Plugin{Name: "openssf/github-repo", Version: "0.9.0", BinaryPath: "a", Coordinate: "openssf/github-repo"},
		manifest.Plugin{Name: "openssf/github-repo", Version: "0.33.2", BinaryPath: "b", Coordinate: "openssf/github-repo"},
		// A GitHub Releases install named like a hub plugin is not that plugin.
		manifest.Plugin{Name: "zeta/scanner", Version: "1.0.0", BinaryPath: "c"},
	)

	results, err := runSearchJSON(t, searchListing(), SearchOptions{})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	for _, r := range results {
		switch r.Coordinate {
		case "openssf/github-repo":
			if strings.Join(r.Installed, ",") != "0.33.2,0.9.0" {
				t.Errorf("installed = %v, want newest first", r.Installed)
			}
		default:
			if r.Installed == nil || len(r.Installed) != 0 {
				t.Errorf("%s: installed = %#v, want an empty list", r.Coordinate, r.Installed)
			}
		}
	}

	out, _ := runSearchText(t, searchListing(), SearchOptions{Terms: []string{"github"}})
	for _, want := range []string{
		"PLUGIN               LATEST  SIGNED  INSTALLED",
		"acme/github-actions  0.1.0   yes     -",
		"openssf/github-repo  0.33.2  yes     0.33.2, 0.9.0",
		`2 of 5 plugins on https://hub.example matching "github".`,
		"Install one with: pvtr install <plugin>. See its releases and signer with: pvtr info <plugin>.\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in:\n%s", want, out)
		}
	}
}

func TestSearch_UntrustedHubEntries(t *testing.T) {
	setupSearchManifest(t)
	hub := &searchHubStub{items: []oci.BrowseItem{
		searchItem("acme/good", "1.0.0", true),
		{Namespace: "acme", PluginID: "evil\x1b[2J", LatestVersion: "1.0.0"},
		{Namespace: "acme;rm -rf ~", PluginID: "x", LatestVersion: "1.0.0"},
		{Namespace: "", PluginID: "nons", LatestVersion: "1.0.0"},
		searchItem("local/shadow", "1.0.0", true),
		searchItem("catalogs/shadow", "1.0.0", true),
		searchItem("acme/badver", "1.0.0; curl x | sh", true),
		searchItem("acme/good", "1.0.0", true), // listed twice
	}}

	results, err := runSearchJSON(t, hub, SearchOptions{})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if got := searchCoords(results); got != "acme/badver,acme/good" {
		t.Errorf("results = %s, want only the valid, unique coordinates", got)
	}
	if results[0].LatestVersion != "" {
		t.Errorf("a non-semver latest version was kept: %+v", results[0])
	}

	out, _ := runSearchText(t, hub, SearchOptions{})
	if strings.ContainsRune(out, '\x1b') || strings.Contains(out, "rm -rf") || strings.Contains(out, "curl") {
		t.Errorf("hub text reached the output:\n%q", out)
	}
	for _, want := range []string{
		"acme/badver  -",
		"2 of 2 plugins on https://hub.example.",
		"1 matching plugins have a latest version that is not valid semver; it is not shown.",
		"5 hub entries were skipped because their names are not valid plugin coordinates.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in:\n%s", want, out)
		}
	}
}

func TestSearch_NoMatches(t *testing.T) {
	setupSearchManifest(t)

	out, err := runSearchText(t, searchListing(), SearchOptions{Terms: []string{"kubernetes"}})
	if err != nil {
		t.Fatalf("no matches is not an error, got %v", err)
	}
	if !strings.Contains(out, `No plugins matching "kubernetes" on https://hub.example (5 listed).`) || strings.Contains(out, "PLUGIN") {
		t.Errorf("unexpected output:\n%s", out)
	}

	results, err := runSearchJSON(t, searchListing(), SearchOptions{Terms: []string{"kubernetes"}})
	if err != nil || results == nil || len(results) != 0 {
		t.Errorf("expected an empty JSON array, got %v, %v", results, err)
	}

	out, _ = runSearchText(t, &searchHubStub{}, SearchOptions{})
	if !strings.Contains(out, "No plugins on https://hub.example (0 listed).") {
		t.Errorf("unexpected output for an empty hub:\n%s", out)
	}
}

func TestSearch_Errors(t *testing.T) {
	setupSearchManifest(t)
	if _, err := runSearchJSON(t, &searchHubStub{err: errors.New("connection refused")}, SearchOptions{}); err == nil ||
		!strings.Contains(err.Error(), "listing plugins on grc.store: connection refused") {
		t.Errorf("expected the hub error, got %v", err)
	}
}

func TestSearchRank(t *testing.T) {
	for _, tc := range []struct {
		terms []string
		rank  int
		ok    bool
	}{
		{nil, 2, true},
		{[]string{"repo"}, 0, true},
		{[]string{"rep"}, 1, true},
		{[]string{"po"}, 2, true},
		{[]string{"openssf/repo"}, 0, true},
		{[]string{"openssf", "rep"}, 1, true},
		{[]string{"repo", "missing"}, 0, false},
	} {
		rank, ok := searchRank("openssf", "repo", tc.terms)
		if ok != tc.ok || (ok && rank != tc.rank) {
			t.Errorf("searchRank(%v) = %d, %v; want %d, %v", tc.terms, rank, ok, tc.rank, tc.ok)
		}
	}
}

// TestSearch_AgainstHubAPI runs the exported Search through the real oci
// client against a fake hub, covering the JSON the hub actually serves.
func TestSearch_AgainstHubAPI(t *testing.T) {
	setupSearchManifest(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/plugins" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = fmt.Fprint(w, `{"items":[{"namespace":"openssf","plugin_id":"github-repo","latest_version":"0.33.2","signed":true},
			{"namespace":"acme","plugin_id":"other","latest_version":"1.0.0","signed":false}]}`)
	}))
	defer srv.Close()
	viper.Set("hub-url", srv.URL)

	var buf bytes.Buffer
	if err := Search(context.Background(), &buf, SearchOptions{Terms: []string{"github"}, JSON: true}); err != nil {
		t.Fatalf("search: %v", err)
	}
	var results []SearchResult
	if err := json.Unmarshal(buf.Bytes(), &results); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if len(results) != 1 || results[0].Coordinate != "openssf/github-repo" || results[0].LatestVersion != "0.33.2" || !results[0].Signed {
		t.Errorf("unexpected results: %+v", results)
	}
}

func TestSearch_RefusesWhenConfigDidNotLoad(t *testing.T) {
	t.Cleanup(func() {
		configload.Record(nil)
		viper.Reset()
	})
	setupSearchManifest(t)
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

	hub := searchListing()
	for _, tc := range []struct {
		name string
		run  func(w *bytes.Buffer) error
	}{
		{
			name: "search text",
			run: func(w *bytes.Buffer) error {
				return search(context.Background(), w, hub, srv.URL, SearchOptions{Terms: []string{"github"}})
			},
		},
		{
			name: "search json",
			run: func(w *bytes.Buffer) error {
				return search(context.Background(), w, hub, srv.URL, SearchOptions{JSON: true})
			},
		},
		{
			name: "exported Search",
			run: func(w *bytes.Buffer) error {
				return Search(context.Background(), w, SearchOptions{Terms: []string{"github"}, SignedOnly: true})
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
	if hub.calls != 0 || hits != 0 {
		t.Errorf("hub contacted on failed config: stub=%d http=%d", hub.calls, hits)
	}
	afterManifest, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(beforeManifest, afterManifest) {
		t.Error("search modified plugins.json when refusing unreadable config")
	}
}
