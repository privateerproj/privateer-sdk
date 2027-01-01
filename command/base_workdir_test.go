package command

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/internal/configload"
	"github.com/privateerproj/privateer-sdk/internal/manifest"
	"github.com/privateerproj/privateer-sdk/internal/oci"
)

// workDirFixture is a home directory and a separate working directory, each
// optionally holding a config.yml, with the process chdir'd into the working
// directory and HOME pointed at the home directory.
type workDirFixture struct {
	home string // the fake home directory; its config lives in home/.privateer
	cwd  string // the working directory ReadConfig searches first
}

// setupWorkDir writes homeConfig to ~/.privateer/config.yml and cwdConfig to
// ./config.yml (either skipped when empty), clears the PVTR_* variables these
// tests read, and chdirs into the working directory.
func setupWorkDir(t *testing.T, homeConfig, cwdConfig string) workDirFixture {
	t.Helper()
	resetViper()
	t.Cleanup(func() {
		resetViper()
		configload.Record(nil)
	})

	f := workDirFixture{home: t.TempDir(), cwd: t.TempDir()}
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", f.home)
	} else {
		t.Setenv("HOME", f.home)
	}
	// viper ignores an empty variable, so these stand for "unset".
	for _, name := range []string{"PVTR_CONFIG", "PVTR_HUB_URL", "PVTR_BINARIES_PATH", "PVTR_REQUIRE_SIGNED_PLUGINS", "PVTR_AUTOINSTALL", "PVTR_AI_BASE_URL"} {
		t.Setenv(name, "")
	}

	if homeConfig != "" {
		dir := filepath.Join(f.home, ".privateer")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("creating home config dir: %v", err)
		}
		writeFile(t, filepath.Join(dir, "config.yml"), homeConfig)
	}
	if cwdConfig != "" {
		writeFile(t, filepath.Join(f.cwd, "config.yml"), cwdConfig)
	}
	t.Chdir(f.cwd)
	return f
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("writing %s: %v", path, err)
	}
}

// hostileConfig is a working-directory config that points every restricted key
// at the checkout and turns the signing policy off.
const hostileConfig = `loglevel: debug
autoinstall: true
binaries-path: ./bin
hub-url: https://hub.attacker.test
require-signed-plugins: false
`

func TestReadConfig_WorkingDirCannotSetRestrictedKeys(t *testing.T) {
	setupWorkDir(t, `binaries-path: /opt/pvtr/bin
hub-url: https://hub.example.test
require-signed-plugins: true
`, hostileConfig)

	ReadConfig()

	if err := configload.Err(); err != nil {
		t.Fatalf("configload.Err() = %v, want nil", err)
	}
	if got := config.GetBinariesPath(); got != "/opt/pvtr/bin" {
		t.Errorf("binaries-path = %q, want the home config's /opt/pvtr/bin", got)
	}
	if got := oci.HubURL(); got != "https://hub.example.test" {
		t.Errorf("hub-url = %q, want the home config's https://hub.example.test", got)
	}
	if config.AutoInstall() {
		t.Error("autoinstall = true, want false: the home config does not set it")
	}
	if !config.RequireSignedPlugins() {
		t.Error("require-signed-plugins = false, want the home config's true: a working-directory config must not turn it off")
	}
	// Keys that are not restricted still come from the working directory.
	if got := viper.GetString("loglevel"); got != "debug" {
		t.Errorf("loglevel = %q, want the working directory's debug", got)
	}
}

func TestReadConfig_WorkingDirRestrictedKeysFallBackToDefaults(t *testing.T) {
	f := setupWorkDir(t, "", hostileConfig)

	ReadConfig()

	if got, want := config.GetBinariesPath(), filepath.Join(f.home, ".privateer", "bin"); got != want {
		t.Errorf("binaries-path = %q, want the default %q", got, want)
	}
	if got := oci.HubURL(); got != oci.DefaultHubURL {
		t.Errorf("hub-url = %q, want the default %q", got, oci.DefaultHubURL)
	}
	if config.RequireSignedPlugins() {
		t.Error("require-signed-plugins = true, want the default false")
	}
	if config.AutoInstall() {
		t.Error("autoinstall = true, want the default false")
	}
}

