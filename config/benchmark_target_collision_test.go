package config

import (
	"strings"
	"testing"

	"github.com/spf13/viper"
)

// Benchmark reports are written even when ordinary result writing is off.
// Targets that map to one directory would therefore overwrite each other's
// benchmark.json unless the config refuses the collision.
func TestNewConfig_RefusesBenchmarkTargetsThatShareADirectory(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.Set("write", false)
	viper.Set("benchmark", true)
	viper.Set("write-directory", t.TempDir())
	viper.Set("target", "a/b")
	for _, name := range []string{"a/b", "a_b"} {
		viper.Set("targets."+name+".policy.catalogs", []string{"cat"})
		viper.Set("targets."+name+".policy.applicability", []string{"all"})
	}

	cfg := NewConfig(nil)
	if cfg.Write || !cfg.Benchmark {
		t.Fatalf("test setup: write = %t, benchmark = %t", cfg.Write, cfg.Benchmark)
	}
	if cfg.Error == nil {
		t.Fatal("NewConfig accepted benchmark targets that write to the same directory")
	}
	for _, want := range []string{`"a/b"`, `"a_b"`, "same directory"} {
		if !strings.Contains(cfg.Error.Error(), want) {
			t.Errorf("error %q does not mention %q", cfg.Error, want)
		}
	}
}

func TestNewConfig_AcceptsBenchmarkTargetsWithDistinctDirectories(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.Set("write", false)
	viper.Set("benchmark", true)
	viper.Set("write-directory", t.TempDir())
	viper.Set("target", "a/b")
	for _, name := range []string{"a/b", "a_c"} {
		viper.Set("targets."+name+".policy.catalogs", []string{"cat"})
		viper.Set("targets."+name+".policy.applicability", []string{"all"})
	}

	if cfg := NewConfig(nil); cfg.Error != nil {
		t.Fatalf("distinct benchmark target directories were refused: %v", cfg.Error)
	}
}
