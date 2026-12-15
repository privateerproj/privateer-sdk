package harness

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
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

func runUpdateCmd(t *testing.T, args ...string) (*outdatedBufWriter, error) {
	t.Helper()
	w := &outdatedBufWriter{}
	cmd := GetUpdateCmd(func() Writer { return w })
	cmd.SetArgs(args)
	cmd.SetOut(&strings.Builder{})
	cmd.SetErr(&strings.Builder{})
	return w, cmd.Execute()
}

func TestGetUpdateCmd_Shape(t *testing.T) {
	cmd := GetUpdateCmd(func() Writer { return &outdatedBufWriter{} })
	if !strings.HasPrefix(cmd.Use, "update") || cmd.RunE == nil || !cmd.SilenceUsage {
		t.Errorf("unexpected command: Use=%q RunE=%v SilenceUsage=%v", cmd.Use, cmd.RunE != nil, cmd.SilenceUsage)
	}
	for _, flag := range []string{"dry-run", "prune", "json"} {
		if f := cmd.Flags().Lookup(flag); f == nil || f.DefValue != "false" {
			t.Errorf("expected a --%s flag defaulting to false, got %v", flag, f)
		}
	}
	for _, want := range []string{"pvtr outdated", "signer identity", "--prune", "Exit status"} {
		if !strings.Contains(cmd.Long, want) {
			t.Errorf("expected %q in the help text", want)
		}
	}
}

func TestUpdateCmd_DryRun(t *testing.T) {
	outdatedFixture(t, "1.2.0")
	w, err := runUpdateCmd(t, "--dry-run", "--prune")
	if err != nil {
		t.Fatalf("update --dry-run: %v", err)
	}
	if !w.flushed {
		t.Error("expected the writer to be flushed")
	}
	for _, want := range []string{
		"Would update acme/scanner 1.0.0 -> 1.2.0",
		"  Would prune acme/scanner 1.0.0",
		"1 to update, 1 old version to prune (dry run, nothing changed).",
	} {
		if !strings.Contains(w.String(), want) {
			t.Errorf("expected %q in:\n%s", want, w.String())
		}
	}
}

func TestUpdateCmd_MixedSourcesDryRunPrefersGRCStore(t *testing.T) {
	outdatedFixture(t, "1.2.0")
	manifestJSON := `{"plugins":{` +
		`"acme/scanner@1.0.0":{"name":"acme/scanner","version":"1.0.0","binaryPath":"bin-grc","coordinate":"acme/scanner"},` +
		`"acme/scanner@1.1.0":{"name":"acme/scanner","version":"1.1.0","binaryPath":"bin-gh"}` +
		`}}`
	if err := os.WriteFile(filepath.Join(viper.GetString("binaries-path"), "plugins.json"), []byte(manifestJSON), 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}

	w, err := runUpdateCmd(t, "--dry-run", "--prune")
	if err != nil {
		t.Fatalf("update --dry-run: %v", err)
	}
	for _, want := range []string{
		"Would update acme/scanner 1.0.0 -> 1.2.0",
		"  Would prune acme/scanner 1.0.0",
	} {
		if !strings.Contains(w.String(), want) {
			t.Errorf("expected %q in:\n%s", want, w.String())
		}
	}
	if strings.Contains(w.String(), "1.1.0") {
		t.Errorf("unexpected mention of GitHub Releases version 1.1.0:\n%s", w.String())
	}
}

func TestUpdateCmd_MixedSourcesDryRunNotesRetainedDefault(t *testing.T) {
	outdatedFixture(t, "1.2.0")
	manifestJSON := `{"plugins":{` +
		`"acme/scanner@1.0.0":{"name":"acme/scanner","version":"1.0.0","binaryPath":"bin-grc","coordinate":"acme/scanner"},` +
		`"acme/scanner@1.5.0":{"name":"acme/scanner","version":"1.5.0","binaryPath":"bin-gh"}` +
		`}}`
	manifestPath := filepath.Join(viper.GetString("binaries-path"), "plugins.json")
	if err := os.WriteFile(manifestPath, []byte(manifestJSON), 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}

	w, err := runUpdateCmd(t, "--dry-run", "--prune")
	if err != nil {
		t.Fatalf("update --dry-run: %v", err)
	}
	for _, want := range []string{
		"Would update acme/scanner 1.0.0 -> 1.2.0",
		"  Would prune acme/scanner 1.0.0",
		"  Note: version 1.5.0 from another installation source (not from grc.store) would remain installed and continue to be selected by unversioned pvtr run",
	} {
		if !strings.Contains(w.String(), want) {
			t.Errorf("expected %q in:\n%s", want, w.String())
		}
	}

	w, err = runUpdateCmd(t, "--dry-run", "--json")
	if err != nil {
		t.Fatalf("update --dry-run --json: %v", err)
	}
	var results []install.UpdateResult
	if err := json.Unmarshal(w.Bytes(), &results); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, w.String())
	}
	if len(results) != 1 || results[0].RetainedDefault == nil || results[0].RetainedDefault.Version != "1.5.0" {
		t.Errorf("unexpected JSON retainedDefault: %+v", results)
	}
}

