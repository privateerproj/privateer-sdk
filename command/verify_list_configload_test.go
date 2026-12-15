package command

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"text/tabwriter"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/configload"
	"github.com/privateerproj/privateer-sdk/internal/install"
)

// loadConfigForTest runs ReadConfig in a fresh working directory holding
// config.yml with the given content, or no config when content is empty, and
// returns the config path.
func loadConfigForTest(t *testing.T, content string) string {
	t.Helper()
	viper.Reset()
	t.Cleanup(viper.Reset)
	configload.Record(nil)
	t.Cleanup(func() { configload.Record(nil) })

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PVTR_CONFIG", "")
	t.Setenv("PVTR_BINARIES_PATH", t.TempDir())
	work := t.TempDir()
	t.Chdir(work)

	cfgPath := filepath.Join(work, "config.yml")
	if content != "" {
		if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ReadConfig()
	return cfgPath
}

func runListCmd(t *testing.T) error {
	t.Helper()
	cmd := GetListCmd(func() Writer {
		return tabwriter.NewWriter(&bytes.Buffer{}, 0, 0, 1, ' ', 0)
	})
	cmd.SetArgs(nil)
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	return cmd.ExecuteContext(context.Background())
}

func TestVerifyAndList_RefuseUnreadableConfig(t *testing.T) {
	cfgPath := loadConfigForTest(t, "require-signed-plugins: true\nservices:\n  broken: [\n")
	if configload.Err() == nil {
		t.Fatal("expected ReadConfig to record a YAML parse error")
	}

	for name, err := range map[string]error{
		"verify": VerifyInstalledPlugins(&bytes.Buffer{}, VerifyOptions{}),
		"list":   runListCmd(t),
	} {
		var coded *ExitCodeError
		if !errors.As(err, &coded) || coded.Code != BadUsage {
			t.Errorf("%s error = %v (exit %d), want BadUsage (%d)", name, err, ExitCode(err), BadUsage)
		}
		if !errors.Is(err, install.ErrConfigUnreadable) {
			t.Errorf("%s error = %v, want it to match ErrConfigUnreadable", name, err)
		}
		if err != nil && !strings.Contains(err.Error(), cfgPath) {
			t.Errorf("%s error = %q, want it to name %s", name, err, cfgPath)
		}
	}
}

func TestVerifyAndList_AllowMissingConfig(t *testing.T) {
	loadConfigForTest(t, "")
	if err := configload.Err(); err != nil {
		t.Fatalf("a missing default config recorded %v", err)
	}

	if err := VerifyInstalledPlugins(&bytes.Buffer{}, VerifyOptions{}); err != nil {
		t.Errorf("verify error = %v, want nil", err)
	}
	if err := runListCmd(t); err != nil {
		t.Errorf("list error = %v, want nil", err)
	}
}