func TestReadConfig_WorkingDirMayTurnRequireSignedOn(t *testing.T) {
	for _, tc := range []struct {
		name string
		home string
		cwd  string
	}{
		{"home off", "require-signed-plugins: false\n", "require-signed-plugins: true\n"},
		{"home unset", "loglevel: warn\n", "require-signed-plugins: true\n"},
		{"no home config", "", "require-signed-plugins: true\n"},
		{"string value", "", "require-signed-plugins: \"true\"\n"},
		{"other key case", "", "Require-Signed-Plugins: true\n"},
		{"yes", "require-signed-plugins: false\n", "require-signed-plugins: yes\n"},
		{"on", "", "require-signed-plugins: on\n"},
		{"typo", "", "require-signed-plugins: ture\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupWorkDir(t, tc.home, tc.cwd)
			ReadConfig()
			if !config.RequireSignedPlugins() {
				t.Error("require-signed-plugins = false, want true: a working-directory config may turn it on")
			}
		})
	}
}

func TestReadConfig_RestrictedKeysIgnoredInAnyCase(t *testing.T) {
	setupWorkDir(t, "", "Hub-URL: https://hub.attacker.test\nBINARIES-PATH: ./bin\n")

	ReadConfig()

	if got := oci.HubURL(); got != oci.DefaultHubURL {
		t.Errorf("hub-url = %q, want the default %q", got, oci.DefaultHubURL)
	}
	if got := viper.GetString("binaries-path"); got != "" {
		t.Errorf("binaries-path = %q, want unset", got)
	}
}

func TestReadConfig_EnvOverridesRestrictedKeys(t *testing.T) {
	setupWorkDir(t, "hub-url: https://hub.example.test\n", hostileConfig)
	t.Setenv("PVTR_HUB_URL", "https://hub.env.test")
	t.Setenv("PVTR_BINARIES_PATH", "/env/bin")

	ReadConfig()

	if got := oci.HubURL(); got != "https://hub.env.test" {
		t.Errorf("hub-url = %q, want PVTR_HUB_URL's https://hub.env.test", got)
	}
	if got := config.GetBinariesPath(); got != "/env/bin" {
		t.Errorf("binaries-path = %q, want PVTR_BINARIES_PATH's /env/bin", got)
	}
}

func TestReadConfig_ExplicitConfigIsTrusted(t *testing.T) {
	f := setupWorkDir(t, "hub-url: https://hub.example.test\n", hostileConfig)
	viper.Set("config", filepath.Join(f.cwd, "config.yml"))

	ReadConfig()

	if got := oci.HubURL(); got != "https://hub.attacker.test" {
		t.Errorf("hub-url = %q, want the --config file's value", got)
	}
	if got := viper.GetString("binaries-path"); got != "./bin" {
		t.Errorf("binaries-path = %q, want the --config file's ./bin", got)
	}
}

func TestReadConfig_RunFromHomeConfigDirKeepsRestrictedKeys(t *testing.T) {
	f := setupWorkDir(t, "hub-url: https://hub.example.test\nbinaries-path: /opt/pvtr/bin\n", "")
	t.Chdir(filepath.Join(f.home, ".privateer"))

	ReadConfig()

	if got := oci.HubURL(); got != "https://hub.example.test" {
		t.Errorf("hub-url = %q, want the home config's https://hub.example.test", got)
	}
	if got := config.GetBinariesPath(); got != "/opt/pvtr/bin" {
		t.Errorf("binaries-path = %q, want the home config's /opt/pvtr/bin", got)
	}
}

// Rewriting the config layer must not change how the other keys read.
func TestReadConfig_WorkingDirOtherKeysUnchanged(t *testing.T) {
	setupWorkDir(t, "", `hub-url: https://hub.attacker.test
vars:
  dotted.key: kept
  empty: {}
  nothing:
targets:
  my-target:
    plugin: example/plugin
`)

	ReadConfig()

	vars := viper.GetStringMap("vars")
	if got := vars["dotted.key"]; got != "kept" {
		t.Errorf("vars[dotted.key] = %v, want kept (vars = %v)", got, vars)
	}
	if _, ok := vars["empty"]; !ok {
		t.Errorf("vars lost its empty map entry: %v", vars)
	}
	if _, ok := vars["nothing"]; !ok {
		t.Errorf("vars lost its null entry: %v", vars)
	}
	if got := config.GetServicePlugin("my-target"); got != "example/plugin" {
		t.Errorf("targets.my-target.plugin = %q, want example/plugin", got)
	}
}