func TestUpdateCmd_JSON(t *testing.T) {
	outdatedFixture(t, "1.0.0")
	w, err := runUpdateCmd(t, "--json")
	if err != nil {
		t.Fatalf("update --json: %v", err)
	}
	var results []install.UpdateResult
	if err := json.Unmarshal(w.Bytes(), &results); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, w.String())
	}
	if len(results) != 1 || results[0].Status != install.UpdateStatusUpToDate {
		t.Errorf("unexpected results %+v", results)
	}
}

type updateOutputWriter struct {
	queryOutputWriter
	failAt int
	writes int
}

func (w *updateOutputWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writes < w.failAt {
		return len(p), nil
	}
	return w.queryOutputWriter.Write(p)
}

func TestUpdateCmd_OutputErrors(t *testing.T) {
	writeErr := errors.New("cannot write update report")
	flushErr := errors.New("cannot flush update report")
	for _, tc := range []struct {
		name      string
		args      []string
		latest    string
		writeErr  error
		failAt    int
		flushErr  error
		updateErr error
		message   string
		code      int
	}{
		{name: "plugin line", latest: "1.0.0", writeErr: writeErr, message: "writing update report", code: InternalError},
		{name: "summary line", latest: "1.0.0", writeErr: writeErr, failAt: 2, message: "writing update report", code: InternalError},
		{name: "JSON", args: []string{"--json"}, latest: "1.0.0", writeErr: writeErr, message: "writing JSON", code: InternalError},
		{name: "flush text", latest: "1.0.0", flushErr: flushErr, message: "flushing update output", code: InternalError},
		{name: "flush JSON", args: []string{"--json"}, latest: "1.0.0", flushErr: flushErr, message: "flushing update output", code: InternalError},
		{name: "failed install and text write", latest: "1.2.0", writeErr: writeErr, updateErr: install.ErrUpdateFailed, code: InternalError},
		{name: "failed install and JSON write", args: []string{"--json"}, latest: "1.2.0", writeErr: writeErr, updateErr: install.ErrUpdateFailed, code: InternalError},
		{name: "failed install and flush", latest: "1.2.0", flushErr: flushErr, updateErr: install.ErrUpdateFailed, code: InternalError},
		{name: "invalid plugin and flush", args: []string{"acme/missing"}, latest: "1.0.0", flushErr: flushErr, updateErr: install.ErrNotInstalled, code: BadUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			outdatedFixture(t, tc.latest)
			w := &updateOutputWriter{
				queryOutputWriter: queryOutputWriter{writeErr: tc.writeErr, flushErr: tc.flushErr},
				failAt:            tc.failAt,
			}
			cmd := GetUpdateCmd(func() Writer { return w })
			cmd.SetArgs(append([]string{}, tc.args...))
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			err := cmd.Execute()
			if ExitCode(err) != tc.code {
				t.Errorf("exit = %d, want %d, error = %v", ExitCode(err), tc.code, err)
			}
			for _, cause := range []error{tc.writeErr, tc.flushErr, tc.updateErr} {
				if cause != nil && !errors.Is(err, cause) {
					t.Errorf("error = %v, want cause %v", err, cause)
				}
			}
			if tc.message != "" && (err == nil || !strings.Contains(err.Error(), tc.message)) {
				t.Errorf("error = %v, want message %q", err, tc.message)
			}
			if w.flushes != 1 {
				t.Errorf("flushed %d times, want 1", w.flushes)
			}
		})
	}
}

