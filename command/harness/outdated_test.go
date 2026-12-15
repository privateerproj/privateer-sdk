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
	if !errors.Is(err, install.ErrUpdatesAvailable) || ExitCode(err) != TestFail {
		t.Fatalf("expected ErrUpdatesAvailable with exit code %d, got %v (%d)", TestFail, err, ExitCode(err))
	}
	var report []install.OutdatedPlugin
	if err := json.Unmarshal(w.Bytes(), &report); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, w.String())
	}
	if len(report) != 1 || report[0].Status != install.StatusUpdateAvailable {
		t.Errorf("unexpected report: %+v", report)
	}
}

func TestOutdatedCmd_MixedSourcesPrefersGRCStore(t *testing.T) {
	outdatedFixture(t, "1.2.0")
	manifestJSON := `{"plugins":{` +
		`"acme/scanner@1.0.0":{"name":"acme/scanner","version":"1.0.0","binaryPath":"bin-grc","coordinate":"acme/scanner"},` +
		`"acme/scanner@1.1.0":{"name":"acme/scanner","version":"1.1.0","binaryPath":"bin-gh"}` +
		`}}`
	if err := os.WriteFile(filepath.Join(viper.GetString("binaries-path"), "plugins.json"), []byte(manifestJSON), 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}

	w, err := runOutdatedCmd(t, "--json")
	if err != nil {
		t.Fatalf("outdated --json: %v", err)
	}
	var report []install.OutdatedPlugin
	if err := json.Unmarshal(w.Bytes(), &report); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, w.String())
	}
	if len(report) != 1 || report[0].Installed != "1.0.0" || report[0].Latest != "1.2.0" || report[0].Status != install.StatusUpdateAvailable {
		t.Errorf("unexpected report: %+v", report)
	}
}

func TestOutdatedCmd_NamedPlugin(t *testing.T) {
	outdatedFixture(t, "1.0.0")

	if _, err := runOutdatedCmd(t, "acme/scanner", "--exit-code"); err != nil {
		t.Errorf("expected an up-to-date plugin to pass, got %v", err)
	}
	if _, err := runOutdatedCmd(t, "acme/other"); err == nil || !strings.Contains(err.Error(), "not installed") || ExitCode(err) != BadUsage {
		t.Errorf("expected a not-installed error with exit code %d, got %v (%d)", BadUsage, err, ExitCode(err))
	}
}

