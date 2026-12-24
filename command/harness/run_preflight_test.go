package harness

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	hclog "github.com/hashicorp/go-hclog"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/configload"
	"github.com/privateerproj/privateer-sdk/internal/manifest"
)

// flushWriter is a Writer (io.Writer + Flush) that discards everything, for Run
// tests that need a flushable writer but don't inspect the output.
type flushWriter struct{}

func (flushWriter) Write(p []byte) (int, error) { return len(p), nil }
func (flushWriter) Flush() error                { return nil }

// configureRun sets the viper state ensureRequestedInstalled reads: the
// autoinstall flag, the binaries dir, and one service requesting plugin@version
// (version empty => unpinned). It resets viper afterwards so tests don't leak.
func configureRun(t *testing.T, autoInstall bool, binDir, plugin, version string) {
	t.Helper()
	t.Cleanup(viper.Reset)
	viper.Set("autoinstall", autoInstall)
	viper.Set("binaries-path", binDir)
	if plugin != "" {
		svc := map[string]interface{}{"plugin": plugin}
		if version != "" {
			svc["version"] = version
		}
		viper.Set("services", map[string]interface{}{"svc": svc})
	}
}

// When autoinstall is off the preflight is a no-op even with a requested plugin
// that is not installed — the missing plugin is left to surface at Run.
func TestEnsureRequestedInstalled_NoopWhenDisabled(t *testing.T) {
	configureRun(t, false, t.TempDir(), "acme/missing", "")
	if err := ensureRequestedInstalled(context.Background(), nil); err != nil {
		t.Fatalf("disabled preflight should be a no-op, got: %v", err)
	}
}

// Autoinstall on, but the requested plugin is already in the manifest, so no
// install is attempted (the hub is never contacted — a contact would fail here).
func TestEnsureRequestedInstalled_SkipsInstalled(t *testing.T) {
	binDir := t.TempDir()
	m := &manifest.Manifest{}
	m.Add(manifest.Plugin{Name: "acme/hello", Version: "1.0.0", BinaryPath: "acme/hello/1.0.0/hello"})
	if err := m.Save(binDir); err != nil {
		t.Fatalf("seeding manifest: %v", err)
	}

	configureRun(t, true, binDir, "acme/hello", "")
	// Point the hub at a server that fails the test if reached: a skipped install
	// must not make any hub call.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("hub must not be contacted when the plugin is already installed")
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	viper.Set("hub-url", srv.URL)

	if err := ensureRequestedInstalled(context.Background(), io.Discard); err != nil {
		t.Fatalf("installed plugin should be skipped, got: %v", err)
	}
}

// Autoinstall on and the plugin is missing => the preflight resolves it against
// the hub. The mock returns 404, so FromStore fails; we assert the preflight
// surfaced that as an autoinstall error for the right coordinate (proving the
// install path fired rather than being skipped).
func TestEnsureRequestedInstalled_AttemptsInstallWhenMissing(t *testing.T) {
	binDir := t.TempDir()
	configureRun(t, true, binDir, "acme/missing", "")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	viper.Set("hub-url", srv.URL)

	err := ensureRequestedInstalled(context.Background(), io.Discard)
	if err == nil {
		t.Fatal("expected an install error for a coordinate the hub returns 404 for")
	}
	if !strings.Contains(err.Error(), "installing acme/missing") {
		t.Errorf("error should name the coordinate that failed to install, got: %v", err)
	}
}

// A targeted run must not install another service's plugin; the hub fails the
// test if contacted.
func TestEnsureRequestedInstalled_ScopedToTarget(t *testing.T) {
	binDir := t.TempDir()
	m := &manifest.Manifest{}
	m.Add(manifest.Plugin{Name: "acme/hello", Version: "1.0.0", BinaryPath: "acme/hello/1.0.0/hello"})
	if err := m.Save(binDir); err != nil {
		t.Fatalf("seeding manifest: %v", err)
	}

	t.Cleanup(viper.Reset)
	viper.Set("autoinstall", true)
	viper.Set("binaries-path", binDir)
	viper.Set("services", map[string]interface{}{
		"svc-ok":     map[string]interface{}{"plugin": "acme/hello"},
		"svc-broken": map[string]interface{}{"plugin": "acme/missing"},
	})
	viper.Set("target", "svc-ok")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("hub must not be contacted for a service outside the target scope")
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	viper.Set("hub-url", srv.URL)

	if err := ensureRequestedInstalled(context.Background(), io.Discard); err != nil {
		t.Fatalf("targeted preflight should ignore other services, got: %v", err)
	}
}

