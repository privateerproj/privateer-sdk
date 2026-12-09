package harness

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/install"
)

// outdatedBufWriter is a minimal Writer capturing output and recording Flush.
type outdatedBufWriter struct {
	bytes.Buffer
	flushed bool
}

func (b *outdatedBufWriter) Flush() error {
	b.flushed = true
	return nil
}

// outdatedFixture installs acme/scanner@1.0.0 and serves a hub whose latest
// version of it is latest.
func outdatedFixture(t *testing.T, latest string) {
	t.Helper()
	t.Cleanup(viper.Reset)
	binDir := t.TempDir()
	viper.Set("binaries-path", binDir)
	manifest := `{"plugins":{"acme/scanner@1.0.0":{"name":"acme/scanner","version":"1.0.0","binaryPath":"bin","coordinate":"acme/scanner"}}}`
	if err := os.WriteFile(filepath.Join(binDir, "plugins.json"), []byte(manifest), 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/plugins/acme/scanner" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"namespace": "acme", "plugin_id": "scanner", "latest_version": latest,
			"releases": []map[string]any{{"version": latest}, {"version": "1.0.0"}},
		})
	}))
	t.Cleanup(srv.Close)
	viper.Set("hub-url", srv.URL)
}

func runOutdatedCmd(t *testing.T, args ...string) (*outdatedBufWriter, error) {
	t.Helper()
	w := &outdatedBufWriter{}
	cmd := GetOutdatedCmd(func() Writer { return w })
	cmd.SetArgs(args)
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	return w, cmd.Execute()
}

func TestGetOutdatedCmd_Shape(t *testing.T) {
	cmd := GetOutdatedCmd(func() Writer { return &outdatedBufWriter{} })
	if !strings.HasPrefix(cmd.Use, "outdated") {
		t.Errorf("unexpected Use: %q", cmd.Use)
	}
	for _, flag := range []string{"json", "exit-code"} {
		if cmd.Flags().Lookup(flag) == nil {
			t.Errorf("expected --%s flag", flag)
		}
	}
	if !cmd.SilenceUsage {
		t.Error("expected SilenceUsage")
	}
}

func TestOutdatedCmd_ReportsUpdate(t *testing.T) {
	outdatedFixture(t, "1.1.0")

	w, err := runOutdatedCmd(t)
	if err != nil {
		t.Fatalf("outdated: %v", err)
	}
	if !strings.Contains(w.String(), "pvtr install acme/scanner@1.1.0") {
		t.Errorf("expected the update command, got:\n%s", w.String())
	}
	if !w.flushed {
		t.Error("expected the writer to be flushed")
	}
}

func TestOutdatedCmd_ExitCodeAndJSON(t *testing.T) {
	outdatedFixture(t, "1.1.0")

	w, err := runOutdatedCmd(t, "--json", "--exit-code")
	if !errors.Is(err, install.ErrUpdatesAvailable) {
		t.Fatalf("expected ErrUpdatesAvailable, got %v", err)
	}
	var report []install.OutdatedPlugin
	if err := json.Unmarshal(w.Bytes(), &report); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, w.String())
	}
	if len(report) != 1 || report[0].Status != install.StatusUpdateAvailable {
		t.Errorf("unexpected report: %+v", report)
	}
}

func TestOutdatedCmd_NamedPlugin(t *testing.T) {
	outdatedFixture(t, "1.0.0")

	if _, err := runOutdatedCmd(t, "acme/scanner", "--exit-code"); err != nil {
		t.Errorf("expected an up-to-date plugin to pass, got %v", err)
	}
	if _, err := runOutdatedCmd(t, "acme/other"); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Errorf("expected a not-installed error, got %v", err)
	}
}
