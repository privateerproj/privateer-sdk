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

// infoBufWriter is a minimal Writer capturing output and recording Flush.
type infoBufWriter struct {
	bytes.Buffer
	flushed bool
}

func (b *infoBufWriter) Flush() error {
	b.flushed = true
	return nil
}

// infoFixture installs acme/scanner@1.0.0 and serves a hub that publishes
// 1.0.0 and 1.1.0 of it.
func infoFixture(t *testing.T) {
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
			"namespace": "acme", "plugin_id": "scanner", "latest_version": "1.1.0",
			"releases": []map[string]any{{"version": "1.1.0", "signed": true}, {"version": "1.0.0", "signed": true}},
		})
	}))
	t.Cleanup(srv.Close)
	viper.Set("hub-url", srv.URL)
}

func runInfoCmd(t *testing.T, args ...string) (*infoBufWriter, error) {
	t.Helper()
	w := &infoBufWriter{}
	cmd := GetInfoCmd(func() Writer { return w })
	cmd.SetArgs(args)
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	return w, cmd.Execute()
}

func TestGetInfoCmd_Shape(t *testing.T) {
	cmd := GetInfoCmd(func() Writer { return &infoBufWriter{} })
	if !strings.HasPrefix(cmd.Use, "info ") {
		t.Errorf("unexpected Use: %q", cmd.Use)
	}
	if cmd.Flags().Lookup("json") == nil {
		t.Error("expected a --json flag")
	}
	if !cmd.SilenceUsage {
		t.Error("expected SilenceUsage")
	}
}

func TestInfoCmd_Text(t *testing.T) {
	infoFixture(t)

	w, err := runInfoCmd(t, "acme/scanner")
	if err != nil {
		t.Fatalf("info: %v", err)
	}
	for _, want := range []string{"Plugin:    acme/scanner", "Installed: 1.0.0", "Update available: pvtr install acme/scanner@1.1.0"} {
		if !strings.Contains(w.String(), want) {
			t.Errorf("expected %q in:\n%s", want, w.String())
		}
	}
	if !w.flushed {
		t.Error("expected the writer to be flushed")
	}
}

func TestInfoCmd_JSON(t *testing.T) {
	infoFixture(t)

	w, err := runInfoCmd(t, "acme/scanner", "--json")
	if err != nil {
		t.Fatalf("info: %v", err)
	}
	var report install.PluginInfo
	if err := json.Unmarshal(w.Bytes(), &report); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, w.String())
	}
	if report.Coordinate != "acme/scanner" || report.LatestVersion != "1.1.0" || !report.UpdateAvailable {
		t.Errorf("unexpected report: %+v", report)
	}
}

func TestInfoCmd_Errors(t *testing.T) {
	infoFixture(t)

	if _, err := runInfoCmd(t); err == nil {
		t.Error("expected an error without a coordinate")
	}
	if _, err := runInfoCmd(t, "a/b", "c/d"); err == nil {
		t.Error("expected an error for two coordinates")
	}
	if _, err := runInfoCmd(t, "acme/missing"); !errors.Is(err, install.ErrNotPublished) {
		t.Errorf("expected ErrNotPublished, got %v", err)
	}
}

func TestInfoCmd_ExitCodes(t *testing.T) {
	infoFixture(t)
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(down.Close)

	cases := []struct {
		name string
		args []string
		hub  string // overrides the fixture hub when set
		code int
	}{
		{"published", []string{"acme/scanner"}, "", TestPass},
		{"not published", []string{"acme/missing"}, "", TestFail},
		{"hub error", []string{"acme/scanner"}, down.URL, InternalError},
		{"malformed coordinate", []string{"scanner"}, "", BadUsage},
		{"version given", []string{"acme/scanner@1.0.0"}, "", BadUsage},
		{"no argument", nil, "", BadUsage},
		{"two arguments", []string{"a/b", "c/d"}, "", BadUsage},
		{"unknown flag", []string{"acme/scanner", "--nope"}, "", BadUsage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hub := viper.GetString("hub-url")
			if tc.hub != "" {
				viper.Set("hub-url", tc.hub)
				t.Cleanup(func() { viper.Set("hub-url", hub) })
			}
			_, err := runInfoCmd(t, tc.args...)
			if got := ExitCode(err); got != tc.code {
				t.Errorf("exit code = %d, want %d (err: %v)", got, tc.code, err)
			}
		})
	}
}

func TestInfoExitError(t *testing.T) {
	if infoExitError(nil) != nil {
		t.Error("expected nil for nil")
	}
	other := errors.New("boom")
	if got := ExitCode(infoExitError(other)); got != InternalError {
		t.Errorf("unexpected error exit code = %d, want %d", got, InternalError)
	}
	if err := infoExitError(other); !errors.Is(err, other) || err.Error() != "boom" {
		t.Errorf("the mapped error must keep the original: %v", err)
	}
}
