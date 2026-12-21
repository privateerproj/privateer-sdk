package config

import (
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

// configureTargets configures one valid target per name and runs the first.
func configureTargets(t *testing.T, write bool, running string, names ...string) Config {
	t.Helper()
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.Set("write", write)
	viper.Set("write-directory", t.TempDir())
	viper.Set("target", running)
	for _, name := range names {
		viper.Set("targets."+name+".policy.catalogs", []string{"cat"})
		viper.Set("targets."+name+".policy.applicability", []string{"all"})
	}
	return NewConfig(nil)
}

// "a/b", `a\b` and "a_b" all become the directory a_b, so two of them in one
// config would overwrite each other's results and log. NewConfig refuses that
// when files are written, naming both targets, instead of losing results.
func TestNewConfig_RefusesTargetsThatShareADirectory(t *testing.T) {
	for _, tc := range []struct{ name, running, other string }{
		{"slash and underscore", "a_b", "a/b"},
		{"underscore and slash", "a/b", "a_b"},
		{"backslash and underscore", "a_b", `a\b`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := configureTargets(t, true, tc.running, tc.running, tc.other)
			if cfg.Error == nil {
				t.Fatal("NewConfig accepted two targets that write to one directory")
			}
			msg := cfg.Error.Error()
			for _, want := range []string{strconv.Quote(tc.running), strconv.Quote(tc.other), `"a_b"`, "same directory"} {
				if !strings.Contains(msg, want) {
					t.Errorf("error %q does not mention %q", msg, want)
				}
			}
		})
	}
}

// Names that stay apart keep working, and nothing is written when writing is
// off, so a shared name costs nothing then.
func TestNewConfig_AcceptsTargetsThatDoNotCollide(t *testing.T) {
	if cfg := configureTargets(t, true, "a_b", "a_b", "a_c", "x/y"); cfg.Error != nil {
		t.Errorf("distinct directories refused: %v", cfg.Error)
	}
	if cfg := configureTargets(t, false, "a_b", "a_b", "a/b"); cfg.Error != nil {
		t.Errorf("a shared directory refused although nothing is written: %v", cfg.Error)
	}
}