func TestUpdateCmd_ExitCodes(t *testing.T) {
	outdatedFixture(t, "1.2.0")

	// The test hub serves no OCI registry, so the real install fails.
	_, err := runUpdateCmd(t)
	if !errors.Is(err, install.ErrUpdateFailed) || ExitCode(err) != InternalError {
		t.Errorf("failed install: got %v (exit %d), want ErrUpdateFailed with InternalError", err, ExitCode(err))
	}

	_, err = runUpdateCmd(t, "acme/missing")
	if !errors.Is(err, install.ErrNotInstalled) || ExitCode(err) != BadUsage {
		t.Errorf("unknown plugin: got %v (exit %d), want ErrNotInstalled with BadUsage", err, ExitCode(err))
	}

	_, err = runUpdateCmd(t, "--no-such-flag")
	if ExitCode(err) != BadUsage {
		t.Errorf("bad flag: got %v (exit %d), want BadUsage", err, ExitCode(err))
	}

	outdatedFixture(t, "1.0.0")
	if _, err := runUpdateCmd(t); err != nil || ExitCode(err) != 0 {
		t.Errorf("nothing to update: got %v (exit %d), want 0", err, ExitCode(err))
	}
}

func TestUpdateExitError(t *testing.T) {
	if updateExitError(nil) != nil {
		t.Error("expected nil for nil")
	}
	for _, tt := range []struct {
		err  error
		want int
	}{
		{install.ErrUpdateFailed, InternalError},
		{install.ErrNotInstalled, BadUsage},
		{install.ErrConfigUnreadable, BadUsage},
		{errors.Join(errors.New("context"), install.ErrConfigUnreadable), BadUsage},
		{errors.New("loading plugin manifest: bad"), InternalError},
	} {
		if got := ExitCode(updateExitError(tt.err)); got != tt.want {
			t.Errorf("exit code for %v = %d, want %d", tt.err, got, tt.want)
		}
	}
}