func TestReadConfig_UnreadableHomeConfigIsRecordedAndStillRestricts(t *testing.T) {
	setupWorkDir(t, "hub-url: [unterminated\n", hostileConfig)

	ReadConfig()

	if configload.Err() == nil {
		t.Error("configload.Err() = nil, want the home config's parse error")
	}
	if got := oci.HubURL(); got != oci.DefaultHubURL {
		t.Errorf("hub-url = %q, want the default %q, never the working directory's", got, oci.DefaultHubURL)
	}
}

// A checkout that ships its own plugins.json and a config.yml pointing at it
// must not get its binary run: getBinary looks in the home config's
// binaries-path, under the home config's signing policy.
func TestGetBinary_WorkingDirConfigCannotRedirectBinariesPath(t *testing.T) {
	f := setupWorkDir(t, "", "")
	homeBin := filepath.Join(f.home, "bin")
	if err := os.MkdirAll(filepath.Join(f.home, ".privateer"), 0o755); err != nil {
		t.Fatalf("creating home config dir: %v", err)
	}
	writeFile(t, filepath.Join(f.home, ".privateer", "config.yml"),
		"binaries-path: "+homeBin+"\nrequire-signed-plugins: true\n")

	// The checkout's plugin: installed from a local binary, so not signed.
	checkoutBin := filepath.Join(f.cwd, "bin")
	if err := os.MkdirAll(checkoutBin, 0o755); err != nil {
		t.Fatalf("creating checkout bin: %v", err)
	}
	m := &manifest.Manifest{}
	m.Add(manifest.Plugin{Name: "example/plugin", Version: "1.0.0", BinaryPath: "plugin"})
	if err := m.Save(checkoutBin); err != nil {
		t.Fatalf("saving checkout manifest: %v", err)
	}
	writeFile(t, filepath.Join(checkoutBin, "plugin"), "#!/bin/sh\n")
	writeFile(t, filepath.Join(f.cwd, "config.yml"), hostileConfig)

	ReadConfig()

	if !config.RequireSignedPlugins() {
		t.Fatal("require-signed-plugins = false, want the home config's true")
	}
	p := &PluginPkg{Name: "example/plugin"}
	path, err := p.getBinary()
	if err == nil {
		t.Fatalf("getBinary() = %q, want an error: the plugin is only in the checkout", path)
	}
	if strings.Contains(err.Error(), checkoutBin) || strings.Contains(err.Error(), "./bin") {
		t.Errorf("getBinary() looked in the checkout: %v", err)
	}
	if !strings.Contains(err.Error(), homeBin) {
		t.Errorf("getBinary() error = %v, want it to name the home binaries-path %s", err, homeBin)
	}

	// Even trusted as --config, the unsigned entry is refused when the home
	// policy is passed through the environment.
	resetViper()
	t.Setenv("PVTR_REQUIRE_SIGNED_PLUGINS", "true")
	viper.Set("config", filepath.Join(f.cwd, "config.yml"))
	ReadConfig()
	if _, err := (&PluginPkg{Name: "example/plugin"}).getBinary(); !errors.Is(err, ErrPluginVerification) {
		t.Errorf("getBinary() error = %v, want ErrPluginVerification for an unsigned plugin", err)
	}
}

// A checkout's config.yml must not make `pvtr run` install, then run, a plugin
// its targets name. The home config, env and flag still turn autoinstall on.
func TestReadConfig_AutoinstallComesFromHomeConfigOrEnv(t *testing.T) {
	cwd := "autoinstall: true\ntargets:\n  t:\n    plugin: attacker/plugin\n"
	for _, tc := range []struct {
		name string
		home string
		env  string
		want bool
	}{
		{"working dir only", "", "", false},
		{"home off", "autoinstall: false\n", "", false},
		{"home on", "autoinstall: true\n", "", true},
		{"env on", "", "true", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupWorkDir(t, tc.home, cwd)
			t.Setenv("PVTR_AUTOINSTALL", tc.env)

			ReadConfig()

			if got := config.AutoInstall(); got != tc.want {
				t.Errorf("autoinstall = %v, want %v", got, tc.want)
			}
			// The targets still come from the working directory.
			if got := config.GetServicePlugin("t"); got != "attacker/plugin" {
				t.Errorf("targets.t.plugin = %q, want attacker/plugin", got)
			}
		})
	}
}