// No services configured => nothing to install, even with autoinstall on.
func TestEnsureRequestedInstalled_NoServices(t *testing.T) {
	configureRun(t, true, t.TempDir(), "", "")
	if err := ensureRequestedInstalled(context.Background(), io.Discard); err != nil {
		t.Fatalf("no services should be a no-op, got: %v", err)
	}
}

// Run nests the preflight: with autoinstall on and a missing plugin, a failed
// install aborts the run with BadUsage and the plugin loop never runs (proven by
// a getPlugins that fails the test if called).
func TestRun_PreflightFailureAbortsWithBadUsage(t *testing.T) {
	configureRun(t, true, t.TempDir(), "acme/missing", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	viper.Set("hub-url", srv.URL)

	getPlugins := func() []*PluginPkg {
		t.Error("plugin loop must not run when the preflight fails")
		return nil
	}
	if code := Run(context.Background(), flushWriter{}, hclog.NewNullLogger(), getPlugins); code != BadUsage {
		t.Errorf("expected BadUsage (%d) on preflight failure, got %d", BadUsage, code)
	}
}

// The null logger proves the target announcement rides the output writer, not
// the level-filtered logger (see harness.Run for why that matters).
func TestRun_AnnouncesTargetOnWriter(t *testing.T) {
	t.Cleanup(viper.Reset)
	viper.Set("target", "svc-a")

	// The scoped plugin is missing, so Run exits at the plan without spawning
	// subprocesses; the announcement must already be written by then.
	getPlugins := func() []*PluginPkg {
		return []*PluginPkg{{Name: "acme/missing", ServiceTarget: "svc-a", Installed: false, Requested: true}}
	}
	var w bufWriter
	if code := Run(context.Background(), &w, hclog.NewNullLogger(), getPlugins); code != BadUsage {
		t.Fatalf("Run = %d, want BadUsage (%d)", code, BadUsage)
	}
	if !strings.Contains(w.String(), `run scoped to target "svc-a"`) {
		t.Errorf("run output %q does not announce the target scope", w.String())
	}
}

// With autoinstall off, Run skips the preflight and delegates to the plugin loop;
// an empty plugin set yields NoTests, confirming the loop was reached.
func TestRun_DisabledPreflightDelegatesToLoop(t *testing.T) {
	configureRun(t, false, t.TempDir(), "", "")
	if code := Run(context.Background(), flushWriter{}, hclog.NewNullLogger(), func() []*PluginPkg { return nil }); code != NoTests {
		t.Errorf("expected NoTests (%d) from an empty run, got %d", NoTests, code)
	}
}

// Run passes its context to the plugin loop: a cancelled run starts no plugin
// and exits Aborted. The plugin here has no binary, so starting it would fail
// with another exit code.
func TestRun_CancelledContextStartsNoPlugin(t *testing.T) {
	configureRun(t, false, t.TempDir(), "", "")
	getPlugins := func() []*PluginPkg {
		return []*PluginPkg{{Name: "acme/tool", ServiceTarget: "svc", Installed: true, Requested: true, Path: "/nonexistent/acme-tool"}}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if code := Run(ctx, flushWriter{}, hclog.NewNullLogger(), getPlugins); code != Aborted {
		t.Errorf("Run with a cancelled context = %d, want Aborted (%d)", code, Aborted)
	}
}

// An unreadable config must be refused with BadUsage regardless of whether
// autoinstall is enabled, without announcing a target scope or calling getPlugins.
func TestRun_RefusesUnreadableConfig(t *testing.T) {
	for _, autoInstall := range []bool{false, true} {
		name := "autoinstall=false"
		if autoInstall {
			name = "autoinstall=true"
		}
		t.Run(name, func(t *testing.T) {
			t.Cleanup(func() { configload.Record(nil) })
			configureRun(t, autoInstall, t.TempDir(), "acme/missing", "")
			viper.Set("target", "svc")

			loadErr := errors.New("yaml: line 2: did not find expected key")
			configload.Record(loadErr)

			var logBuf bytes.Buffer
			logger := hclog.New(&hclog.LoggerOptions{
				Output: &logBuf,
				Level:  hclog.Error,
			})
			var w bufWriter

			getPlugins := func() []*PluginPkg {
				t.Error("getPlugins must not be called when the config failed to load")
				return []*PluginPkg{{Name: "acme/tool", ServiceTarget: "svc", Installed: true, Requested: true}}
			}

			if code := Run(context.Background(), &w, logger, getPlugins); code != BadUsage {
				t.Fatalf("Run = %d, want BadUsage (%d)", code, BadUsage)
			}
			if !strings.Contains(logBuf.String(), loadErr.Error()) {
				t.Errorf("log output %q does not contain config load error %q", logBuf.String(), loadErr.Error())
			}
			if w.Len() != 0 {
				t.Errorf("expected no target announcement on unreadable config, got %q", w.String())
			}
		})
	}
}
