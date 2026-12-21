package command

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/configload"
	"github.com/privateerproj/privateer-sdk/internal/manifest"
)

// TestGetBinary_ResolvesViaManifest verifies that binary resolution reads the
// manifest by name+version: an unpinned package resolves to the latest installed
// version, an explicit pin resolves to that exact version, and a missing
// plugin/version errors.
func TestGetBinary_ResolvesViaManifest(t *testing.T) {
	dir := t.TempDir()
	viper.Set("binaries-path", dir)
	t.Cleanup(func() { viper.Set("binaries-path", "") })

	m := &manifest.Manifest{}
	m.Add(manifest.Plugin{Name: "ossf/scanner", Version: "1.0.0", BinaryPath: filepath.Join("ossf/scanner", "1.0.0", "scanner")})
	m.Add(manifest.Plugin{Name: "ossf/scanner", Version: "2.0.0", BinaryPath: filepath.Join("ossf/scanner", "2.0.0", "scanner")})
	if err := m.Save(dir); err != nil {
		t.Fatalf("saving manifest: %v", err)
	}

	// No pin → latest installed version.
	path, err := (&PluginPkg{Name: "ossf/scanner"}).getBinary()
	if err != nil {
		t.Fatalf("latest resolution: %v", err)
	}
	if want := filepath.Join(dir, "ossf/scanner", "2.0.0", "scanner"); path != want {
		t.Errorf("latest: got %q, want %q", path, want)
	}

	// Explicit pin → that exact version.
	path, err = (&PluginPkg{Name: "ossf/scanner", Version: "1.0.0"}).getBinary()
	if err != nil {
		t.Fatalf("pinned resolution: %v", err)
	}
	if want := filepath.Join(dir, "ossf/scanner", "1.0.0", "scanner"); path != want {
		t.Errorf("pinned: got %q, want %q", path, want)
	}

	// Pin to an uninstalled version → error.
	if _, err := (&PluginPkg{Name: "ossf/scanner", Version: "9.9.9"}).getBinary(); err == nil {
		t.Error("expected error for uninstalled pinned version")
	}

	// Unknown plugin → error.
	if _, err := (&PluginPkg{Name: "ossf/nonexistent"}).getBinary(); err == nil {
		t.Error("expected error for unknown plugin")
	}
}

// NewPluginPkg reports a version pinned in the plugin field as a config error
// before it consults the manifest: a name containing @<version> is not a
// manifest name, and resolving it as one produced a misleading "not installed".
func TestNewPluginPkg_RejectsVersionPinInName(t *testing.T) {
	viper.Set("binaries-path", t.TempDir()) // empty manifest: must not be read
	t.Cleanup(func() { viper.Set("binaries-path", "") })

	pkg := NewPluginPkg("acme/scanner@1.2.0", "", "svc-a")
	if pkg.Installed {
		t.Error("pinned plugin field must not resolve as installed")
	}
	if !pkg.configError {
		t.Error("pinned plugin field must be marked as a config error")
	}
	want := `plugin "acme/scanner@1.2.0": put the version in version: 1.2.0`
	if pkg.Error == nil || pkg.Error.Error() != want {
		t.Errorf("Error = %v, want %q", pkg.Error, want)
	}
}

// A plugins.json that cannot be read is a manifest error, not a missing
// plugin: the run has to report the manifest, since reinstalling cannot fix it.
func TestNewPluginPkg_UnreadableManifest(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "plugins.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	viper.Set("binaries-path", dir)
	t.Cleanup(func() { viper.Set("binaries-path", "") })

	pkg := NewPluginPkg("acme/scanner", "", "svc-a")
	if !pkg.manifestError {
		t.Error("a manifest load failure must be marked as a manifest error")
	}
	if pkg.Error == nil || !strings.Contains(pkg.Error.Error(), "loading plugin manifest") {
		t.Errorf("Error = %v, want the manifest load error", pkg.Error)
	}
}

func TestQueueCmd_PassesBinariesPathToPlugin(t *testing.T) {
	viper.Set("binaries-path", "/opt/pvtr/bin")
	t.Cleanup(func() { viper.Set("binaries-path", "") })
	p := &PluginPkg{Path: "/bin/true", ServiceTarget: "svc"}
	p.queueCmd()
	found := false
	for _, kv := range p.Command.Env {
		if kv == "PVTR_BINARIES_PATH=/opt/pvtr/bin" {
			found = true
		}
	}
	if !found {
		t.Fatalf("plugin env lacks PVTR_BINARIES_PATH: %v", p.Command.Env)
	}
}

func TestQueueCmd_ForwardsRunFlagsToPlugin(t *testing.T) {
	viper.Set("write-directory", "/tmp/results")
	viper.Set("output", "json")
	viper.Set("write", false)
	viper.Set("include-payload", true)
	t.Cleanup(func() {
		for _, k := range []string{"write-directory", "output", "write", "include-payload"} {
			viper.Set(k, nil)
		}
	})
	p := &PluginPkg{Path: "/bin/true", ServiceTarget: "svc"}
	p.queueCmd()
	want := []string{
		"PVTR_WRITE_DIRECTORY=/tmp/results",
		"PVTR_OUTPUT=json",
		"PVTR_WRITE=false",
		"PVTR_INCLUDE_PAYLOAD=true",
	}
	for _, w := range want {
		if !slices.Contains(p.Command.Env, w) {
			t.Errorf("plugin env lacks %s: %v", w, p.Command.Env)
		}
	}
}

