package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

// configureTargets configures one valid target per name and runs the first.
func configureTargets(t *testing.T, write bool, running string, names ...string) Config {
	t.Helper()
	return configureTargetsInDir(t, t.TempDir(), write, running, names...)
}

func configureTargetsInDir(t *testing.T, dir string, write bool, running string, names ...string) Config {
	t.Helper()
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.Set("write", write)
	viper.Set("write-directory", dir)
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
	for _, tc := range []struct{ name, running, other, wantDir string }{
		{"slash and underscore", "a_b", "a/b", "a_b"},
		{"underscore and slash", "a/b", "a_b", "a_b"},
		{"backslash and underscore", "a_b", `a\b`, "a_b"},
		{"mixed-case slash and lowercase underscore", "Owner/Repo", "owner_repo", "Owner_Repo"},
		{"mixed-case underscore and lowercase slash", "A_B", "a/b", "A_B"},
		{"mixed-case slash and lowercase backslash", "A/B", `a\b`, "A_B"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			cfg := configureTargetsInDir(t, dir, true, tc.running, tc.running, tc.other)
			if cfg.Error == nil {
				t.Fatal("NewConfig accepted two targets that write to one directory")
			}
			if cfg.Logger == nil {
				t.Fatal("NewConfig left Logger nil on a colliding target")
			}
			msg := cfg.Error.Error()
			for _, want := range []string{strconv.Quote(tc.running), strconv.Quote(tc.other), strconv.Quote(tc.wantDir), "same directory"} {
				if !strings.Contains(msg, want) {
					t.Errorf("error %q does not mention %q", msg, want)
				}
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Errorf("refused collision still created files in write directory: %v", entries)
			}
		})
	}
}

// Refusing a target that shares another target's directory must not open or
// truncate that target's existing log file.
func TestNewConfig_CollidingTargetLeavesExistingLogUntouched(t *testing.T) {
	t.Run("existing log is not truncated", func(t *testing.T) {
		dir := t.TempDir()
		existingLog := filepath.Join(dir, "a_b", "a_b.log")
		if err := os.MkdirAll(filepath.Dir(existingLog), 0o750); err != nil {
			t.Fatal(err)
		}
		const want = "earlier run of a_b\n"
		if err := os.WriteFile(existingLog, []byte(want), 0o640); err != nil {
			t.Fatal(err)
		}

		cfg := configureTargetsInDir(t, dir, true, "a/b", "a_b", "a/b")
		if cfg.Error == nil {
			t.Fatal("NewConfig accepted colliding target a/b")
		}
		if cfg.Logger == nil {
			t.Fatal("NewConfig left Logger nil on a colliding target")
		}
		got, err := os.ReadFile(existingLog)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Errorf("existing log was modified: got %q, want %q", string(got), want)
		}
	})

	t.Run("mixed-case YAML target collides and leaves existing log untouched", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(viper.Reset)
		dir := t.TempDir()
		existingLog := filepath.Join(dir, "owner_repo", "owner_repo.log")
		if err := os.MkdirAll(filepath.Dir(existingLog), 0o750); err != nil {
			t.Fatal(err)
		}
		const want = "earlier run of owner_repo\n"
		if err := os.WriteFile(existingLog, []byte(want), 0o640); err != nil {
			t.Fatal(err)
		}

		viper.SetConfigType("yaml")
		raw := `write: true
targets:
  Owner/Repo:
    policy:
      catalogs: [cat]
      applicability: [all]
  owner_repo:
    policy:
      catalogs: [cat]
      applicability: [all]
`
		if err := viper.ReadConfig(strings.NewReader(raw)); err != nil {
			t.Fatal(err)
		}
		viper.Set("write-directory", dir)
		viper.Set("target", "Owner/Repo")

		cfg := NewConfig(nil)
		if cfg.Error == nil {
			t.Fatal("NewConfig accepted mixed-case colliding target Owner/Repo")
		}
		if cfg.Logger == nil {
			t.Fatal("NewConfig left Logger nil on a colliding target")
		}
		msg := cfg.Error.Error()
		for _, wantPart := range []string{`"Owner/Repo"`, `"owner_repo"`, `"Owner_Repo"`, "same directory"} {
			if !strings.Contains(msg, wantPart) {
				t.Errorf("error %q does not mention %q", msg, wantPart)
			}
		}
		got, err := os.ReadFile(existingLog)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Errorf("existing log was modified: got %q, want %q", string(got), want)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 || entries[0].Name() != "owner_repo" {
			t.Errorf("unexpected entries in write directory: %v", entries)
		}
	})
}

// Names that stay apart keep working, and nothing is written when writing is
// off, so a shared name costs nothing then.
func TestNewConfig_AcceptsTargetsThatDoNotCollide(t *testing.T) {
	if cfg := configureTargets(t, true, "a_b", "a_b", "a_c", "x/y"); cfg.Error != nil {
		t.Errorf("distinct directories refused: %v", cfg.Error)
	}
	if cfg := configureTargets(t, true, "Owner/Repo", "Owner/Repo", "a_c"); cfg.Error != nil {
		t.Errorf("mixed-case non-colliding target refused: %v", cfg.Error)
	}
	if cfg := configureTargets(t, false, "a_b", "a_b", "a/b"); cfg.Error != nil {
		t.Errorf("a shared directory refused although nothing is written: %v", cfg.Error)
	}
}
