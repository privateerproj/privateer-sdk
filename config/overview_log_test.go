package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

// SetupLogging takes the name "overview" to mean the core binary, which logs to
// stderr only. NewConfig used to hand it that name for a target called
// "overview" too, so that target's log file was never written, and a run of it
// that failed before writing results left nothing for results.Summarize to
// find.
func TestNewConfig_TargetNamedOverviewWritesItsLog(t *testing.T) {
	for _, target := range []string{"overview", "repo"} {
		t.Run(target, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			dir := t.TempDir()
			viper.SetConfigType("yaml")
			cfg := `write: true
write-directory: ""
targets:
  overview:
    policy:
      catalogs: [c]
      applicability: [x]
  repo:
    policy:
      catalogs: [c]
      applicability: [x]
`
			if err := viper.ReadConfig(strings.NewReader(cfg)); err != nil {
				t.Fatal(err)
			}
			viper.Set("write-directory", dir)
			viper.Set("target", target)
			c := NewConfig(nil)
			if c.Error != nil {
				t.Fatalf("NewConfig: %v", c.Error)
			}
			if _, err := os.Stat(filepath.Join(dir, target, target+".log")); err != nil {
				t.Errorf("target %q has no log file: %v", target, err)
			}
		})
	}
}

// With no target, NewConfig is the core binary's config and still writes no
// log file or directory.
func TestNewConfig_NoTargetWritesNoLogFile(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	dir := filepath.Join(t.TempDir(), "logs")
	viper.Set("write", true)
	viper.Set("write-directory", dir)
	viper.Set("target", "")
	viper.Set("service", "")
	NewConfig(nil)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the core binary's config created %s (stat error %v)", dir, err)
	}
}
