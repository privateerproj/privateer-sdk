package harness

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/command"
	"github.com/privateerproj/privateer-sdk/internal/manifest"
	"github.com/privateerproj/privateer-sdk/pluginkit"
)

// verifyBufWriter is a minimal Writer capturing output and recording Flush.
type verifyBufWriter struct {
	bytes.Buffer
	flushed bool
}

func (b *verifyBufWriter) Flush() error {
	b.flushed = true
	return nil
}

// verifyFixture installs acme/scanner@1.0.0 with a recorded digest and
// returns the binary's path.
func verifyFixture(t *testing.T) string {
	t.Helper()
	t.Cleanup(viper.Reset)
	binDir := t.TempDir()
	viper.Set("binaries-path", binDir)
	bin := filepath.Join(binDir, "acme", "scanner", "1.0.0", "bin")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(bin, []byte("binary"), 0o755); err != nil {
		t.Fatalf("write: %v", err)
	}
	m := &manifest.Manifest{Plugins: map[string]manifest.Plugin{}}
	m.Add(manifest.Plugin{
		Name: "acme/scanner", Version: "1.0.0", BinaryPath: "acme/scanner/1.0.0/bin", Coordinate: "acme/scanner",
		IndexDigest: "sha256:i", SignerIdentity: "keyless:x", BinaryDigest: manifest.DigestBytes([]byte("binary")),
	})
	if err := m.Save(binDir); err != nil {
		t.Fatalf("save: %v", err)
	}
	return bin
}

func runVerifyCmd(t *testing.T, args ...string) (*verifyBufWriter, error) {
	t.Helper()
	w := &verifyBufWriter{}
	cmd := GetVerifyCmd(func() Writer { return w })
	cmd.SetArgs(args)
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	return w, cmd.Execute()
}

func TestGetVerifyCmd_Shape(t *testing.T) {
	cmd := GetVerifyCmd(func() Writer { return &verifyBufWriter{} })
	if !strings.HasPrefix(cmd.Use, "verify") || cmd.Flags().Lookup("json") == nil || cmd.Flags().Lookup("catalogs") == nil || !cmd.SilenceUsage {
		t.Errorf("unexpected command shape: use=%q", cmd.Use)
	}
}

func TestVerifyCmd_PassesAndFails(t *testing.T) {
	bin := verifyFixture(t)

	w, err := runVerifyCmd(t)
	if err != nil {
		t.Fatalf("verify: %v\n%s", err, w.String())
	}
	if !strings.Contains(w.String(), "1 checked: 1 verified, 0 failed.") || !w.flushed {
		t.Errorf("unexpected output (flushed=%v):\n%s", w.flushed, w.String())
	}

	if err := os.WriteFile(bin, []byte("tampered"), 0o755); err != nil {
		t.Fatalf("write: %v", err)
	}
	w, err = runVerifyCmd(t, "acme/scanner", "--json")
	if !errors.Is(err, command.ErrVerifyFailed) {
		t.Fatalf("expected ErrVerifyFailed, got %v", err)
	}
	var results []command.VerifyResult
	if err := json.Unmarshal(w.Bytes(), &results); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, w.String())
	}
	if len(results) != 1 || results[0].Status != command.VerifyStatusModified {
		t.Errorf("unexpected results: %+v", results)
	}
}

func TestVerifyCmd_UnknownPlugin(t *testing.T) {
	verifyFixture(t)
	if _, err := runVerifyCmd(t, "acme/other"); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Errorf("expected a not-installed error, got %v", err)
	}
}

func TestVerifyCmd_CatalogsPassesAndFails(t *testing.T) {
	t.Cleanup(viper.Reset)
	binDir := t.TempDir()
	viper.Set("binaries-path", binDir)
	c := pluginkit.CatalogCoordinate{Namespace: "openssf", ID: "osps-baseline", Version: "v1"}
	yamlPath := pluginkit.CatalogCachePath(binDir, c)
	if err := os.MkdirAll(filepath.Dir(yamlPath), 0o755); err != nil {
		t.Fatal(err)
	}
	content := []byte("metadata:\n  id: osps-baseline\n")
	if err := os.WriteFile(yamlPath, content, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pluginkit.CatalogDigestPath(binDir, c), []byte(pluginkit.CatalogDigestBytes(content)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pluginkit.CatalogPinPath(binDir, c), []byte("keyless:issuer#wf\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	w, err := runVerifyCmd(t, "--catalogs")
	if err != nil {
		t.Fatalf("verify --catalogs: %v\n%s", err, w.String())
	}
	if !strings.Contains(w.String(), "1 checked: 1 verified, 0 failed.") || !w.flushed {
		t.Errorf("unexpected output (flushed=%v):\n%s", w.flushed, w.String())
	}

	if err := os.WriteFile(yamlPath, []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	w, err = runVerifyCmd(t, "--catalogs", "openssf/osps-baseline@v1", "--json")
	if !errors.Is(err, command.ErrVerifyFailed) {
		t.Fatalf("expected ErrVerifyFailed, got %v", err)
	}
	var results []command.CatalogVerifyResult
	if err := json.Unmarshal(w.Bytes(), &results); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, w.String())
	}
	if len(results) != 1 || results[0].Status != command.VerifyStatusModified {
		t.Errorf("unexpected results: %+v", results)
	}
}
