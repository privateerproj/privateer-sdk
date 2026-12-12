package command

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"text/tabwriter"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/pluginkit"
)

type verifyCatalog struct {
	coord     pluginkit.CatalogCoordinate
	content   []byte
	signer    string
	noDigest  bool
	skipYAML  bool
	rawDigest string
}

func setupVerifyCatalogDir(t *testing.T, catalogs ...verifyCatalog) string {
	t.Helper()
	t.Cleanup(viper.Reset)
	binDir := t.TempDir()
	viper.Set("binaries-path", binDir)
	for _, cat := range catalogs {
		yamlPath := pluginkit.CatalogCachePath(binDir, cat.coord)
		if err := os.MkdirAll(filepath.Dir(yamlPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if !cat.skipYAML {
			if err := os.WriteFile(yamlPath, cat.content, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if !cat.noDigest {
			d := cat.rawDigest
			if d == "" {
				d = pluginkit.CatalogDigestBytes(cat.content) + "\n"
			}
			if err := os.WriteFile(pluginkit.CatalogDigestPath(binDir, cat.coord), []byte(d), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if cat.signer != "" {
			if err := os.WriteFile(pluginkit.CatalogPinPath(binDir, cat.coord), []byte(cat.signer+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return binDir
}

func runVerifyCatalogsJSON(t *testing.T, opts VerifyOptions) ([]CatalogVerifyResult, error) {
	t.Helper()
	opts.Catalogs = true
	opts.JSON = true
	var buf bytes.Buffer
	err := VerifyInstalledPlugins(&buf, opts)
	var results []CatalogVerifyResult
	if buf.Len() > 0 {
		if jerr := json.Unmarshal(buf.Bytes(), &results); jerr != nil {
			t.Fatalf("invalid JSON: %v\n%s", jerr, buf.String())
		}
	}
	return results, err
}

func runVerifyCatalogsText(t *testing.T, opts VerifyOptions) (string, error) {
	t.Helper()
	opts.Catalogs = true
	var buf bytes.Buffer
	tw := tabwriter.NewWriter(&buf, 1, 1, 2, ' ', 0)
	err := VerifyInstalledPlugins(tw, opts)
	_ = tw.Flush()
	return buf.String(), err
}

func TestVerifyCatalogs_AllVerifiedAndSorted(t *testing.T) {
	setupVerifyCatalogDir(t,
		verifyCatalog{coord: pluginkit.CatalogCoordinate{Namespace: "openssf", ID: "osps-baseline", Version: "v1.10.0"}, content: []byte("v10"), signer: "keyless:issuer#wf"},
		verifyCatalog{coord: pluginkit.CatalogCoordinate{Namespace: "openssf", ID: "osps-baseline", Version: "v1.9.0"}, content: []byte("v9"), signer: "keyless:issuer#wf"},
		verifyCatalog{coord: pluginkit.CatalogCoordinate{Namespace: "finos-ccc", ID: "ccc.iam", Version: "v2026.11"}, content: []byte("ccc"), signer: "keyless:finos#wf"},
	)

	results, err := runVerifyCatalogsJSON(t, VerifyOptions{})
	if err != nil {
		t.Fatalf("verify catalogs: %v", err)
	}
	var keys []string
	for _, r := range results {
		keys = append(keys, r.Coordinate+"@"+r.Version)
		if r.Status != VerifyStatusVerified || !r.Signed || r.PinnedSigner == "" || r.ActualDigest != r.RecordedDigest || r.Message != "" {
			t.Errorf("unexpected result: %+v", r)
		}
	}
	if strings.Join(keys, ",") != "finos-ccc/ccc.iam@v2026.11,openssf/osps-baseline@v1.9.0,openssf/osps-baseline@v1.10.0" {
		t.Errorf("results not sorted: %v", keys)
	}

	out, err := runVerifyCatalogsText(t, VerifyOptions{})
	if err != nil {
		t.Fatalf("verify catalogs text: %v", err)
	}
	for _, want := range []string{
		"CATALOG",
		"openssf/osps-baseline",
		"3 checked: 3 verified, 0 failed. Unsigned catalogs are allowed; set require-signed-plugins to refuse them.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in:\n%s", want, out)
		}
	}
}

func TestVerifyCatalogs_ModifiedAndMissing(t *testing.T) {
	cMod := pluginkit.CatalogCoordinate{Namespace: "openssf", ID: "osps-baseline", Version: "v1"}
	cMiss := pluginkit.CatalogCoordinate{Namespace: "openssf", ID: "osps-baseline", Version: "v2"}
	binDir := setupVerifyCatalogDir(t,
		verifyCatalog{coord: cMod, content: []byte("original"), signer: "keyless:issuer#wf"},
		verifyCatalog{coord: cMiss, content: []byte("gone"), signer: "keyless:issuer#wf", skipYAML: true},
	)
	if err := os.WriteFile(pluginkit.CatalogCachePath(binDir, cMod), []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}

	results, err := runVerifyCatalogsJSON(t, VerifyOptions{})
	if !errors.Is(err, ErrVerifyFailed) || !strings.Contains(err.Error(), "catalog verification failed:") {
		t.Fatalf("expected catalog verification failure wrapping ErrVerifyFailed, got %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("got %d results, want 2", len(results))
	}
	if results[0].Status != VerifyStatusModified || results[0].ActualDigest == results[0].RecordedDigest {
		t.Errorf("v1 result = %+v, want modified", results[0])
	}
	if results[1].Status != VerifyStatusMissing || results[1].ActualDigest != "" {
		t.Errorf("v2 result = %+v, want missing", results[1])
	}
}

func TestVerifyCatalogs_UnrecordedAndRequireSignedPolicy(t *testing.T) {
	cUnrec := pluginkit.CatalogCoordinate{Namespace: "openssf", ID: "osps-baseline", Version: "v1"}
	cUnsigned := pluginkit.CatalogCoordinate{Namespace: "acme", ID: "unsigned", Version: "v1"}
	setupVerifyCatalogDir(t,
		verifyCatalog{coord: cUnrec, content: []byte("legacy"), signer: "keyless:issuer#wf", noDigest: true},
		verifyCatalog{coord: cUnsigned, content: []byte("unsigned")},
	)

	// Without require-signed-plugins: unrecorded does not fail, unsigned with valid digest verifies.
	results, err := runVerifyCatalogsJSON(t, VerifyOptions{})
	if err != nil {
		t.Fatalf("expected no failure without require-signed-plugins, got %v", err)
	}
	if len(results) != 2 || results[0].Status != VerifyStatusVerified || results[1].Status != VerifyStatusUnrecorded {
		t.Fatalf("unexpected results: %+v", results)
	}
	if results[1].ActualDigest != pluginkit.CatalogDigestBytes([]byte("legacy")) {
		t.Errorf("expected ActualDigest for unrecorded catalog, got %q", results[1].ActualDigest)
	}

	// With require-signed-plugins: both unsigned and unrecorded are refused.
	viper.Set("require-signed-plugins", true)
	results, err = runVerifyCatalogsJSON(t, VerifyOptions{})
	if !errors.Is(err, ErrVerifyFailed) {
		t.Fatalf("expected ErrVerifyFailed under require-signed-plugins, got %v", err)
	}
	for _, r := range results {
		if r.Status != VerifyStatusRefused || r.ActualDigest == "" {
			t.Errorf("expected refused with ActualDigest, got %+v", r)
		}
	}
}

func TestVerifyCatalogs_InvalidMetadataFailsClosed(t *testing.T) {
	cBadDigest := pluginkit.CatalogCoordinate{Namespace: "openssf", ID: "bad-digest", Version: "v1"}
	cEmptyPin := pluginkit.CatalogCoordinate{Namespace: "openssf", ID: "empty-pin", Version: "v1"}
	binDir := setupVerifyCatalogDir(t,
		verifyCatalog{coord: cBadDigest, content: []byte("ok"), rawDigest: "not-a-digest\n"},
		verifyCatalog{coord: cEmptyPin, content: []byte("ok")},
	)
	if err := os.WriteFile(pluginkit.CatalogPinPath(binDir, cEmptyPin), []byte("  \n"), 0o644); err != nil {
		t.Fatal(err)
	}

	results, err := runVerifyCatalogsJSON(t, VerifyOptions{})
	if !errors.Is(err, ErrVerifyFailed) || !strings.Contains(err.Error(), "catalog verification failed:") {
		t.Fatalf("expected catalog verification failure wrapping ErrVerifyFailed, got %v", err)
	}
	for _, r := range results {
		if r.Status != VerifyStatusError || r.ActualDigest != pluginkit.CatalogDigestBytes([]byte("ok")) {
			t.Errorf("expected error status with ActualDigest, got %+v", r)
		}
	}
}

func TestVerifyCatalogs_FilterAndEmpty(t *testing.T) {
	t.Cleanup(viper.Reset)
	viper.Set("binaries-path", filepath.Join(t.TempDir(), "missing"))
	out, err := runVerifyCatalogsText(t, VerifyOptions{})
	if err != nil || !strings.Contains(out, "No cached catalogs") {
		t.Fatalf("empty dir: err=%v out=%q", err, out)
	}
	if _, err := runVerifyCatalogsJSON(t, VerifyOptions{Plugins: []string{"openssf/osps-baseline"}}); err == nil || !strings.Contains(err.Error(), "not cached") {
		t.Fatalf("missing requested catalog: got %v", err)
	}
	if _, err := runVerifyCatalogsJSON(t, VerifyOptions{Plugins: []string{"not-a-coord"}}); err == nil || !strings.Contains(err.Error(), "not a grc.store catalog coordinate") {
		t.Fatalf("invalid coordinate with missing binDir: got %v", err)
	}

	c1 := pluginkit.CatalogCoordinate{Namespace: "openssf", ID: "osps-baseline", Version: "v1"}
	c2 := pluginkit.CatalogCoordinate{Namespace: "openssf", ID: "osps-baseline", Version: "v2"}
	c3 := pluginkit.CatalogCoordinate{Namespace: "finos-ccc", ID: "ccc.iam", Version: "v1"}
	setupVerifyCatalogDir(t,
		verifyCatalog{coord: c1, content: []byte("1"), signer: "keyless:a"},
		verifyCatalog{coord: c2, content: []byte("2"), signer: "keyless:a"},
		verifyCatalog{coord: c3, content: []byte("3"), signer: "keyless:b"},
	)

	// Bare coordinate selects all cached versions of that catalog.
	results, err := runVerifyCatalogsJSON(t, VerifyOptions{Plugins: []string{"openssf/osps-baseline"}})
	if err != nil || len(results) != 2 {
		t.Fatalf("bare filter: err=%v results=%+v", err, results)
	}
	// Versioned coordinate selects only that version.
	results, err = runVerifyCatalogsJSON(t, VerifyOptions{Plugins: []string{"openssf/osps-baseline@v2"}})
	if err != nil || len(results) != 1 || results[0].Version != "v2" {
		t.Fatalf("version filter: err=%v results=%+v", err, results)
	}
}

func TestVerifyCatalogs_SymlinkEscapeRefused(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside.yaml")
	if err := os.WriteFile(outside, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := pluginkit.CatalogCoordinate{Namespace: "openssf", ID: "osps-baseline", Version: "v1"}
	binDir := setupVerifyCatalogDir(t, verifyCatalog{coord: c, content: []byte("secret"), skipYAML: true})
	linkPath := pluginkit.CatalogCachePath(binDir, c)
	if err := os.Symlink(outside, linkPath); err != nil {
		t.Skipf("cannot create symlink here: %v", err)
	}

	results, err := runVerifyCatalogsJSON(t, VerifyOptions{})
	if !errors.Is(err, ErrVerifyFailed) {
		t.Fatalf("expected ErrVerifyFailed for symlink escape, got %v", err)
	}
	if len(results) != 1 || results[0].Status != VerifyStatusError || !strings.Contains(results[0].Message, "symlink") {
		t.Fatalf("expected symlink error, got %+v", results)
	}
}