func TestUpdateCmd_ConfigLoadLifecycle(t *testing.T) {
	const (
		brokenYAML        = "require-signed-plugins: true\nservices:\n  broken: [\n"
		validSignedYAML   = "require-signed-plugins: true\nservices: {}\n"
		validUnsignedYAML = "require-signed-plugins: false\nservices: {}\n"
	)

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

	setupFixture := func(t *testing.T, work, binDir, hubURL string) ([]byte, string) {
		t.Helper()
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		t.Setenv("PVTR_CONFIG", "")
		t.Setenv("PVTR_HUB_URL", hubURL)
		t.Setenv("PVTR_BINARIES_PATH", binDir)
		t.Chdir(work)

		binPath := filepath.Join(binDir, "acme", "scanner", "1.0.0", "scanner")
		if err := os.MkdirAll(filepath.Dir(binPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(binPath, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		manifestJSON := `{"plugins":{"acme/scanner@1.0.0":{"name":"acme/scanner","version":"1.0.0","binaryPath":"acme/scanner/1.0.0/scanner","coordinate":"acme/scanner"}}}`
		manifestPath := filepath.Join(binDir, "plugins.json")
		if err := os.WriteFile(manifestPath, []byte(manifestJSON), 0o644); err != nil {
			t.Fatal(err)
		}
		return []byte(manifestJSON), binPath
	}

	modes := []struct {
		name string
		args []string
	}{
		{name: "normal", args: nil},
		{name: "dry-run", args: []string{"--dry-run"}},
		{name: "prune", args: []string{"--prune"}},
		{name: "dry-run and prune", args: []string{"--dry-run", "--prune"}},
	}

	assertUnreadableRefusal := func(t *testing.T, args []string, wantPath string, wantCause error, binDir, binPath string, beforeManifest []byte, hits *atomic.Int64) {
		t.Helper()
		beforeHits := hits.Load()
		w, err := runUpdateCmd(t, args...)
		if err == nil {
			t.Fatalf("expected update %v to fail on unreadable config", args)
		}
		if ExitCode(err) != BadUsage {
			t.Errorf("update %v exit code = %d, want BadUsage (%d) (err=%v)", args, ExitCode(err), BadUsage, err)
		}
		if !errors.Is(err, install.ErrConfigUnreadable) {
			t.Errorf("update %v err = %v, want ErrConfigUnreadable", args, err)
		}
		if !errors.Is(err, wantCause) {
			t.Errorf("update %v err = %v, want cause %v", args, err, wantCause)
		}
		if !strings.Contains(err.Error(), wantPath) {
			t.Errorf("update %v err = %q, want config path %s", args, err, wantPath)
		}
		if strings.Contains(err.Error(), "run without --prune") {
			t.Errorf("update %v err still contains stale prune advice: %q", args, err)
		}
		if strings.Contains(w.String(), "Would update") || w.Len() != 0 {
			t.Errorf("update %v produced unexpected output on broken config: %q", args, w.String())
		}
		if hits.Load() != beforeHits {
			t.Errorf("update %v contacted hub (%d requests)", args, hits.Load()-beforeHits)
		}
		afterManifest, err := os.ReadFile(filepath.Join(binDir, "plugins.json"))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(beforeManifest, afterManifest) {
			t.Errorf("update %v modified plugins.json", args)
		}
		if _, err := os.Stat(binPath); err != nil {
			t.Errorf("update %v removed/altered installed binary: %v", args, err)
		}
	}

	t.Run("malformed YAML refuses all four update modes with BadUsage and zero side effects", func(t *testing.T) {
		for _, m := range modes {
			t.Run(m.name, func(t *testing.T) {
				viper.Reset()
				t.Cleanup(viper.Reset)
				t.Cleanup(func() { configload.Record(nil) })
				configload.Record(nil)

				hub, hits := newCountingHub(t, "1.2.0")
				work := t.TempDir()
				binDir := t.TempDir()
				beforeManifest, binPath := setupFixture(t, work, binDir, hub.URL)

				cfgPath := filepath.Join(work, "config.yml")
				if err := os.WriteFile(cfgPath, []byte(brokenYAML), 0o600); err != nil {
					t.Fatal(err)
				}
				command.ReadConfig()
				loadErr := configload.Err()
				if loadErr == nil {
					t.Fatal("expected ReadConfig to record YAML parse error")
				}

				assertUnreadableRefusal(t, m.args, cfgPath, loadErr, binDir, binPath, beforeManifest, hits)
			})
		}
	})

	t.Run("explicit missing --config refuses all four update modes with BadUsage and zero side effects", func(t *testing.T) {
		for _, m := range modes {
			t.Run(m.name, func(t *testing.T) {
				viper.Reset()
				t.Cleanup(viper.Reset)
				t.Cleanup(func() { configload.Record(nil) })
				configload.Record(nil)

				hub, hits := newCountingHub(t, "1.2.0")
				work := t.TempDir()
				binDir := t.TempDir()
				beforeManifest, binPath := setupFixture(t, work, binDir, hub.URL)

				missingPath := filepath.Join(work, "missing.yml")
				viper.Set("config", missingPath)
				command.ReadConfig()
				loadErr := configload.Err()
				if loadErr == nil {
					t.Fatal("expected ReadConfig to record missing explicit config error")
				}

				assertUnreadableRefusal(t, m.args, missingPath, loadErr, binDir, binPath, beforeManifest, hits)
			})
		}
	})

	t.Run("missing default config preserves normal, dry-run, and prune update behavior", func(t *testing.T) {
		for _, m := range modes {
			t.Run(m.name, func(t *testing.T) {
				viper.Reset()
				t.Cleanup(viper.Reset)
				t.Cleanup(func() { configload.Record(nil) })
				configload.Record(nil)

				// Serve latest=1.0.0 so all four modes reach the hub and complete cleanly offline.
				hub, hits := newCountingHub(t, "1.0.0")
				work := t.TempDir()
				binDir := t.TempDir()
				_, _ = setupFixture(t, work, binDir, hub.URL)
				command.ReadConfig()

				w, err := runUpdateCmd(t, m.args...)
				if err != nil {
					t.Fatalf("update %v without default config failed: %v\n%s", m.args, err, w.String())
				}
				if hits.Load() == 0 {
					t.Errorf("update %v did not contact hub", m.args)
				}
				if !strings.Contains(w.String(), "acme/scanner 1.0.0 is up to date") {
					t.Errorf("unexpected output for update %v:\n%s", m.args, w.String())
				}
			})
		}
	})

	t.Run("valid configurations with signing enabled and disabled preserve update behavior", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			content string
		}{
			{name: "signing required", content: validSignedYAML},
			{name: "signing disabled", content: validUnsignedYAML},
		} {
			t.Run(tc.name, func(t *testing.T) {
				viper.Reset()
				t.Cleanup(viper.Reset)
				t.Cleanup(func() { configload.Record(nil) })
				configload.Record(nil)

				hub, hits := newCountingHub(t, "1.2.0")
				work := t.TempDir()
				binDir := t.TempDir()
				_, _ = setupFixture(t, work, binDir, hub.URL)
				if err := os.WriteFile(filepath.Join(work, "config.yml"), []byte(tc.content), 0o600); err != nil {
					t.Fatal(err)
				}
				command.ReadConfig()

				w, err := runUpdateCmd(t, "--dry-run", "--prune")
				if err != nil {
					t.Fatalf("update --dry-run --prune on valid config (%s): %v", tc.name, err)
				}
				if hits.Load() == 0 {
					t.Error("expected hub request on valid config")
				}
				if !strings.Contains(w.String(), "Would update acme/scanner 1.0.0 -> 1.2.0") {
					t.Errorf("unexpected output:\n%s", w.String())
				}
			})
		}
	})

	t.Run("subsequent valid ReadConfig clears stale configload error for update", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(viper.Reset)
		t.Cleanup(func() { configload.Record(nil) })
		configload.Record(nil)

		hub, hits := newCountingHub(t, "1.2.0")
		brokenDir := t.TempDir()
		cleanDir := t.TempDir()
		binDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(brokenDir, "config.yml"), []byte(brokenYAML), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cleanDir, "config.yml"), []byte(validUnsignedYAML), 0o600); err != nil {
			t.Fatal(err)
		}
		setupFixture(t, brokenDir, binDir, hub.URL)
		command.ReadConfig()

		if _, err := runUpdateCmd(t, "--dry-run"); err == nil || ExitCode(err) != BadUsage {
			t.Fatalf("expected first broken update to fail with BadUsage, got %v", err)
		}

		viper.Reset()
		setupFixture(t, cleanDir, binDir, hub.URL)
		command.ReadConfig()
		if err := configload.Err(); err != nil {
			t.Fatalf("expected valid reload to clear configload error, got %v", err)
		}
		w, err := runUpdateCmd(t, "--dry-run")
		if err != nil {
			t.Fatalf("expected subsequent valid update --dry-run to succeed, got %v", err)
		}
		if hits.Load() == 0 || !strings.Contains(w.String(), "Would update acme/scanner 1.0.0 -> 1.2.0") {
			t.Errorf("unexpected output after reload (hits=%d):\n%s", hits.Load(), w.String())
		}
	})

	t.Run("genuine prune error on valid config stays InternalError and is not masked", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(viper.Reset)
		t.Cleanup(func() { configload.Record(nil) })
		configload.Record(nil)

		hub, _ := newCountingHub(t, "1.2.0")
		work := t.TempDir()
		binDir := t.TempDir()
		setupFixture(t, work, binDir, hub.URL)
		// Replace manifest with an escaping binaryPath that Uninstall refuses during --dry-run --prune.
		badPathManifest := `{"plugins":{"acme/scanner@1.0.0":{"name":"acme/scanner","version":"1.0.0","binaryPath":"../escape","coordinate":"acme/scanner"}}}`
		if err := os.WriteFile(filepath.Join(binDir, "plugins.json"), []byte(badPathManifest), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(work, "config.yml"), []byte(validUnsignedYAML), 0o600); err != nil {
			t.Fatal(err)
		}
		command.ReadConfig()

		w, err := runUpdateCmd(t, "--dry-run", "--prune")
		if !errors.Is(err, install.ErrUpdateFailed) || errors.Is(err, install.ErrConfigUnreadable) {
			t.Fatalf("expected ErrUpdateFailed (not ErrConfigUnreadable), got %v", err)
		}
		if ExitCode(err) != InternalError {
			t.Errorf("exit code = %d, want InternalError (%d)", ExitCode(err), InternalError)
		}
		if !strings.Contains(w.String(), "Could not prune acme/scanner 1.0.0:") {
			t.Errorf("expected prune failure guidance in output:\n%s", w.String())
		}
	})
}
