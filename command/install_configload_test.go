package command

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"text/tabwriter"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/internal/configload"
	"github.com/privateerproj/privateer-sdk/internal/install"
)

func TestInstallCmd_ConfigLoadLifecycle(t *testing.T) {
	brokenYAML := "require-signed-plugins: true\nservices:\n  broken: [\n"
	validSignedYAML := "require-signed-plugins: true\nservices: {}\n"
	validUnsignedYAML := "require-signed-plugins: false\nservices: {}\n"

	setupEnv := func(t *testing.T, work, binDir, hubURL string) {
		t.Helper()
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		t.Setenv("PVTR_CONFIG", "")
		t.Setenv("PVTR_HUB_URL", hubURL)
		t.Setenv("PVTR_BINARIES_PATH", binDir)
		t.Chdir(work)
	}

	makePluginBin := func(t *testing.T) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "my-unsigned-plugin")
		if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}

	runInstall := func(t *testing.T, args ...string) (string, error) {
		t.Helper()
		var out bytes.Buffer
		cmd := GetInstallCmd(func() Writer { //nolint:staticcheck // the legacy command is the one under test
			return tabwriter.NewWriter(&out, 0, 0, 1, ' ', 0)
		})
		cmd.SetArgs(args)
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		err := cmd.ExecuteContext(context.Background())
		return out.String(), err
	}

	assertUnreadableRefusal := func(t *testing.T, label string, err error, wantPath string, wantCause error) {
		t.Helper()
		if err == nil {
			t.Fatalf("expected %s to refuse on broken config", label)
		}
		var coded *ExitCodeError
		if !errors.As(err, &coded) || coded.Code != BadUsage || ExitCode(err) != BadUsage {
			t.Errorf("%s error = %v (exit %d), want BadUsage (%d)", label, err, ExitCode(err), BadUsage)
		}
		if !errors.Is(err, install.ErrConfigUnreadable) {
			t.Errorf("%s error = %v, want it to match ErrConfigUnreadable", label, err)
		}
		if !errors.Is(err, wantCause) {
			t.Errorf("%s error = %v, want it to match %v", label, err, wantCause)
		}
		if !strings.Contains(err.Error(), wantPath) {
			t.Errorf("%s error = %q, want it to name %s", label, err, wantPath)
		}
	}

	newHub := func(t *testing.T) (*httptest.Server, *atomic.Int64) {
		t.Helper()
		var hits atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			http.NotFound(w, nil)
		}))
		t.Cleanup(srv.Close)
		return srv, &hits
	}

	t.Run("malformed YAML refuses local, from-config, and grc.store installs with BadUsage", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(viper.Reset)
		t.Cleanup(func() { configload.Record(nil) })
		configload.Record(nil)

		hub, hits := newHub(t)
		work := t.TempDir()
		binDir := t.TempDir()
		setupEnv(t, work, binDir, hub.URL)

		cfgPath := filepath.Join(work, "config.yml")
		if err := os.WriteFile(cfgPath, []byte(brokenYAML), 0o600); err != nil {
			t.Fatal(err)
		}
		ReadConfig()

		loadErr := configload.Err()
		if loadErr == nil {
			t.Fatal("expected ReadConfig to record a YAML parse error")
		}
		if config.RequireSignedPlugins() {
			t.Fatal("expected RequireSignedPlugins() to be false after failed parse")
		}

		localOut, localErr := runInstall(t, "--local", makePluginBin(t))
		assertUnreadableRefusal(t, "--local", localErr, cfgPath, loadErr)
		if strings.Contains(localOut, "Installed local plugin") {
			t.Errorf("unexpected --local output: %q", localOut)
		}
		if _, err := os.Stat(filepath.Join(binDir, "local", "my-unsigned-plugin")); !os.IsNotExist(err) {
			t.Errorf("unsigned plugin was installed despite broken config (stat err: %v)", err)
		}

		fromConfigOut, fromConfigErr := runInstall(t, "--from-config")
		assertUnreadableRefusal(t, "--from-config", fromConfigErr, cfgPath, loadErr)
		if fromConfigOut != "" {
			t.Errorf("unexpected --from-config output: %q", fromConfigOut)
		}

		storeOut, storeErr := runInstall(t, "acme/scanner")
		assertUnreadableRefusal(t, "coordinate install", storeErr, cfgPath, loadErr)
		if hits.Load() != 0 {
			t.Errorf("hub hits = %d, want 0", hits.Load())
		}
		if storeOut != "" {
			t.Errorf("unexpected store output: %q", storeOut)
		}
		if _, err := os.Stat(filepath.Join(binDir, "plugins.json")); !os.IsNotExist(err) {
			t.Errorf("plugins.json should not be created when config failed to load (stat err: %v)", err)
		}
	})

	t.Run("explicit missing --config refuses local, from-config, and grc.store installs with BadUsage", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(viper.Reset)
		t.Cleanup(func() { configload.Record(nil) })
		configload.Record(nil)

		hub, hits := newHub(t)
		work := t.TempDir()
		binDir := t.TempDir()
		setupEnv(t, work, binDir, hub.URL)

		missingPath := filepath.Join(work, "missing.yml")
		viper.Set("config", missingPath)
		ReadConfig()

		loadErr := configload.Err()
		if loadErr == nil {
			t.Fatal("expected ReadConfig to record a missing explicit config error")
		}

		_, localErr := runInstall(t, "--local", makePluginBin(t))
		assertUnreadableRefusal(t, "--local", localErr, missingPath, loadErr)

		_, fromConfigErr := runInstall(t, "--from-config")
		assertUnreadableRefusal(t, "--from-config", fromConfigErr, missingPath, loadErr)

		_, storeErr := runInstall(t, "acme/scanner")
		assertUnreadableRefusal(t, "coordinate install", storeErr, missingPath, loadErr)
		if hits.Load() != 0 {
			t.Errorf("hub hits = %d, want 0", hits.Load())
		}
	})

	t.Run("no config supplied refuses from-config and preserves local install and grc.store resolution", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(viper.Reset)
		t.Cleanup(func() { configload.Record(nil) })
		configload.Record(nil)

		hub, hits := newHub(t)
		work := t.TempDir()
		binDir := t.TempDir()
		setupEnv(t, work, binDir, hub.URL)
		ReadConfig()

		_, fromErr := runInstall(t, "--from-config")
		if fromErr == nil {
			t.Fatal("--from-config error = nil, want ErrConfigUnreadable")
		}
		if !errors.Is(fromErr, install.ErrConfigUnreadable) {
			t.Errorf("--from-config error = %v, want ErrConfigUnreadable", fromErr)
		}
		if ExitCode(fromErr) != BadUsage {
			t.Errorf("--from-config exit code = %d, want BadUsage (%d)", ExitCode(fromErr), BadUsage)
		}

		localOut, localErr := runInstall(t, "--local", makePluginBin(t))
		if localErr != nil {
			t.Fatalf("--local error = %v, want nil", localErr)
		}
		if !strings.Contains(localOut, "Installed local plugin my-unsigned-plugin") {
			t.Errorf("unexpected --local output: %q", localOut)
		}

		_, storeErr := runInstall(t, "acme/scanner")
		if storeErr == nil || !strings.Contains(storeErr.Error(), "not found") {
			t.Errorf("store error = %v, want hub resolution error", storeErr)
		}
		if hits.Load() == 0 {
			t.Error("expected coordinate install to contact hub when no config is supplied")
		}
	})

	t.Run("valid config enforces require-signed-plugins=true and allows false", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			content    string
			wantSigned bool
		}{
			{name: "signing required", content: validSignedYAML, wantSigned: true},
			{name: "signing disabled", content: validUnsignedYAML, wantSigned: false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				viper.Reset()
				t.Cleanup(viper.Reset)
				t.Cleanup(func() { configload.Record(nil) })
				configload.Record(nil)

				hub, hits := newHub(t)
				work := t.TempDir()
				binDir := t.TempDir()
				setupEnv(t, work, binDir, hub.URL)

				if err := os.WriteFile(filepath.Join(work, "config.yml"), []byte(tc.content), 0o600); err != nil {
					t.Fatal(err)
				}
				ReadConfig()

				_, localErr := runInstall(t, "--local", makePluginBin(t))
				if tc.wantSigned {
					if !errors.Is(localErr, install.ErrUnsignedLocalInstall) {
						t.Errorf("--local error = %v, want ErrUnsignedLocalInstall", localErr)
					}
				} else if localErr != nil {
					t.Errorf("--local error = %v, want nil", localErr)
				}

				_, storeErr := runInstall(t, "acme/scanner")
				if storeErr == nil || !strings.Contains(storeErr.Error(), "not found") {
					t.Errorf("store error = %v, want hub resolution error", storeErr)
				}
				if hits.Load() == 0 {
					t.Error("expected coordinate install to contact hub on valid config")
				}
			})
		}
	})

	t.Run("subsequent ReadConfig clears recorded load error without stale leakage", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(viper.Reset)
		t.Cleanup(func() { configload.Record(nil) })
		configload.Record(nil)

		hub, hits := newHub(t)
		brokenDir := t.TempDir()
		cleanDir := t.TempDir()
		binDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(brokenDir, "config.yml"), []byte(brokenYAML), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cleanDir, "config.yml"), []byte(validUnsignedYAML), 0o600); err != nil {
			t.Fatal(err)
		}

		setupEnv(t, brokenDir, binDir, hub.URL)
		ReadConfig()
		if _, err := runInstall(t, "--local", makePluginBin(t)); err == nil {
			t.Fatal("expected first install on broken config to refuse")
		}

		// Reset viper as a fresh command invocation would, then ReadConfig on a valid file.
		viper.Reset()
		setupEnv(t, cleanDir, binDir, hub.URL)
		ReadConfig()

		if err := configload.Err(); err != nil {
			t.Fatalf("expected subsequent valid ReadConfig to clear configload.Err(), got %v", err)
		}
		if _, err := runInstall(t, "--local", makePluginBin(t)); err != nil {
			t.Fatalf("subsequent valid --local error = %v, want nil", err)
		}
		_, storeErr := runInstall(t, "acme/scanner")
		if storeErr == nil || !strings.Contains(storeErr.Error(), "not found") || hits.Load() == 0 {
			t.Errorf("subsequent valid store install err=%v hits=%d, want hub lookup", storeErr, hits.Load())
		}
	})
}
