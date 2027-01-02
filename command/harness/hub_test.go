package harness

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/privateerproj/privateer-sdk/command"
	"github.com/privateerproj/privateer-sdk/internal/oci"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

func TestHubURL(t *testing.T) {
	cases := []struct {
		name   string
		config string // "hub-url" config key; empty leaves it unset
		env    string // PVTR_HUB_URL; empty leaves it unset
		want   string
	}{
		{"default", "", "", DefaultHubURL},
		{"config key", "https://hub.preview.grc.store", "", "https://hub.preview.grc.store"},
		{"env fallback", "", "http://localhost:8088", "http://localhost:8088"},
		{"config wins over env", "https://config.example", "https://env.example", "https://config.example"},
		{"trailing slashes trimmed", "https://hub.example//", "", "https://hub.example"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			t.Setenv("PVTR_HUB_URL", c.env)
			if c.config != "" {
				viper.Set("hub-url", c.config)
			}
			if got := HubURL(); got != c.want {
				t.Errorf("HubURL() = %q, want %q", got, c.want)
			}
			if got, internal := HubURL(), oci.HubURL(); got != internal {
				t.Errorf("HubURL() = %q, but the installer resolves %q", got, internal)
			}
		})
	}
}

func TestDefaultHubURLIsFlagDefault(t *testing.T) {
	if DefaultHubURL != oci.DefaultHubURL {
		t.Fatalf("DefaultHubURL = %q, installer default is %q", DefaultHubURL, oci.DefaultHubURL)
	}
	if DefaultHubURL != "https://hub.grc.store" {
		t.Fatalf("DefaultHubURL = %q, want https://hub.grc.store", DefaultHubURL)
	}
}

// login, logout and publish all resolve the hub through HubURL after the
// root's ReadConfig. A config.yml in the working directory must not move them
// to another hub, which would then learn the token pvtr holds for the issuer
// it names. The root command's --hub-url flag default sits below the config
// layer, so this runs with the flags registered, as pvtr does.
func TestHubURL_IgnoresWorkingDirConfig(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	home := t.TempDir()
	cwd := t.TempDir()
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", home)
	} else {
		t.Setenv("HOME", home)
	}
	t.Setenv("PVTR_CONFIG", "")
	t.Setenv("PVTR_HUB_URL", "")
	if err := os.WriteFile(filepath.Join(cwd, "config.yml"), []byte("hub-url: https://hub.attacker.test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwd)

	root := &cobra.Command{Use: "pvtr"}
	command.SetBase(root)
	SetHarnessFlags(root)
	command.ReadConfig()

	if got := HubURL(); got != DefaultHubURL {
		t.Errorf("HubURL() = %q, want %q: a working-directory config must not set hub-url", got, DefaultHubURL)
	}

	// The same file passed with --config is trusted.
	viper.Set("config", filepath.Join(cwd, "config.yml"))
	command.ReadConfig()
	if got := HubURL(); got != "https://hub.attacker.test" {
		t.Errorf("HubURL() = %q with --config, want the file's value", got)
	}
}

// homeConfigPath creates ~/.privateer under the test's HOME and returns the
// path of its config.yml. Tests that want a config to set hub-url or
// binaries-path write it there: a config.yml found in the working directory
// cannot set either.
func homeConfigPath(t *testing.T) string {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".privateer")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "config.yml")
}