func TestQueueCmd_LogLevelForwarding(t *testing.T) {
	hasLogLevelArg := func(args []string) (string, bool) {
		for _, a := range args {
			if strings.HasPrefix(a, "--loglevel=") {
				return a, true
			}
		}
		return "", false
	}
	lastEnv := func(env []string, key string) (string, bool) {
		prefix := key + "="
		var val string
		var found bool
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, prefix); ok {
				val = v
				found = true
			}
		}
		return val, found
	}

	t.Run("omits --loglevel arg and env override when flag was not explicitly passed", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(func() {
			viper.Reset()
			configload.BindBaseFlags(nil)
		})
		t.Setenv("PVTR_LOGLEVEL", "")
		root := &cobra.Command{Use: "pvtr"}
		SetBase(root)
		if err := root.PersistentFlags().Parse(nil); err != nil {
			t.Fatal(err)
		}

		p := &PluginPkg{Path: "/bin/true", ServiceTarget: "svc"}
		p.queueCmd()
		if arg, ok := hasLogLevelArg(p.Command.Args); ok {
			t.Errorf("expected no --loglevel arg, got %q", arg)
		}
		if val, ok := lastEnv(p.Command.Env, "PVTR_LOGLEVEL"); ok && val != "" {
			t.Errorf("expected no PVTR_LOGLEVEL override when flag was not set, got %q", val)
		}
	})

	for _, want := range []string{"debug", "error"} {
		t.Run("forwards explicit --loglevel="+want+" via PVTR_LOGLEVEL", func(t *testing.T) {
			viper.Reset()
			t.Cleanup(func() {
				viper.Reset()
				configload.BindBaseFlags(nil)
			})
			t.Setenv("PVTR_LOGLEVEL", "trace")
			root := &cobra.Command{Use: "pvtr"}
			SetBase(root)
			if err := root.PersistentFlags().Parse([]string{"--loglevel=" + want}); err != nil {
				t.Fatal(err)
			}

			p := &PluginPkg{Path: "/bin/true", ServiceTarget: "svc"}
			p.queueCmd()
			if arg, ok := hasLogLevelArg(p.Command.Args); ok {
				t.Errorf("expected no --loglevel CLI arg, got %q", arg)
			}
			if val, ok := lastEnv(p.Command.Env, "PVTR_LOGLEVEL"); !ok || val != want {
				t.Errorf("expected last PVTR_LOGLEVEL=%s in env, got (%q, %v)", want, val, ok)
			}
		})
	}

	t.Run("omits PVTR_LOGLEVEL override when explicitly passed empty", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(func() {
			viper.Reset()
			configload.BindBaseFlags(nil)
		})
		t.Setenv("PVTR_LOGLEVEL", "")
		root := &cobra.Command{Use: "pvtr"}
		SetBase(root)
		if err := root.PersistentFlags().Parse([]string{"--loglevel="}); err != nil {
			t.Fatal(err)
		}

		p := &PluginPkg{Path: "/bin/true", ServiceTarget: "svc"}
		p.queueCmd()
		if arg, ok := hasLogLevelArg(p.Command.Args); ok {
			t.Errorf("expected no --loglevel arg for empty value, got %q", arg)
		}
		if val, ok := lastEnv(p.Command.Env, "PVTR_LOGLEVEL"); ok && val != "" {
			t.Errorf("expected no PVTR_LOGLEVEL override for empty value, got %q", val)
		}
	})

	t.Run("trims whitespace and forwards --loglevel via PVTR_LOGLEVEL through Cobra subcommand", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(func() {
			viper.Reset()
			configload.BindBaseFlags(nil)
		})
		t.Setenv("PVTR_LOGLEVEL", "trace")

		var gotArgs, gotEnv []string
		root := &cobra.Command{Use: "pvtr"}
		SetBase(root)
		runCmd := &cobra.Command{
			Use: "run",
			Run: func(*cobra.Command, []string) {
				p := &PluginPkg{Path: "/bin/true", ServiceTarget: "svc"}
				p.queueCmd()
				gotArgs = p.Command.Args
				gotEnv = p.Command.Env
			},
		}
		SetRunFlags(runCmd)
		root.AddCommand(runCmd)
		root.SetArgs([]string{"run", "--loglevel", " debug "})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if arg, ok := hasLogLevelArg(gotArgs); ok {
			t.Errorf("expected no --loglevel CLI arg in subcommand args, got %q", arg)
		}
		if val, ok := lastEnv(gotEnv, "PVTR_LOGLEVEL"); !ok || val != "debug" {
			t.Errorf("expected trimmed PVTR_LOGLEVEL=debug in env, got (%q, %v)", val, ok)
		}
	})
}