func TestOutdatedCmd_ExitCodes(t *testing.T) {
	t.Run("hub lookup failure", func(t *testing.T) {
		outdatedFixture(t, "1.1.0")
		viper.Set("hub-url", "http://127.0.0.1:1") // nothing listens here
		_, err := runOutdatedCmd(t, "--exit-code")
		if !errors.Is(err, install.ErrHubLookup) || ExitCode(err) != InternalError {
			t.Errorf("expected exit code %d for a failed lookup, got %v (%d)", InternalError, err, ExitCode(err))
		}
	})
	t.Run("unreadable manifest", func(t *testing.T) {
		outdatedFixture(t, "1.1.0")
		if err := os.WriteFile(filepath.Join(viper.GetString("binaries-path"), "plugins.json"), []byte("not json"), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
		if _, err := runOutdatedCmd(t); ExitCode(err) != InternalError {
			t.Errorf("expected exit code %d, got %v (%d)", InternalError, err, ExitCode(err))
		}
	})
	t.Run("unknown flag", func(t *testing.T) {
		outdatedFixture(t, "1.1.0")
		if _, err := runOutdatedCmd(t, "--nope"); ExitCode(err) != BadUsage {
			t.Errorf("expected exit code %d, got %v (%d)", BadUsage, err, ExitCode(err))
		}
	})
	t.Run("up to date", func(t *testing.T) {
		outdatedFixture(t, "1.0.0")
		if _, err := runOutdatedCmd(t, "--exit-code"); ExitCode(err) != TestPass {
			t.Errorf("expected exit code 0, got %v (%d)", err, ExitCode(err))
		}
	})
}

func TestExitCode(t *testing.T) {
	if got := ExitCode(nil); got != 0 {
		t.Errorf("ExitCode(nil) = %d", got)
	}
	if got := ExitCode(errors.New("plain")); got != 1 {
		t.Errorf("a plain error should exit 1, got %d", got)
	}
	wrapped := fmt.Errorf("context: %w", &ExitCodeError{Code: BadUsage, Err: errors.New("bad")})
	if got := ExitCode(wrapped); got != BadUsage {
		t.Errorf("a wrapped ExitCodeError should keep its code, got %d", got)
	}
	if wrapped.Error() != "context: bad" {
		t.Errorf("unexpected message %q", wrapped.Error())
	}
}

func TestOutdatedExitError(t *testing.T) {
	if outdatedExitError(nil) != nil {
		t.Error("expected nil for nil")
	}
	for _, tt := range []struct {
		err  error
		want int
	}{
		{install.ErrHubLookup, InternalError},
		{install.ErrNotInstalled, BadUsage},
		{install.ErrUpdatesAvailable, TestFail},
		{install.ErrConfigUnreadable, BadUsage},
		{errors.Join(errors.New("context"), install.ErrConfigUnreadable), BadUsage},
		{errors.New("loading plugin manifest: bad"), InternalError},
	} {
		if got := ExitCode(outdatedExitError(tt.err)); got != tt.want {
			t.Errorf("exit code for %v = %d, want %d", tt.err, got, tt.want)
		}
	}
}

func TestOutdatedCmd_ConfigLoadLifecycle(t *testing.T) {
	newCountingHub := func(t *testing.T, latest string) (*httptest.Server, *atomic.Int64) {
		t.Helper()
		var hits atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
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
		{name: "normal", args: nil},
		{name: "json", args: []string{"--json"}},
		{name: "exit-code", args: []string{"--exit-code"}},
		{name: "json and exit-code", args: []string{"--json", "--exit-code"}},
	}

	assertUnreadableRefusal := func(t *testing.T, args []string, wantPath string, wantCause error, binDir string, beforeManifest []byte, hits *atomic.Int64) {
		t.Helper()
		beforeHits := hits.Load()
		w, err := runOutdatedCmd(t, args...)
		if err == nil {
			t.Fatalf("expected outdated %v to fail on unreadable config", args)
		}
		if ExitCode(err) != BadUsage {
			t.Errorf("outdated %v exit code = %d, want BadUsage (%d) (err=%v)", args, ExitCode(err), BadUsage, err)
		}
		if !errors.Is(err, install.ErrConfigUnreadable) {
			t.Errorf("outdated %v err = %v, want ErrConfigUnreadable", args, err)
		}
		if wantCause != nil && !errors.Is(err, wantCause) {
			t.Errorf("outdated %v err = %v, want cause %v", args, err, wantCause)
		}
		if !strings.Contains(err.Error(), wantPath) {
			t.Errorf("outdated %v err = %q, want config path %s", args, err, wantPath)
		}
		if w.Len() != 0 {
			t.Errorf("outdated %v produced unexpected output on broken config: %q", args, w.String())
		}
		if hits.Load() != beforeHits {
			t.Errorf("outdated %v contacted hub (%d requests)", args, hits.Load()-beforeHits)
		}
		afterManifest, err := os.ReadFile(filepath.Join(binDir, "plugins.json"))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(beforeManifest, afterManifest) {
			t.Errorf("outdated %v modified plugins.json", args)
		}
	}

	t.Run("malformed YAML refuses all modes with BadUsage and zero hub hits", func(t *testing.T) {
		for _, m := range modes {
			t.Run(m.name, func(t *testing.T) {
				viper.Reset()
				t.Cleanup(viper.Reset)
				t.Cleanup(func() { configload.Record(nil) })
				configload.Record(nil)

				hub, hits := newCountingHub(t, "1.2.0")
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

	t.Run("explicit missing --config refuses all modes with zero hub hits", func(t *testing.T) {
		for _, m := range modes {
			t.Run(m.name, func(t *testing.T) {
				viper.Reset()
				t.Cleanup(viper.Reset)
				t.Cleanup(func() { configload.Record(nil) })
				configload.Record(nil)

				hub, hits := newCountingHub(t, "1.2.0")
				work := t.TempDir()
				binDir := t.TempDir()
				beforeManifest := setupFixture(t, work, binDir, hub.URL)

				missingPath := filepath.Join(work, "does-not-exist.yml")
				viper.Set("config", missingPath)
				command.ReadConfig()

				assertUnreadableRefusal(t, m.args, missingPath, os.ErrNotExist, binDir, beforeManifest, hits)
			})
		}
	})

	t.Run("discovered non-YAML config.toml refuses outdated with BadUsage", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(viper.Reset)
		t.Cleanup(func() { configload.Record(nil) })
		configload.Record(nil)

		hub, hits := newCountingHub(t, "1.2.0")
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

		assertUnreadableRefusal(t, []string{"--json"}, cfgPath, configload.Err(), binDir, beforeManifest, hits)
	})

	t.Run("missing default config preserves normal and json outdated behavior", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(viper.Reset)
		t.Cleanup(func() { configload.Record(nil) })
		configload.Record(nil)

		hub, hits := newCountingHub(t, "1.2.0")
		work := t.TempDir()
		binDir := t.TempDir()
		setupFixture(t, work, binDir, hub.URL)

		command.ReadConfig()
		if err := configload.Err(); err != nil {
			t.Fatalf("expected missing default config to record nil, got %v", err)
		}

		w, err := runOutdatedCmd(t, "--json", "--exit-code")
		if !errors.Is(err, install.ErrUpdatesAvailable) || ExitCode(err) != TestFail {
			t.Fatalf("got %v (exit %d), want ErrUpdatesAvailable (TestFail)", err, ExitCode(err))
		}
		if hits.Load() == 0 || !strings.Contains(w.String(), `"update-available"`) {
			t.Errorf("expected hub check and update report, hits=%d out=%s", hits.Load(), w.String())
		}
	})

	t.Run("valid config with private hub-url uses configured hub", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(viper.Reset)
		t.Cleanup(func() { configload.Record(nil) })
		configload.Record(nil)

		hub, hits := newCountingHub(t, "1.2.0")
		work := t.TempDir()
		binDir := t.TempDir()
		setupFixture(t, work, binDir, "")
		t.Setenv("PVTR_BINARIES_PATH", "")

		cfgYAML := fmt.Sprintf("hub-url: %s\nbinaries-path: %s\n", hub.URL, binDir)
		if err := os.WriteFile(filepath.Join(work, "config.yml"), []byte(cfgYAML), 0o600); err != nil {
			t.Fatal(err)
		}
		command.ReadConfig()

		w, err := runOutdatedCmd(t, "--json", "--exit-code")
		if !errors.Is(err, install.ErrUpdatesAvailable) || ExitCode(err) != TestFail {
			t.Fatalf("got %v (exit %d), want ErrUpdatesAvailable (TestFail)", err, ExitCode(err))
		}
		if hits.Load() != 1 || !strings.Contains(w.String(), `"1.2.0"`) {
			t.Errorf("expected private hub lookup, hits=%d out=%s", hits.Load(), w.String())
		}
	})

	t.Run("subsequent valid ReadConfig clears stale configload error", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(viper.Reset)
		t.Cleanup(func() { configload.Record(nil) })
		configload.Record(nil)

		hub, hits := newCountingHub(t, "1.2.0")
		brokenDir := t.TempDir()
		cleanDir := t.TempDir()
		binDir := t.TempDir()
		setupFixture(t, brokenDir, binDir, "")
		t.Setenv("PVTR_BINARIES_PATH", "")

		if err := os.WriteFile(filepath.Join(brokenDir, "config.yml"), []byte("hub-url: "+hub.URL+"\nservices:\n  broken: [\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		command.ReadConfig()
		if _, err := runOutdatedCmd(t); err == nil || ExitCode(err) != BadUsage {
			t.Fatalf("expected broken outdated to fail with BadUsage, got %v", err)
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
		if err := configload.Err(); err != nil {
			t.Fatalf("expected valid ReadConfig to clear stale error, got %v", err)
		}

		w, err := runOutdatedCmd(t, "--json")
		if err != nil {
			t.Fatalf("expected outdated after valid ReadConfig to succeed, got %v", err)
		}
		if hits.Load() != 1 || !strings.Contains(w.String(), `"update-available"`) {
			t.Errorf("expected hub check after recovery, hits=%d out=%s", hits.Load(), w.String())
		}
	})
}
