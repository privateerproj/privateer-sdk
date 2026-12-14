package harness

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/command"
	"github.com/privateerproj/privateer-sdk/internal/configload"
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
	for _, err := range []error{
		install.ErrConfigUnreadable,
		errors.Join(errors.New("context"), install.ErrConfigUnreadable),
	} {
		mapped := infoExitError(err)
		if got := ExitCode(mapped); got != BadUsage {
			t.Errorf("exit code for %v = %d, want BadUsage (%d)", err, got, BadUsage)
		}
		if !errors.Is(mapped, install.ErrConfigUnreadable) {
			t.Errorf("mapped error %v lost ErrConfigUnreadable", mapped)
		}
	}
}

func TestInfoCmd_ConfigLoadLifecycle(t *testing.T) {
	newCountingHub := func(t *testing.T) (*httptest.Server, *atomic.Int64) {
		t.Helper()
		var hits atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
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
		return srv, &hits
	}

	setupFixture := func(t *testing.T, work, binDir, hubURL string) []byte {
		t.Helper()
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		t.Setenv("PVTR_CONFIG", "")
		t.Setenv("PVTR_HUB_URL", hubURL)
		t.Setenv("PVTR_BINARIES_PATH", binDir)
		t.Chdir(work)

		manifestJSON := `{"plugins":{"acme/scanner@1.0.0":{"name":"acme/scanner","version":"1.0.0","binaryPath":"acme/scanner/1.0.0/scanner","coordinate":"acme/scanner"}}}`
		if err := os.WriteFile(filepath.Join(binDir, "plugins.json"), []byte(manifestJSON), 0o644); err != nil {
			t.Fatal(err)
		}
		return []byte(manifestJSON)
	}

	modes := []struct {
		name string
		args []string
	}{
		{name: "text", args: []string{"acme/scanner"}},
		{name: "json", args: []string{"acme/scanner", "--json"}},
	}

	assertUnreadableRefusal := func(t *testing.T, args []string, wantPath string, wantCause error, binDir string, beforeManifest []byte, hits *atomic.Int64) {
		t.Helper()
		beforeHits := hits.Load()
		w, err := runInfoCmd(t, args...)
		if err == nil {
			t.Fatalf("expected info %v to fail on unreadable config", args)
		}
		if ExitCode(err) != BadUsage {
			t.Errorf("info %v exit code = %d, want BadUsage (%d) (err=%v)", args, ExitCode(err), BadUsage, err)
		}
		if !errors.Is(err, install.ErrConfigUnreadable) {
			t.Errorf("info %v err = %v, want ErrConfigUnreadable", args, err)
		}
		if wantCause != nil && !errors.Is(err, wantCause) {
			t.Errorf("info %v err = %v, want cause %v", args, err, wantCause)
		}
		if !strings.Contains(err.Error(), wantPath) {
			t.Errorf("info %v err = %q, want config path %s", args, err, wantPath)
		}
		if w.Len() != 0 {
			t.Errorf("info %v produced unexpected output on broken config: %q", args, w.String())
		}
		if hits.Load() != beforeHits {
			t.Errorf("info %v contacted hub (%d requests)", args, hits.Load()-beforeHits)
		}
		afterManifest, err := os.ReadFile(filepath.Join(binDir, "plugins.json"))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(beforeManifest, afterManifest) {
			t.Errorf("info %v modified plugins.json", args)
		}
	}

	t.Run("malformed YAML refuses info with BadUsage and zero hub hits", func(t *testing.T) {
		for _, m := range modes {
			t.Run(m.name, func(t *testing.T) {
				viper.Reset()
				t.Cleanup(viper.Reset)
				t.Cleanup(func() { configload.Record(nil) })
				configload.Record(nil)

				hub, hits := newCountingHub(t)
				work := t.TempDir()
				binDir := t.TempDir()
				// Point PVTR_HUB_URL at the local counting server so any unintended hub call hits it.
				beforeManifest := setupFixture(t, work, binDir, hub.URL)

				cfgPath := filepath.Join(work, "config.yml")
				brokenYAML := fmt.Sprintf("hub-url: %s\nservices:\n  broken: [\n", hub.URL)
				if err := os.WriteFile(cfgPath, []byte(brokenYAML), 0o600); err != nil {
					t.Fatal(err)
				}
				command.ReadConfig()
				if configload.Err() == nil {
					t.Fatal("expected ReadConfig to record YAML parse error")
				}

				assertUnreadableRefusal(t, m.args, cfgPath, configload.Err(), binDir, beforeManifest, hits)
			})
		}
	})

	t.Run("explicit missing --config refuses info with zero hub hits", func(t *testing.T) {
		for _, m := range modes {
			t.Run(m.name, func(t *testing.T) {
				viper.Reset()
				t.Cleanup(viper.Reset)
				t.Cleanup(func() { configload.Record(nil) })
				configload.Record(nil)

				hub, hits := newCountingHub(t)
				work := t.TempDir()
				binDir := t.TempDir()
				beforeManifest := setupFixture(t, work, binDir, hub.URL)

				missingPath := filepath.Join(work, "missing.yml")
				viper.Set("config", missingPath)
				command.ReadConfig()

				assertUnreadableRefusal(t, m.args, missingPath, os.ErrNotExist, binDir, beforeManifest, hits)
			})
		}
	})

	t.Run("discovered non-YAML config.toml refuses info with BadUsage", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(viper.Reset)
		t.Cleanup(func() { configload.Record(nil) })
		configload.Record(nil)

		hub, hits := newCountingHub(t)
		work := t.TempDir()
		binDir := t.TempDir()
		beforeManifest := setupFixture(t, work, binDir, hub.URL)

		// ReadConfig searches for "config" with type forced to YAML, so a
		// discovered config.toml fails deterministically across OSes.
		cfgPath := filepath.Join(work, "config.toml")
		if err := os.WriteFile(cfgPath, []byte("[targets.a]\nplugin = \"acme/scanner\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		command.ReadConfig()
		if configload.Err() == nil {
			t.Fatal("expected ReadConfig to record an error for discovered config.toml")
		}

		assertUnreadableRefusal(t, []string{"acme/scanner"}, cfgPath, configload.Err(), binDir, beforeManifest, hits)
	})

	t.Run("missing default config preserves normal info behavior", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(viper.Reset)
		t.Cleanup(func() { configload.Record(nil) })
		configload.Record(nil)

		hub, hits := newCountingHub(t)
		work := t.TempDir()
		binDir := t.TempDir()
		setupFixture(t, work, binDir, hub.URL)

		command.ReadConfig()
		w, err := runInfoCmd(t, "acme/scanner", "--json")
		if err != nil {
			t.Fatalf("info: %v", err)
		}
		if hits.Load() != 1 || !strings.Contains(w.String(), hub.URL) {
			t.Errorf("expected configured hub report, hits=%d out=%s", hits.Load(), w.String())
		}
	})

	t.Run("valid config with private hub-url uses configured hub", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(viper.Reset)
		t.Cleanup(func() { configload.Record(nil) })
		configload.Record(nil)

		hub, hits := newCountingHub(t)
		work := t.TempDir()
		binDir := t.TempDir()
		setupFixture(t, work, binDir, "")
		t.Setenv("PVTR_BINARIES_PATH", "")

		cfgYAML := fmt.Sprintf("hub-url: %s\nbinaries-path: %s\n", hub.URL, binDir)
		if err := os.WriteFile(filepath.Join(work, "config.yml"), []byte(cfgYAML), 0o600); err != nil {
			t.Fatal(err)
		}
		command.ReadConfig()

		w, err := runInfoCmd(t, "acme/scanner", "--json")
		if err != nil {
			t.Fatalf("info: %v", err)
		}
		var report install.PluginInfo
		if err := json.Unmarshal(w.Bytes(), &report); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		if hits.Load() != 1 || report.Hub != hub.URL || !report.UpdateAvailable {
			t.Errorf("unexpected report (hits=%d): %+v", hits.Load(), report)
		}
	})

	t.Run("subsequent valid ReadConfig clears stale configload error", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(viper.Reset)
		t.Cleanup(func() { configload.Record(nil) })
		configload.Record(nil)

		hub, hits := newCountingHub(t)
		brokenDir := t.TempDir()
		cleanDir := t.TempDir()
		binDir := t.TempDir()
		setupFixture(t, brokenDir, binDir, "")
		t.Setenv("PVTR_BINARIES_PATH", "")

		if err := os.WriteFile(filepath.Join(brokenDir, "config.yml"), []byte("hub-url: "+hub.URL+"\nservices:\n  broken: [\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		command.ReadConfig()
		if _, err := runInfoCmd(t, "acme/scanner"); err == nil || ExitCode(err) != BadUsage {
			t.Fatalf("expected broken info to fail with BadUsage, got %v", err)
		}
		if hits.Load() != 0 {
			t.Fatalf("expected 0 hub hits on broken config, got %d", hits.Load())
		}

		if err := os.WriteFile(filepath.Join(cleanDir, "config.yml"), []byte(fmt.Sprintf("hub-url: %s\nbinaries-path: %s\n", hub.URL, binDir)), 0o600); err != nil {
			t.Fatal(err)
		}
		viper.Reset()
		t.Chdir(cleanDir)
		command.ReadConfig()

		w, err := runInfoCmd(t, "acme/scanner", "--json")
		if err != nil {
			t.Fatalf("expected info after valid ReadConfig to succeed, got %v", err)
		}
		if hits.Load() != 1 || !strings.Contains(w.String(), hub.URL) {
			t.Errorf("expected private hub lookup after recovery, hits=%d out=%s", hits.Load(), w.String())
		}
	})
}
